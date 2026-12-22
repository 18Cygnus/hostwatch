package auth

import (
	"context"
	"errors"
	"time"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func (s *Service) UpdateProfile(ctx context.Context, p Principal, displayName *string, dismissed *bool, c Client) (u storeconfig.User, err error) {
	err = s.db.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		if u, err = storeconfig.UserByID(ctx, tx, p.User.ID); err != nil {
			return err
		}
		now := s.clock.Now()
		if displayName != nil {
			u.DisplayName = *displayName
		}
		switch {
		case dismissed == nil:
		case !*dismissed:
			u.OnboardingDismissedAt = time.Time{}
		case u.OnboardingDismissedAt.IsZero():
			u.OnboardingDismissedAt = now
		}
		if err := storeconfig.UpdateProfile(ctx, tx, u, now); err != nil {
			return err
		}
		return s.write(tx, p, c, "me.update", "user", u.ID)
	})
	return u, err
}

func (s *Service) ChangePassword(ctx context.Context, p Principal, current, next string, c Client) (string, Quota, error) {
	quota, finish := s.throttle.attempt(s.clock.Now(), c.Key, p.User.Email)
	if quota.Wait > 0 {
		return "", quota, ErrLocked
	}
	secret, err := s.changePassword(ctx, p, current, next, c)
	switch {
	case err == nil:
		finish(succeeded)
	case !errors.Is(err, ErrInvalidCredentials):
		finish(abandoned)
	}
	return secret, quota, err
}

func (s *Service) changePassword(ctx context.Context, p Principal, current, next string, c Client) (string, error) {
	if !validPassword(next) {
		return "", ErrPasswordLength
	}
	match, err := s.verify(ctx, current, p.User.PasswordHash)
	if err != nil {
		return "", err
	}
	if !match {
		e := s.entry(p, c, "me.password_change", "user", p.User.ID)
		e.Outcome = "denied"
		s.record(ctx, e)
		return "", ErrInvalidCredentials
	}
	hash, err := s.HashPassword(ctx, next)
	if err != nil {
		return "", err
	}
	secret := newSecret()
	err = s.db.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		session, user, err := storeconfig.SessionByHash(ctx, tx, p.Session.TokenHash)
		switch {
		case errors.Is(err, ErrNotFound):
			return ErrUnauthenticated
		case err != nil:
			return err
		case !user.DisabledAt.IsZero():
			return ErrUnauthenticated
		case user.PasswordHash != p.User.PasswordHash:
			return ErrInvalidCredentials
		}
		now := s.clock.Now()
		if err := storeconfig.SetPassword(ctx, tx, user.ID, hash, now); err != nil {
			return err
		}
		if err := storeconfig.RevokeOtherSessions(ctx, tx, user.ID, session.ID, "password_change", now); err != nil {
			return err
		}
		if err := storeconfig.RotateSession(ctx, tx, session.ID, digest(secret)); err != nil {
			return err
		}
		return s.write(tx, p, c, "me.password_change", "user", user.ID)
	})
	if err != nil {
		return "", err
	}
	return secret, nil
}
