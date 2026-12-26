package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"net/mail"
	"strings"
	"time"

	"github.com/18cygnus/hostwatch/internal/audit"
	"github.com/18cygnus/hostwatch/internal/ids"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

var (
	ErrSetupCompleted   = errors.New("auth: setup is completed")
	ErrInvalidSetupCode = errors.New("auth: invalid setup code")
)

const (
	setupCodeLife     = time.Hour
	setupCodeFailures = 10
	setupCodeAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
)

var crockford = strings.NewReplacer("-", "", " ", "", "O", "0", "I", "1", "L", "1")

type setupCode struct {
	hash    string
	expires time.Time
}

func setupCodeHash(typed string) string {
	return digest(crockford.Replace(strings.ToUpper(strings.TrimSpace(typed))))
}

func newSetupCode() string {
	b := make([]byte, 12)
	rand.Read(b)
	for i, v := range b {
		b[i] = setupCodeAlphabet[int(v)%len(setupCodeAlphabet)]
	}
	return string(b[:4]) + "-" + string(b[4:8]) + "-" + string(b[8:])
}

func openSetup(ctx context.Context, tx *sqlitex.Tx) (storeconfig.SetupState, error) {
	state, err := storeconfig.ReadSetup(ctx, tx)
	if err == nil && state.Completed {
		err = ErrSetupCompleted
	}
	return state, err
}

func (s *Service) SetupOpen(ctx context.Context) error {
	return s.db.Reader.Do(ctx, func(tx *sqlitex.Tx) error {
		_, err := openSetup(ctx, tx)
		return err
	})
}

func (s *Service) StartSetup(ctx context.Context) (code string, expires time.Time, err error) {
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	var active setupCode
	err = s.db.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		state, err := openSetup(ctx, tx)
		if err != nil {
			return err
		}
		now := s.clock.Now()
		if state.CodeHash != "" && now.Before(state.CodeExpiresAt) {
			active = setupCode{state.CodeHash, state.CodeExpiresAt}
			return nil
		}
		code = newSetupCode()
		active = setupCode{setupCodeHash(code), now.Add(setupCodeLife)}
		return storeconfig.SetSetupCode(ctx, tx, "", time.Time{}, now)
	})
	if err != nil {
		return "", time.Time{}, err
	}
	s.setupCode = active
	return code, active.expires, nil
}

func (s *Service) RotateSetupCode(ctx context.Context) (code string, expires time.Time, err error) {
	code, now := newSetupCode(), s.clock.Now()
	expires = now.Add(setupCodeLife)
	err = s.db.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		if _, err := openSetup(ctx, tx); err != nil {
			return err
		}
		if err := storeconfig.SetSetupCode(ctx, tx, setupCodeHash(code), expires, now); err != nil {
			return err
		}
		return audit.Write(tx, now, audit.Entry{ActorLabel: "cli", Action: "setup.code_rotated"})
	})
	if err != nil {
		return "", time.Time{}, err
	}
	return code, expires, nil
}

func (s *Service) CheckSetupCode(ctx context.Context, typed string, c Client) (Quota, error) {
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	return s.checkSetupCode(ctx, typed, c)
}

func (s *Service) checkSetupCode(ctx context.Context, typed string, c Client) (Quota, error) {
	if err := s.SetupOpen(ctx); err != nil {
		return Quota{}, err
	}
	now := s.clock.Now()
	quota, finish := s.setupThrottle.attempt(now, c.Key, "")
	if quota.Wait > 0 {
		return quota, ErrLocked
	}
	matches := subtle.ConstantTimeCompare([]byte(setupCodeHash(typed)), []byte(s.setupCode.hash)) == 1
	if matches && now.Before(s.setupCode.expires) {
		finish(true)
		return quota, nil
	}
	if s.setupCode.hash == "" {
		return quota, ErrInvalidSetupCode
	}
	return quota, s.countWrongCode(context.WithoutCancel(ctx), c)
}

func (s *Service) countWrongCode(ctx context.Context, c Client) error {
	var cancelled bool
	err := s.db.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		failures, err := storeconfig.CountSetupFailure(ctx, tx)
		if cancelled = failures >= setupCodeFailures; err != nil || !cancelled {
			return err
		}
		now := s.clock.Now()
		if err := storeconfig.SetSetupCode(ctx, tx, "", time.Time{}, now); err != nil {
			return err
		}
		return audit.Write(tx, now, audit.Entry{ActorLabel: "system", Action: "setup.code_rotated", IP: c.IP})
	})
	if err != nil {
		return err
	}
	if cancelled {
		s.setupCode = setupCode{}
		s.log.Warn("ten wrong codes cancelled the setup code; restart the hub for a new one")
	}
	return ErrInvalidSetupCode
}

func Email(raw string) (string, bool) {
	email := strings.ToLower(strings.TrimSpace(raw))
	address, err := mail.ParseAddress(email)
	return email, err == nil && address.Address == email && len(email) <= 254
}

type Setup struct {
	Code, Email, DisplayName, Password, PublicURL, Timezone string
}

func (s *Service) Bootstrap(ctx context.Context, in Setup, c Client) (Issued, error) {
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	if _, err := s.checkSetupCode(ctx, in.Code, c); err != nil {
		return Issued{}, err
	}
	hash, err := s.HashPassword(ctx, in.Password)
	if err != nil {
		return Issued{}, err
	}
	now := s.clock.Now()
	admin := storeconfig.User{ID: ids.New(ids.User, now), Email: in.Email, DisplayName: in.DisplayName, Role: "admin",
		PasswordHash: hash, CreatedVia: "bootstrap", CreatedAt: now}
	var issued Issued
	err = s.db.Writer.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		if _, err := openSetup(ctx, tx); err != nil {
			return err
		}
		if err := storeconfig.InsertUser(ctx, tx, admin); err != nil {
			return err
		}
		if err := storeconfig.CompleteSetup(ctx, tx, in.PublicURL, in.Timezone, now); err != nil {
			return err
		}
		if issued, err = s.startSession(ctx, tx, admin, hash, c, now); err != nil {
			return err
		}
		return s.write(tx, Principal{User: admin}, c, "setup.completed", "user", admin.ID)
	})
	if err != nil {
		return Issued{}, err
	}
	return issued, nil
}
