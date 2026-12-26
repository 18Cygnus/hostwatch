package config

import (
	"context"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type BackupRun struct {
	ID, Trigger, Status, AppVersion, S3Status string
	StartedAt                                 int64
	SchemaVersion                             int
	FinishedAt, SizeBytes, LocalDeletedAt     *int64
	VerifiedAt                                *int64
	SHA256, MasterKeyID, LocalPath, S3Key     *string
	RequestedBy, RequestedByName, Error       *string
}

const backupRuns = `SELECT b.id, b.trigger, b.status, b.app_version, b.s3_status, b.started_at, b.schema_version, b.finished_at,
	b.size_bytes, b.local_deleted_at, b.verified_at, b.sha256, b.master_key_id, b.local_path, b.s3_key, b.requested_by, u.display_name, b.error
	FROM backup_runs b LEFT JOIN users u ON u.id = b.requested_by `

func queryBackupRuns(ctx context.Context, tx *sqlitex.Tx, where string, args ...any) ([]BackupRun, error) {
	rows, err := tx.QueryContext(ctx, backupRuns+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BackupRun
	for rows.Next() {
		var r BackupRun
		if err := rows.Scan(&r.ID, &r.Trigger, &r.Status, &r.AppVersion, &r.S3Status, &r.StartedAt, &r.SchemaVersion, &r.FinishedAt,
			&r.SizeBytes, &r.LocalDeletedAt, &r.VerifiedAt, &r.SHA256, &r.MasterKeyID, &r.LocalPath, &r.S3Key, &r.RequestedBy,
			&r.RequestedByName, &r.Error); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func UnsettledBackups(ctx context.Context, tx *sqlitex.Tx) ([]BackupRun, error) {
	return queryBackupRuns(ctx, tx, `WHERE b.status = 'running' OR b.status = 'failed' AND b.error = 'interrupted' AND b.local_path IS NOT NULL`)
}

func BackupNameListed(ctx context.Context, tx *sqlitex.Tx, name string) (listed bool, err error) {
	err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM backup_runs
		WHERE substr(local_path, -length(?1)) = ?1 OR substr(s3_key, -length(?1)) = ?1)`, name).Scan(&listed)
	return listed, err
}

func InsertBackupRun(ctx context.Context, tx *sqlitex.Tx, r BackupRun) error {
	if r.Trigger == "pre_upgrade" {
		if _, err := tx.ExecContext(ctx, "DELETE FROM backup_runs WHERE trigger = 'pre_upgrade' AND status <> 'ok'"); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO backup_runs (id, trigger, status, started_at, app_version, schema_version, master_key_id, local_path, requested_by)
		VALUES (?, ?, 'running', ?, ?, ?, ?, ?, ?)`, r.ID, r.Trigger, r.StartedAt, r.AppVersion, r.SchemaVersion, r.MasterKeyID, r.LocalPath, r.RequestedBy)
	return err
}

func BackupSucceeded(ctx context.Context, tx *sqlitex.Tx, id, sha256 string, size, now int64) error {
	if _, err := tx.ExecContext(ctx, "UPDATE backup_runs SET status = 'ok', sha256 = ?, size_bytes = ?, finished_at = ?, error = NULL WHERE id = ?",
		sha256, size, now, id); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "UPDATE backup_settings SET last_success_at = ?", now)
	return err
}

func BackupFailed(ctx context.Context, tx *sqlitex.Tx, id, code string, now int64) error {
	if _, err := tx.ExecContext(ctx, "UPDATE backup_runs SET status = 'failed', error = ?, finished_at = ? WHERE id = ?", code, now, id); err != nil {
		return err
	}
	return BackupError(ctx, tx, code, now)
}

func ScheduledBackups(ctx context.Context, tx *sqlitex.Tx, from, to int64) (done, attempts int, err error) {
	err = tx.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE status <> 'failed'), count(*)
		FROM backup_runs WHERE trigger = 'scheduled' AND started_at >= ? AND started_at < ?`, from, to).Scan(&done, &attempts)
	return done, attempts, err
}

type KeptBackup struct {
	ID, Trigger, AppVersion, Path string
	Size                          int64
	SchemaVersion                 int
	Held, Unusable                bool
}

func KeptBackups(ctx context.Context, tx *sqlitex.Tx) ([]KeptBackup, error) {
	return keptBackups(ctx, tx, "local_path", "b.local_deleted_at IS NULL")
}

func RemoteBackups(ctx context.Context, tx *sqlitex.Tx) ([]KeptBackup, error) {
	return keptBackups(ctx, tx, "s3_key", "TRUE")
}

func keptBackups(ctx context.Context, tx *sqlitex.Tx, column, where string) ([]KeptBackup, error) {
	rows, err := tx.QueryContext(ctx, `SELECT b.id, b.trigger, b.app_version, b.`+column+`, b.size_bytes, b.schema_version,
		b.trigger = 'pre_upgrade' AND NOT EXISTS (SELECT 1 FROM backup_runs s WHERE s.trigger = 'scheduled'
			AND s.status = 'ok' AND s.error IS NOT 'verify_failed' AND s.schema_version > b.schema_version),
		b.error IS 'verify_failed'
		FROM backup_runs b WHERE b.status = 'ok' AND b.`+column+` IS NOT NULL AND `+where+` ORDER BY b.rowid DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []KeptBackup
	for rows.Next() {
		var k KeptBackup
		if err := rows.Scan(&k.ID, &k.Trigger, &k.AppVersion, &k.Path, &k.Size, &k.SchemaVersion, &k.Held, &k.Unusable); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func PruneBackup(ctx context.Context, tx *sqlitex.Tx, id string, now int64) error {
	_, err := tx.ExecContext(ctx, "UPDATE backup_runs SET local_deleted_at = ? WHERE id = ?", now, id)
	return err
}

func PrunedFiles(ctx context.Context, tx *sqlitex.Tx) ([]BackupRun, error) {
	return queryBackupRuns(ctx, tx, "WHERE b.local_deleted_at IS NOT NULL AND b.local_path IS NOT NULL")
}

func ForgetBackupFile(ctx context.Context, tx *sqlitex.Tx, id string) error {
	_, err := tx.ExecContext(ctx, "UPDATE backup_runs SET local_path = NULL WHERE id = ?", id)
	return err
}

func BackupRunByID(ctx context.Context, tx *sqlitex.Tx, id string) (BackupRun, error) {
	return oneBackupRun(ctx, tx, "WHERE b.id = ?", id)
}

func oneBackupRun(ctx context.Context, tx *sqlitex.Tx, where string, args ...any) (BackupRun, error) {
	runs, err := queryBackupRuns(ctx, tx, where, args...)
	if err == nil && len(runs) == 0 {
		err = ErrNotFound
	}
	if err != nil {
		return BackupRun{}, err
	}
	return runs[0], nil
}

func BackupRuns(ctx context.Context, tx *sqlitex.Tx, beforeStarted int64, beforeID string, limit int) ([]BackupRun, error) {
	return queryBackupRuns(ctx, tx, "WHERE ?1 = '' OR (b.started_at, b.id) < (?2, ?1) ORDER BY b.started_at DESC, b.id DESC LIMIT ?3",
		beforeID, beforeStarted, limit)
}

func RecordVerification(ctx context.Context, tx *sqlitex.Tx, id string, good bool, now int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE backup_runs SET verified_at = iif(?1, ?2, NULL),
		error = iif(?1, nullif(error, 'verify_failed'), 'verify_failed') WHERE id = ?3`,
		good, now, id)
	return err
}
