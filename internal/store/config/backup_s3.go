package config

import (
	"context"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type S3Target struct {
	Enabled, PathStyle, NeedsReentry            bool
	Endpoint, Bucket, Region, Prefix, AccessKey string
	Secret                                      []byte
}

func ReadS3Target(ctx context.Context, tx *sqlitex.Tx) (t S3Target, err error) {
	err = tx.QueryRowContext(ctx, `SELECT s3_enabled, s3_path_style, s3_needs_reentry, coalesce(s3_endpoint, ''), coalesce(s3_bucket, ''),
		coalesce(s3_region, ''), s3_prefix, coalesce(s3_access_key, ''), s3_secret_enc FROM backup_settings`).Scan(&t.Enabled, &t.PathStyle,
		&t.NeedsReentry, &t.Endpoint, &t.Bucket, &t.Region, &t.Prefix, &t.AccessKey, &t.Secret)
	return t, err
}

func NewestBackup(ctx context.Context, tx *sqlitex.Tx) (BackupRun, error) {
	return oneBackupRun(ctx, tx, `WHERE b.status = 'ok' AND b.error IS NOT 'verify_failed' AND b.local_deleted_at IS NULL
		AND b.local_path IS NOT NULL ORDER BY b.rowid DESC LIMIT 1`)
}

func S3Sending(ctx context.Context, tx *sqlitex.Tx, id, key string) error {
	_, err := tx.ExecContext(ctx, "UPDATE backup_runs SET s3_key = ? WHERE id = ?", key, id)
	return err
}

func S3Sent(ctx context.Context, tx *sqlitex.Tx, id string) error {
	_, err := tx.ExecContext(ctx, "UPDATE backup_runs SET s3_status = 'ok', error = iif(error IS 'verify_failed', error, NULL) WHERE id = ?", id)
	return err
}

func S3Failed(ctx context.Context, tx *sqlitex.Tx, id, code string, now int64) error {
	if _, err := tx.ExecContext(ctx, "UPDATE backup_runs SET s3_status = 'failed', error = iif(error IS 'verify_failed', error, ?) WHERE id = ?",
		code, id); err != nil {
		return err
	}
	return BackupError(ctx, tx, code, now)
}

func BackupError(ctx context.Context, tx *sqlitex.Tx, code string, now int64) error {
	_, err := tx.ExecContext(ctx, "UPDATE backup_settings SET last_error = ?, last_error_at = ?", code, now)
	return err
}

func ForgetRemoteBackup(ctx context.Context, tx *sqlitex.Tx, id string) error {
	_, err := tx.ExecContext(ctx, "UPDATE backup_runs SET s3_key = NULL WHERE id = ?", id)
	return err
}
