package config

import (
	"context"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func BackupLocalDir(tx *sqlitex.Tx) (dir string, err error) {
	return dir, tx.QueryRow("SELECT local_dir FROM backup_settings").Scan(&dir)
}

func BackupRule(ctx context.Context, tx *sqlitex.Tx) (enabled bool, staleAfterHours int, err error) {
	err = tx.QueryRowContext(ctx, "SELECT enabled, stale_after_hours FROM backup_settings").Scan(&enabled, &staleAfterHours)
	return enabled, staleAfterHours, err
}
