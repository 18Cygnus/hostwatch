package auth

import (
	"context"
	"errors"
	"slices"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func (s *Service) Changes() uint64 { return s.db.Writer.Commits() }

func (s *Service) Valid(ctx context.Context, p Principal) (valid bool, err error) {
	err = s.db.Reader.Do(ctx, func(tx *sqlitex.Tx) error {
		valid, err = s.ValidIn(ctx, tx, p)
		return err
	})
	return valid, err
}

func (s *Service) ValidIn(ctx context.Context, tx *sqlitex.Tx, p Principal) (valid bool, err error) {
	user, err := s.current(ctx, tx, p)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return err == nil && user.Role == p.User.Role, err
}

func (s *Service) current(ctx context.Context, tx *sqlitex.Tx, p Principal) (storeconfig.User, error) {
	now := s.clock.Now()
	if p.Token != nil {
		token, user, err := storeconfig.TokenByHash(ctx, tx, p.Token.Hash)
		if err == nil && !works(token, user, now) {
			err = ErrNotFound
		}
		return user, err
	}
	sessions, err := storeconfig.LiveSessions(ctx, tx, p.User.ID, now)
	if err != nil {
		return storeconfig.User{}, err
	}
	if !slices.ContainsFunc(sessions, func(live storeconfig.Session) bool { return live.ID == p.Session.ID }) {
		return storeconfig.User{}, ErrNotFound
	}
	return storeconfig.UserByID(ctx, tx, p.User.ID)
}
