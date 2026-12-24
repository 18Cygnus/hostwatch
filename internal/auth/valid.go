package auth

import (
	"context"
	"errors"
	"slices"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func (s *Service) Valid(ctx context.Context, p Principal) (valid bool, err error) {
	err = s.db.Reader.Do(ctx, func(tx *sqlitex.Tx) error {
		valid, err = s.ValidIn(ctx, tx, p)
		return err
	})
	return valid, err
}

func (s *Service) ValidIn(ctx context.Context, tx *sqlitex.Tx, p Principal) (valid bool, err error) {
	now := s.clock.Now()
	if p.Token != nil {
		token, user, err := storeconfig.TokenByHash(ctx, tx, p.Token.Hash)
		return err == nil && token.RevokedAt.IsZero() && (token.ExpiresAt.IsZero() || now.Before(token.ExpiresAt)) &&
			user.DisabledAt.IsZero() && user.Role == p.User.Role, unlessGone(err)
	}
	sessions, err := storeconfig.LiveSessions(ctx, tx, p.User.ID, now)
	if err != nil {
		return false, unlessGone(err)
	}
	user, err := storeconfig.UserByID(ctx, tx, p.User.ID)
	return err == nil && user.Role == p.User.Role &&
		slices.ContainsFunc(sessions, func(live storeconfig.Session) bool { return live.ID == p.Session.ID }), unlessGone(err)
}

func unlessGone(err error) error {
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}
