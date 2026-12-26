package config

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func BackupLocalDir(tx *sqlitex.Tx) (dir string, err error) {
	return dir, tx.QueryRow("SELECT local_dir FROM backup_settings").Scan(&dir)
}

func BackupRule(ctx context.Context, tx *sqlitex.Tx) (enabled bool, staleAfterHours int, err error) {
	err = tx.QueryRowContext(ctx, "SELECT enabled, stale_after_hours FROM backup_settings").Scan(&enabled, &staleAfterHours)
	return enabled, staleAfterHours, err
}

type BackupPlan struct {
	Enabled, PreUpgrade              bool
	ScheduleTime, Timezone, LocalDir string
	InstanceID, MasterKeyID          string
	PreviousVersion                  string
	KeepCount, SchemaVersion         int
	SetupCompletedAt, LastSuccessAt  int64
}

func ReadBackupPlan(ctx context.Context, tx *sqlitex.Tx) (p BackupPlan, err error) {
	err = tx.QueryRowContext(ctx, `SELECT b.enabled, b.pre_upgrade_enabled, b.schedule_time, h.timezone, b.local_dir, h.instance_id,
			coalesce(m.master_key_id, ''), b.keep_count, (SELECT max(version) FROM schema_migrations),
			coalesce(h.setup_completed_at, 0), coalesce(b.last_success_at, 0),
			coalesce((SELECT app_version FROM backup_runs WHERE status = 'ok' AND trigger <> 'pre_upgrade' ORDER BY rowid DESC LIMIT 1),
				(SELECT app_version FROM schema_migrations ORDER BY version DESC LIMIT 1))
		FROM backup_settings b JOIN hub_settings h JOIN secret_meta m`).Scan(&p.Enabled, &p.PreUpgrade, &p.ScheduleTime, &p.Timezone,
		&p.LocalDir, &p.InstanceID, &p.MasterKeyID, &p.KeepCount, &p.SchemaVersion, &p.SetupCompletedAt, &p.LastSuccessAt,
		&p.PreviousVersion)
	return p, err
}

type BackupSettings struct {
	Enabled, PreUpgrade, S3Enabled, S3PathStyle, S3SecretSet, S3NeedsReentry bool
	ScheduleTime, LocalDir, S3Prefix, Timezone                               string
	KeepCount, StaleAfterHours                                               int
	S3Endpoint, S3Bucket, S3Region, S3AccessKey, LastError                   *string
	LastSuccessAt, LastErrorAt                                               *int64
}

func ReadBackupSettings(ctx context.Context, tx *sqlitex.Tx) (s BackupSettings, err error) {
	err = tx.QueryRowContext(ctx, `SELECT b.enabled, b.pre_upgrade_enabled, b.s3_enabled, b.s3_path_style, b.s3_secret_enc IS NOT NULL,
			b.s3_needs_reentry, b.schedule_time, b.local_dir, b.s3_prefix, h.timezone, b.keep_count, b.stale_after_hours, b.s3_endpoint,
			b.s3_bucket, b.s3_region, b.s3_access_key, b.last_error, b.last_success_at, b.last_error_at
		FROM backup_settings b JOIN hub_settings h`).Scan(&s.Enabled, &s.PreUpgrade, &s.S3Enabled, &s.S3PathStyle, &s.S3SecretSet,
		&s.S3NeedsReentry, &s.ScheduleTime, &s.LocalDir, &s.S3Prefix, &s.Timezone, &s.KeepCount, &s.StaleAfterHours, &s.S3Endpoint,
		&s.S3Bucket, &s.S3Region, &s.S3AccessKey, &s.LastError, &s.LastSuccessAt, &s.LastErrorAt)
	return s, err
}

func UpdateBackupSettings(ctx context.Context, tx *sqlitex.Tx, columns map[string]any, now time.Time) error {
	set, args := []string{"updated_at = ?"}, []any{now.Unix()}
	for _, column := range slices.Sorted(maps.Keys(columns)) {
		set, args = append(set, column+" = ?"), append(args, columns[column])
	}
	_, err := tx.ExecContext(ctx, "UPDATE backup_settings SET "+strings.Join(set, ", "), args...)
	return err
}
