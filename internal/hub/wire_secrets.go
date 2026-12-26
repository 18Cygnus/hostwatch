package hub

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/secrets"
	"github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

var (
	checkOutside   = secrets.CheckOutside
	folderPatience = 5 * time.Second
)

func StartSecrets(ctx context.Context, db *sqlitex.DB, configDir, dataDir string, lookup func(string) (string, bool)) (secrets.Key, error) {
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
	key, _, err := secrets.Load(configDir, lookup)
	missing := errors.Is(err, secrets.ErrNoKey)
	if err != nil && !missing {
		return secrets.Key{}, err
	}
	if err := checkOutside(dataDir, configDir, lookup); err != nil {
		return secrets.Key{}, err
	}
	answer := make(chan error, 1)
	go func() { answer <- checkOutside(backupDir, configDir, lookup) }()
	select {
	case err := <-answer:
		if err != nil {
			return secrets.Key{}, err
		}
	case <-clock.After(folderPatience):
		slog.Warn("the backup folder does not answer, the hub starts without it: is its disk or network share connected?", "folder", backupDir)
	}
	if missing {
		if err := db.Hostwatch.Writer.Do(ctx, config.MarkKeyMissing); err != nil {
			return secrets.Key{}, err
		}
		if key, err = secrets.Create(ctx, configDir); err != nil {
			return secrets.Key{}, fmt.Errorf("no master key in %s and a new one cannot be created, put the key file back or make the folder writable: %w", configDir, err)
		}
	}
	var previous, state string
	if err := db.Hostwatch.Writer.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		previous, state, err = config.ScanSecrets(tx, key.ID())
		return err
	}); err != nil {
		return secrets.Key{}, err
	}
	switch {
	case previous != "" && previous != key.ID():
		slog.Warn("the master key changed: put the previous key back, or store the new recovery key (hw master-key show)",
			"previous_key_id", previous, "key_id", key.ID(), "key_state", state)
	case state != "ok":
		slog.Warn("stored secrets need to be entered again", "key_state", state, "key_id", key.ID())
	}
	return key, nil
}
