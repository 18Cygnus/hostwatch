package config

import "github.com/18cygnus/hostwatch/internal/store/sqlitex"

func BackupLocalDir(tx *sqlitex.Tx) (dir string, err error) {
	return dir, tx.QueryRow("SELECT local_dir FROM backup_settings").Scan(&dir)
}
