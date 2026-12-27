package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/18cygnus/hostwatch/internal/audit"
	"github.com/18cygnus/hostwatch/internal/ids"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const (
	touchEvery       = 5 * time.Minute
	maxUserAgentSize = 256
)

type Issued struct {
	User     storeconfig.User
	Session  storeconfig.Session
	Secret   string
	Settings storeconfig.AuthSettings
}

func (s *Service) write(tx *sqlitex.Tx, p Principal, c Client, action, targetType, targetID string) error {
	return audit.Write(tx, s.clock.Now(), s.entry(p, c, action, targetType, targetID))
}

func newSecret() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func digest(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func (s *Service) Login(ctx context.Context, email, password string, oldSecrets []string, c Client) (Issued, Quota, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	quota, finish := s.throttle.attempt(s.clock.Now(), c.Key, email)
	if quota.Wait > 0 {
		return Issued{}, quota, ErrLocked
	}
	issued, err := s.login(ctx, email, password, oldSecrets, c)
	switch {
	case err == nil:
		finish(true)
	case !errors.Is(err, ErrInvalidCredentials):
		finish(false)
	}
	return issued, quota, err
}

func (s *Service) login(ctx context.Context, email, password string, oldSecrets []string, c Client) (Issued, error) {
	var u storeconfig.User
	err := s.db.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		u, err = storeconfig.UserByEmail(ctx, tx, email)
		return err
	})
	if err != nil && !errors.Is(err, ErrNotFound) {
		return Issued{}, err
	}
	stored := u.PasswordHash
	if stored == "" {
		stored = dummyHash
	}
	match, err := s.verify(ctx, password, stored)
	if err != nil {
		return Issued{}, err
	}
	if !match || u.PasswordHash == "" || !u.DisabledAt.IsZero() {
		s.auditLoginFailure(ctx, u, c)
		return Issued{}, ErrInvalidCredentials
	}
	hash := u.PasswordHash
	if weakHash(hash) {
		if redone, err := s.HashPassword(ctx, password); err == nil {
			hash = redone
		}
	}

	now := s.clock.Now()
	var issued Issued
	err = s.db.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		current, err := storeconfig.UserByID(ctx, tx, u.ID)
		if err != nil {
			return err
		}
		if current.PasswordHash != u.PasswordHash || !current.DisabledAt.IsZero() {
			return ErrInvalidCredentials
		}
		if err := endSessions(ctx, tx, oldSecrets, now); err != nil {
			return err
		}
		if issued, err = s.startSession(ctx, tx, current, hash, c, now); err != nil {
			return err
		}
		return s.write(tx, Principal{User: current}, c, "user.login", "session", issued.Session.ID)
	})
	if err != nil {
		return Issued{}, err
	}
	return issued, nil
}

func endSessions(ctx context.Context, tx *sqlitex.Tx, secrets []string, now time.Time) error {
	for _, secret := range secrets {
		if err := storeconfig.RevokeSessionByHash(ctx, tx, digest(secret), "logout", now); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) startSession(ctx context.Context, tx *sqlitex.Tx, u storeconfig.User, hash string, c Client, now time.Time) (Issued, error) {
	settings, err := storeconfig.ReadAuthSettings(ctx, tx)
	if err != nil {
		return Issued{}, err
	}
	agent := strings.ToValidUTF8(c.UserAgent, "\uFFFD")
	if runes := []rune(agent); len(runes) > maxUserAgentSize {
		agent = string(runes[:maxUserAgentSize])
	}
	u.LastLoginAt = now
	issued := Issued{User: u, Secret: newSecret(), Settings: settings}
	issued.Session = storeconfig.Session{ID: ids.New(ids.Session, now), UserID: u.ID, TokenHash: digest(issued.Secret), CSRFToken: newSecret(),
		IP: c.IP, UserAgent: agent, CreatedAt: now, LastSeenAt: now, ExpiresAt: now.Add(settings.SessionAbsolute)}
	if err := storeconfig.InsertSession(ctx, tx, issued.Session); err != nil {
		return Issued{}, err
	}
	return issued, storeconfig.RecordLogin(ctx, tx, u.ID, hash, now)
}

func (s *Service) auditLoginFailure(ctx context.Context, u storeconfig.User, c Client) {
	if !s.auditable(c.Key) {
		return
	}
	e := audit.Entry{ActorLabel: "anonymous", Action: "user.login_failed", Outcome: "denied", IP: c.IP}
	if u.ID != "" {
		e.ActorUserID, e.ActorLabel, e.TargetType, e.TargetID = u.ID, u.Email, "user", u.ID
	}
	s.record(ctx, e)
}

func (s *Service) live(ctx context.Context, tx *sqlitex.Tx, hash string) (storeconfig.Session, storeconfig.User, error) {
	session, user, err := storeconfig.LiveSession(ctx, tx, hash, s.clock.Now())
	if errors.Is(err, ErrNotFound) {
		err = ErrUnauthenticated
	}
	return session, user, err
}

func (s *Service) Session(ctx context.Context, secret string) (Principal, error) {
	var (
		session storeconfig.Session
		user    storeconfig.User
	)
	err := s.db.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		session, user, err = s.live(ctx, tx, digest(secret))
		return err
	})
	if err != nil {
		return Principal{}, err
	}
	now := s.clock.Now()
	if now.Sub(session.LastSeenAt) >= touchEvery {
		if err := s.db.Writer.Do(ctx, func(tx *sqlitex.Tx) error { return storeconfig.TouchSession(ctx, tx, session.ID, now) }); err != nil {
			s.log.Warn("last_seen_at of a session was not updated", "error", err)
		}
		session.LastSeenAt = now
	}
	return Principal{User: user, Session: &session}, nil
}

func (s *Service) Logout(ctx context.Context, p Principal, c Client) error {
	return s.db.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		if _, err := storeconfig.RevokeSession(ctx, tx, p.User.ID, p.Session.ID, "logout", s.clock.Now()); err != nil {
			return err
		}
		return s.write(tx, p, c, "user.logout", "session", p.Session.ID)
	})
}

func (s *Service) Sessions(ctx context.Context, p Principal) (out []storeconfig.Session, err error) {
	err = s.db.Reader.Do(ctx, func(tx *sqlitex.Tx) error {
		out, err = storeconfig.LiveSessions(ctx, tx, p.User.ID, s.clock.Now())
		return err
	})
	return out, err
}

func (s *Service) RevokeSession(ctx context.Context, p Principal, id string, c Client) error {
	return s.db.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		revoked, err := storeconfig.RevokeSession(ctx, tx, p.User.ID, id, "logout", s.clock.Now())
		if err != nil || !revoked {
			return err
		}
		return s.write(tx, p, c, "me.session_revoke", "session", id)
	})
}

func (s *Service) RevokeOtherSessions(ctx context.Context, p Principal, c Client) error {
	return s.db.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		if err := storeconfig.RevokeOtherSessions(ctx, tx, p.User.ID, p.Session.ID, "logout", s.clock.Now()); err != nil {
			return err
		}
		return s.write(tx, p, c, "me.sessions_revoke_others", "user", p.User.ID)
	})
}
