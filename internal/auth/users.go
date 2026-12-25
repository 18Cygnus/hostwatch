package auth

import (
	"context"
	"errors"
	"time"

	"github.com/18cygnus/hostwatch/internal/audit"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

var (
	ErrForbidden = errors.New("auth: only an admin may do this")
	ErrLastAdmin = errors.New("auth: the last active admin")
)

func ActiveAdmin(u storeconfig.User) bool { return u.Role == "admin" && u.DisabledAt.IsZero() }

func (s *Service) stillAdmin(ctx context.Context, tx *sqlitex.Tx, p Principal) error {
	var (
		user storeconfig.User
		err  error
	)
	if p.Token == nil {
		_, user, err = s.live(ctx, tx, p.Session.TokenHash)
	} else {
		var token storeconfig.Token
		token, user, err = storeconfig.TokenByHash(ctx, tx, p.Token.Hash)
		if errors.Is(err, ErrNotFound) || err == nil && !works(token, user, s.clock.Now()) {
			err = ErrUnauthenticated
		}
	}
	if err == nil && user.Role != "admin" {
		err = ErrForbidden
	}
	return err
}

func (s *Service) asAdmin(ctx context.Context, p Principal, operation string, c Client, fn func(*sqlitex.Tx, time.Time) error) error {
	err := s.db.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		if err := s.stillAdmin(ctx, tx, p); err != nil {
			return err
		}
		return fn(tx, s.clock.Now())
	})
	if errors.Is(err, ErrForbidden) {
		s.Denied(ctx, p, operation, "forbidden", c)
	}
	return err
}

func (s *Service) Users(ctx context.Context) (out []storeconfig.User, err error) {
	err = s.db.Reader.Do(ctx, func(tx *sqlitex.Tx) error {
		out, err = storeconfig.Users(ctx, tx)
		return err
	})
	return out, err
}

func (s *Service) User(ctx context.Context, id string) (u storeconfig.User, err error) {
	err = s.db.Reader.Do(ctx, func(tx *sqlitex.Tx) error {
		u, err = storeconfig.UserByID(ctx, tx, id)
		return err
	})
	return u, err
}

type UserChange struct {
	Role, DisplayName *string
	Disabled          *bool
}

type Revoked struct {
	Invites, APITokens, EnrollmentTokens int64
}

func (s *Service) UpdateUser(ctx context.Context, p Principal, id string, change UserChange, c Client) (u storeconfig.User, revoked Revoked, err error) {
	err = s.asAdmin(ctx, p, "updateUser", c, func(tx *sqlitex.Tx, now time.Time) error {
		if u, err = storeconfig.UserByID(ctx, tx, id); err != nil {
			return err
		}
		was := ActiveAdmin(u)
		if change.Role != nil {
			u.Role = *change.Role
		}
		if change.DisplayName != nil {
			u.DisplayName = *change.DisplayName
		}
		switch {
		case change.Disabled == nil:
		case !*change.Disabled:
			u.DisabledAt = time.Time{}
		case u.DisabledAt.IsZero():
			u.DisabledAt = now
		}
		if was && !ActiveAdmin(u) {
			others, err := storeconfig.OtherActiveAdmins(ctx, tx, id)
			if err != nil {
				return err
			}
			if others == 0 {
				return ErrLastAdmin
			}
		}
		if err := storeconfig.UpdateAccess(ctx, tx, u, now); err != nil {
			return err
		}
		if !u.DisabledAt.IsZero() {
			if err := storeconfig.RevokeOtherSessions(ctx, tx, id, "", "user_disabled", now); err != nil {
				return err
			}
			if revoked.APITokens, err = storeconfig.RevokeTokensOf(ctx, tx, id, now); err != nil {
				return err
			}
		}
		if !ActiveAdmin(u) {
			if revoked.Invites, err = storeconfig.RevokeInvitesBy(ctx, tx, id, now); err != nil {
				return err
			}
			if revoked.EnrollmentTokens, err = storeconfig.RevokeEnrollmentTokensBy(ctx, tx, id, now.Unix()); err != nil {
				return err
			}
		}
		entry := s.entry(p, c, "user.update", "user", id)
		entry.Meta = map[string]any{"role": u.Role, "disabled": !u.DisabledAt.IsZero(), "revoked_invites": revoked.Invites,
			"revoked_api_tokens": revoked.APITokens, "revoked_enrollment_tokens": revoked.EnrollmentTokens}
		return audit.Write(tx, now, entry)
	})
	return u, revoked, err
}

func (s *Service) RevokeUserSessions(ctx context.Context, p Principal, id string, c Client) error {
	return s.asAdmin(ctx, p, "revokeUserSessions", c, func(tx *sqlitex.Tx, now time.Time) error {
		if _, err := storeconfig.UserByID(ctx, tx, id); err != nil {
			return err
		}
		if err := storeconfig.RevokeOtherSessions(ctx, tx, id, "", "admin", now); err != nil {
			return err
		}
		return s.write(tx, p, c, "user.sessions_revoke", "user", id)
	})
}

func (s *Service) AllTokens(ctx context.Context) (tokens []storeconfig.Token, roles map[string]string, err error) {
	roles = map[string]string{}
	err = s.db.Reader.Do(ctx, func(tx *sqlitex.Tx) error {
		users, err := storeconfig.Users(ctx, tx)
		if err != nil {
			return err
		}
		for _, u := range users {
			roles[u.ID] = u.Role
		}
		tokens, err = storeconfig.Tokens(ctx, tx, "")
		return err
	})
	return tokens, roles, err
}

func (s *Service) RevokeAnyToken(ctx context.Context, p Principal, id string, c Client) error {
	return s.asAdmin(ctx, p, "revokeAnyApiToken", c, func(tx *sqlitex.Tx, now time.Time) error {
		token, err := storeconfig.TokenByID(ctx, tx, "", id)
		if err != nil || !token.RevokedAt.IsZero() {
			return err
		}
		if err := storeconfig.RevokeToken(ctx, tx, id, now); err != nil {
			return err
		}
		return s.write(tx, p, c, "token.revoke_admin", "api_token", id)
	})
}
