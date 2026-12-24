package config

import (
	"context"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func BackupLocalDir(tx *sqlitex.Tx) (dir string, err error) {
	return dir, tx.QueryRow("SELECT local_dir FROM backup_settings").Scan(&dir)
}

func StaleAfterHours(ctx context.Context, tx *sqlitex.Tx) (hours int, err error) {
	return hours, tx.QueryRowContext(ctx, "SELECT stale_after_hours FROM backup_settings").Scan(&hours)
}
