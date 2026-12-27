package auth

import (
	"context"
	"errors"
	"slices"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

var ErrReplaced = errors.New("auth: a password change replaced the secret of this session")

func (s *Service) Changes() uint64 { return s.db.Writer.Commits() }

func (s *Service) Guard(ctx context.Context, p Principal, operation string, adminOnly bool, c Client) context.Context {
	return s.db.Writer.GuardFirstCommit(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		role, err := s.current(ctx, tx, p)
		switch {
		case errors.Is(err, ErrNotFound):
			return ErrUnauthenticated
		case err == nil && adminOnly && role != "admin":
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
		role, err := s.current(ctx, tx, p)
		if errors.Is(err, ErrNotFound) {
			return s.replaced(ctx, tx, p)
		}
		valid = err == nil && role == p.User.Role
		return err
	})
	return valid, err
}

func (s *Service) replaced(ctx context.Context, tx *sqlitex.Tx, p Principal) error {
	if p.Token != nil {
		return nil
	}
	sessions, err := storeconfig.LiveSessions(ctx, tx, p.User.ID, s.clock.Now())
	if err == nil && slices.ContainsFunc(sessions, func(live storeconfig.Session) bool { return live.ID == p.Session.ID }) {
		err = ErrReplaced
	}
	return err
}

func (s *Service) current(ctx context.Context, tx *sqlitex.Tx, p Principal) (role string, err error) {
	now := s.clock.Now()
	if p.Token == nil {
		return storeconfig.LiveRole(ctx, tx, p.Session.TokenHash, now)
	}
	token, user, err := storeconfig.TokenByHash(ctx, tx, p.Token.Hash)
	if err == nil && !works(token, user, now) {
		err = ErrNotFound
	}
	return user.Role, err
}
