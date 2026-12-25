package auth

import (
	"context"
	"errors"
	"strings"

	"github.com/18cygnus/hostwatch/internal/audit"
	"github.com/18cygnus/hostwatch/internal/ids"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

var ErrNotSetUp = errors.New("auth: the hub is not set up")

func (s *Service) UserByEmail(ctx context.Context, email string) (u storeconfig.User, err error) {
	err = s.db.Reader.Do(ctx, func(tx *sqlitex.Tx) error {
		u, err = storeconfig.UserByEmail(ctx, tx, email)
		return err
	})
	return u, err
}

func cliEntry(action, targetType, targetID string, meta map[string]any) audit.Entry {
	return audit.Entry{ActorLabel: "cli", Action: action, TargetType: targetType, TargetID: targetID, Meta: meta}
}

func (s *Service) CreateAdmin(ctx context.Context, email, name, password, publicURL string) error {
	hash, err := s.HashPassword(ctx, password)
	if err != nil {
		return err
	}
	return s.db.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		switch _, err := storeconfig.UserByEmail(ctx, tx, email); {
		case err == nil:
			return ErrEmailTaken
		case !errors.Is(err, ErrNotFound):
			return err
		}
		now := s.clock.Now()
		admin := storeconfig.User{ID: ids.New(ids.User, now), Email: email, DisplayName: name, Role: "admin",
			PasswordHash: hash, CreatedVia: "cli", CreatedAt: now}
		if err := storeconfig.InsertUser(ctx, tx, admin); err != nil {
			return err
		}
		if err := storeconfig.CompleteSetupFromCLI(ctx, tx, publicURL, now); err != nil {
			return err
		}
		return audit.Write(tx, now, cliEntry("cli.user_create_admin", "user", admin.ID, nil))
	})
}

func (s *Service) ResetPassword(ctx context.Context, userID, password string) error {
	hash, err := s.HashPassword(ctx, password)
	if err != nil {
		return err
	}
	return s.db.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		now := s.clock.Now()
		if err := storeconfig.SetPassword(ctx, tx, userID, hash, now); err != nil {
			return err
		}
		if err := storeconfig.RevokeOtherSessions(ctx, tx, userID, "", "password_change", now); err != nil {
			return err
		}
		return audit.Write(tx, now, cliEntry("cli.user_reset_password", "user", userID, nil))
	})
}

func (s *Service) SetPublicURL(ctx context.Context, publicURL string) (previous string, err error) {
	err = s.db.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		state, err := storeconfig.ReadSetup(ctx, tx)
		if err != nil {
			return err
		}
		if !state.Completed {
			return ErrNotSetUp
		}
		settings, err := storeconfig.ReadAuthSettings(ctx, tx)
		if previous = settings.PublicURL; err != nil || previous == publicURL {
			return err
		}
		now := s.clock.Now()
		if err := storeconfig.UpdateHubSettings(ctx, tx, map[string]any{"public_url": publicURL}, now); err != nil {
			return err
		}
		meta := map[string]any{"fields": []string{"public_url"}}
		if strings.HasPrefix(previous, "https://") != strings.HasPrefix(publicURL, "https://") {
			if meta["sessions_revoked"], err = storeconfig.RevokeAllSessions(ctx, tx, "admin", now); err != nil {
				return err
			}
		}
		return audit.Write(tx, now, cliEntry("hub.settings_update", "hub_settings", "", meta))
	})
	return previous, err
}
