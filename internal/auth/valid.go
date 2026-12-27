package auth

import (
	"context"
	"errors"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func (s *Service) Changes() uint64 { return s.db.Writer.Commits() }

func (s *Service) Guard(ctx context.Context, p Principal, operation string, adminOnly bool, c Client) context.Context {
	return s.db.Writer.GuardFirstCommit(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		user, err := s.current(ctx, tx, p)
		switch {
		case errors.Is(err, ErrNotFound):
			return ErrUnauthenticated
		case err == nil && adminOnly && user.Role != "admin":
			return ErrForbidden
		}
		return err
	}, func(refusal error) {
		switch {
		case errors.Is(refusal, ErrForbidden):
			s.Denied(ctx, p, operation, "forbidden", c)
		case errors.Is(refusal, ErrUnauthenticated):
			s.Denied(ctx, p, operation, "unauthenticated", c)
		}
	})
}

func (s *Service) Valid(ctx context.Context, p Principal) (valid bool, err error) {
	err = s.db.Reader.Do(ctx, func(tx *sqlitex.Tx) error {
		user, err := s.current(ctx, tx, p)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		valid = err == nil && user.Role == p.User.Role
		return err
	})
	return valid, err
}

func (s *Service) current(ctx context.Context, tx *sqlitex.Tx, p Principal) (storeconfig.User, error) {
	now := s.clock.Now()
	if p.Token == nil {
		_, user, err := storeconfig.LiveSession(ctx, tx, p.Session.TokenHash, now)
		return user, err
	}
	token, user, err := storeconfig.TokenByHash(ctx, tx, p.Token.Hash)
	if err == nil && !works(token, user, now) {
		err = ErrNotFound
	}
	return user, err
}
