package config

import (
	"context"
	"encoding/json/jsontext"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const quietFields = `'timezone', timezone, 'quiet_enabled', json(iif(quiet_enabled, 'true', 'false')),
	'quiet_start', quiet_start, 'quiet_end', quiet_end, 'digest_time', digest_time`

const adminFields = quietFields + `, 'public_url', coalesce(public_url, ''), 'on_call_label', on_call_label,
	'agent_interval_seconds', agent_interval_seconds, 'enrollment_token_ttl_seconds', enrollment_token_ttl_seconds,
	'startup_grace_intervals', startup_grace_intervals, 'restore_grace_seconds', restore_grace_seconds, 'max_hosts', max_hosts,
	'allow_private_targets', json(iif(allow_private_targets, 'true', 'false')),
	'session_idle_hours', session_idle_hours, 'session_absolute_hours', session_absolute_hours, 'invite_ttl_hours', invite_ttl_hours,
	'group_wait_seconds', group_wait_seconds, 'group_interval_seconds', group_interval_seconds,
	'heartbeat_url_set', json(iif(heartbeat_url_enc IS NULL, 'false', 'true')),
	'heartbeat_needs_reentry', json(iif(heartbeat_needs_reentry, 'true', 'false')),
	'retention_samples_hours', retention_samples_hours, 'retention_disk_points_hours', retention_disk_points_hours,
	'retention_rollup_1m_days', retention_rollup_1m_days, 'retention_rollup_1h_days', retention_rollup_1h_days,
	'retention_check_results_days', retention_check_results_days, 'retention_check_rollups_days', retention_check_rollups_days,
	'retention_events_days', retention_events_days, 'retention_audit_days', retention_audit_days,
	'retention_incident_days', retention_incident_days, 'updated_at', strftime('%Y-%m-%dT%H:%M:%SZ', updated_at, 'unixepoch')`

func HubSettings(ctx context.Context, tx *sqlitex.Tx, admin bool) (settings jsontext.Value, err error) {
	fields := quietFields
	if admin {
		fields = adminFields
	}
	return settings, tx.QueryRowContext(ctx, "SELECT json_object("+fields+") FROM hub_settings").Scan((*[]byte)(&settings))
}

func Addressing(ctx context.Context, tx *sqlitex.Tx) (publicURL, timezone string, err error) {
	err = tx.QueryRowContext(ctx, "SELECT coalesce(public_url, ''), timezone FROM hub_settings").Scan(&publicURL, &timezone)
	return publicURL, timezone, err
}

func UpdateHubSettings(ctx context.Context, tx *sqlitex.Tx, columns map[string]any, now time.Time) error {
	set, args := []string{"updated_at = ?"}, []any{now.Unix()}
	for _, column := range slices.Sorted(maps.Keys(columns)) {
		set, args = append(set, column+" = ?"), append(args, columns[column])
	}
	_, err := tx.ExecContext(ctx, "UPDATE hub_settings SET "+strings.Join(set, ", "), args...)
	return err
}
