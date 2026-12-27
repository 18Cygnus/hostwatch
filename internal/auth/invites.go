package auth

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/18cygnus/hostwatch/internal/ids"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const inviteScheme = "hwi_"

var (
	ErrInviteGone  = errors.New("auth: the invite is gone")
	ErrInviteUsed  = errors.New("auth: the invite is used")
	ErrEmailTaken  = errors.New("auth: the email has an account")
	ErrNoPublicURL = errors.New("auth: public_url is not set")
)

func InviteStatus(i storeconfig.Invite, now time.Time) string {
	switch {
	case !i.UsedAt.IsZero():
		return "used"
	case !i.RevokedAt.IsZero():
		return "revoked"
	case !now.Before(i.ExpiresAt):
		return "expired"
	}
	return "pending"
}

func unclaimed(ctx context.Context, tx *sqlitex.Tx, email string) error {
	_, err := storeconfig.UserByEmail(ctx, tx, email)
	switch {
	case err == nil:
		return ErrEmailTaken
	case errors.Is(err, ErrNotFound):
		return nil
	}
	return err
}

type NewInvite struct {
	Invite            storeconfig.Invite
	Secret, PublicURL string
}

func (s *Service) CreateInvite(ctx context.Context, p Principal, role, email string, ttl time.Duration, c Client) (out NewInvite, err error) {
	out.Secret = inviteScheme + newSecret()
	err = s.change(ctx, func(tx *sqlitex.Tx, now time.Time) error {
		settings, err := storeconfig.ReadAuthSettings(ctx, tx)
		if err != nil {
			return err
		}
		if out.PublicURL = settings.PublicURL; out.PublicURL == "" {
			return ErrNoPublicURL
		}
		if email != "" {
			if err := unclaimed(ctx, tx, email); err != nil {
				return err
			}
		}
		if ttl == 0 {
			ttl = settings.InviteTTL
		}
		out.Invite = storeconfig.Invite{ID: ids.New(ids.Invite, now), Hash: digest(out.Secret), Prefix: out.Secret[:tokenPrefixSize],
			Email: email, Role: role, CreatedBy: p.User.ID, CreatedByName: p.User.DisplayName, CreatedAt: now, ExpiresAt: now.Add(ttl)}
		if err := storeconfig.InsertInvite(ctx, tx, out.Invite); err != nil {
			return err
		}
		return s.write(tx, p, c, "invite.create", "invite", out.Invite.ID)
	})
	return out, err
}

func (s *Service) Invites(ctx context.Context) (out []storeconfig.Invite, err error) {
	err = s.db.Reader.Do(ctx, func(tx *sqlitex.Tx) error {
		out, err = storeconfig.Invites(ctx, tx, "")
		return err
	})
	return out, err
}

func (s *Service) RevokeInvite(ctx context.Context, p Principal, id string, c Client) error {
	return s.change(ctx, func(tx *sqlitex.Tx, now time.Time) error {
		found, err := storeconfig.Invites(ctx, tx, id)
		switch {
		case err != nil:
			return err
		case len(found) == 0:
			return ErrNotFound
		case !found[0].UsedAt.IsZero():
			return ErrInviteUsed
		case !found[0].RevokedAt.IsZero():
			return nil
		}
		if err := storeconfig.RevokeInvite(ctx, tx, id, now); err != nil {
			return err
		}
		return s.write(tx, p, c, "invite.revoke", "invite", id)
	})
}

func (s *Service) pendingInvite(ctx context.Context, tx *sqlitex.Tx, token string) (storeconfig.Invite, error) {
	if !strings.HasPrefix(token, inviteScheme) {
		return storeconfig.Invite{}, ErrInviteGone
	}
	i, err := storeconfig.InviteByHash(ctx, tx, digest(token))
	if errors.Is(err, ErrNotFound) || err == nil && InviteStatus(i, s.clock.Now()) != "pending" {
		err = ErrInviteGone
	}
	return i, err
}

func (s *Service) Invite(ctx context.Context, token string) (i storeconfig.Invite, err error) {
	err = s.db.Reader.Do(ctx, func(tx *sqlitex.Tx) error {
		i, err = s.pendingInvite(ctx, tx, token)
		return err
	})
	return i, err
}

type Acceptance struct {
	Token, Email, DisplayName, Password string
	OldSecrets                          []string
}

func (s *Service) Accept(ctx context.Context, in Acceptance, c Client) (Issued, error) {
	hash, err := s.HashPassword(ctx, in.Password)
	if err != nil {
		return Issued{}, err
	}
	var issued Issued
	err = s.db.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		invite, err := s.pendingInvite(ctx, tx, in.Token)
		if err != nil {
			return err
		}
		if err := unclaimed(ctx, tx, in.Email); err != nil {
			return err
		}
		now := s.clock.Now()
		u := storeconfig.User{ID: ids.New(ids.User, now), Email: in.Email, DisplayName: in.DisplayName, Role: invite.Role,
			PasswordHash: hash, CreatedVia: "invite", CreatedBy: invite.CreatedBy, CreatedAt: now}
		if err := storeconfig.InsertUser(ctx, tx, u); err != nil {
			return err
		}
		if err := storeconfig.UseInvite(ctx, tx, invite.ID, u.ID, now); err != nil {
			return err
		}
		if err := endSessions(ctx, tx, in.OldSecrets, now); err != nil {
			return err
		}
		if issued, err = s.startSession(ctx, tx, u, hash, c, now); err != nil {
			return err
		}
		return s.write(tx, Principal{User: u}, c, "invite.accept", "invite", invite.ID)
	})
	if err != nil {
		return Issued{}, err
	}
	return issued, nil
}
