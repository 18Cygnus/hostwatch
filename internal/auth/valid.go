package auth

import (
	"context"
	"errors"
	"slices"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func (s *Service) Valid(ctx context.Context, p Principal) (valid bool, err error) {
	now := s.clock.Now()
	err = s.db.Reader.Do(ctx, func(tx *sqlitex.Tx) error {
		if p.Token != nil {
			token, user, err := storeconfig.TokenByHash(ctx, tx, p.Token.Hash)
			valid = err == nil && token.RevokedAt.IsZero() && (token.ExpiresAt.IsZero() || now.Before(token.ExpiresAt)) &&
				user.DisabledAt.IsZero() && user.Role == p.User.Role
			return err
		}
		sessions, err := storeconfig.LiveSessions(ctx, tx, p.User.ID, now)
		if err != nil {
			return err
		}
		user, err := storeconfig.UserByID(ctx, tx, p.User.ID)
		valid = err == nil && user.Role == p.User.Role &&
			slices.ContainsFunc(sessions, func(live storeconfig.Session) bool { return live.ID == p.Session.ID })
		return err
	})
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return valid, err
}
