package hub

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"

	"github.com/18cygnus/hostwatch/internal/secrets"
	"github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func StartSecrets(ctx context.Context, db *sqlitex.DB, configDir, dataDir string, getenv func(string) string) (secrets.Key, error) {
	var backupDir string
	if err := db.Hostwatch.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		backupDir, err = config.BackupLocalDir(tx)
		return err
	}); err != nil {
		return secrets.Key{}, err
	}
	if !filepath.IsAbs(backupDir) {
		backupDir = filepath.Join(dataDir, backupDir)
	}
	key, _, err := secrets.Load(configDir, getenv)
	missing := errors.Is(err, secrets.ErrNoKey)
	if err != nil && !missing {
		return secrets.Key{}, err
	}
	if err := secrets.CheckOutside(backupDir, configDir, getenv); err != nil {
		return secrets.Key{}, err
	}
	if missing {
		if err := db.Hostwatch.Writer.Do(ctx, config.MarkKeyMissing); err != nil {
			return secrets.Key{}, err
		}
		if key, err = secrets.Create(configDir); err != nil {
			return secrets.Key{}, err
		}
	}
	var state string
	if err := db.Hostwatch.Writer.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		state, err = config.ScanSecrets(tx, key.ID())
		return err
	}); err != nil {
		return secrets.Key{}, err
	}
	if state != "ok" {
		slog.Warn("stored secrets need to be entered again", "key_state", state, "key_id", key.ID())
	}
	return key, nil
}
