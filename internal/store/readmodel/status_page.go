package readmodel

import (
	"context"
	"database/sql"
	"encoding/json/jsontext"
	"strings"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const rfc3339 = `'%Y-%m-%dT%H:%M:%SZ'`

const warnings = `(SELECT json_group_array(w) FROM (
	SELECT 'public_url_not_https' AS w WHERE @insecure
	UNION ALL SELECT 'secrets_need_reentry' WHERE EXISTS (SELECT 1 FROM notification_channels WHERE needs_reentry)
		OR (SELECT s3_needs_reentry FROM backup_settings) OR (SELECT heartbeat_needs_reentry FROM hub_settings)
	UNION ALL SELECT 'wake_channels_failing' WHERE EXISTS (SELECT 1 FROM hosts) AND EXISTS (SELECT 1 FROM alert_rules r WHERE r.enabled AND r.urgency = 'wake'
		AND NOT EXISTS (SELECT 1 FROM alert_rule_channels a JOIN notification_channels c ON c.id = a.channel_id
			WHERE a.rule_id = r.id AND c.enabled AND NOT c.needs_reentry AND (coalesce(c.last_error, 'telegram_no_topic') LIKE 'telegram_no_topic%'
				OR EXISTS (SELECT 1 FROM metrics.metrics_meta WHERE key = 'channel.forgiven:' || c.id AND value = c.last_error_at))))
	UNION ALL SELECT 'backup_stale' WHERE ` + backupStale + `
	UNION ALL SELECT 'heartbeat_failing' WHERE EXISTS (SELECT 1 FROM hub_settings WHERE heartbeat_url_enc IS NOT NULL AND NOT heartbeat_needs_reentry)
		AND EXISTS (SELECT 1 FROM metrics.metrics_meta WHERE key = 'heartbeat.last_error')
	UNION ALL SELECT 'max_hosts_reached' WHERE (SELECT count(*) FROM hosts) >= (SELECT max_hosts FROM hub_settings)
	UNION ALL SELECT 'hub_stalling' WHERE @stalling))`

const backupStale = `(SELECT enabled AND (coalesce(iif(last_success_at > @now + 3600, NULL, last_success_at), (SELECT created_at FROM hub_settings)) < @now - stale_after_hours * 3600
	OR ` + s3Stale + `) FROM backup_settings)`

type StatusInput struct {
	Now, StartedAt  int64
	Uptime          int64
	Version         string
	Insecure, Admin bool
	Held            string
	Stalling        bool
	WithoutMetrics  bool
}

var withoutMetrics = strings.NewReplacer("metrics.metrics_meta", "(SELECT '' AS key, '' AS value, 0 AS updated_at WHERE 0)",
	"(SELECT page_count FROM pragma_page_count('metrics')) * (SELECT page_size FROM pragma_page_size('metrics'))", "0")

func (in StatusInput) over(query string) string {
	if in.WithoutMetrics {
		return withoutMetrics.Replace(query)
	}
	return query
}

func (in StatusInput) args() []any {
	return []any{sql.Named("now", in.Now), sql.Named("started", in.StartedAt), sql.Named("uptime", in.Uptime), sql.Named("version", in.Version),
		sql.Named("insecure", in.Insecure), sql.Named("admin", in.Admin), sql.Named("held", in.Held), sql.Named("stalling", in.Stalling)}
}

func Warnings(ctx context.Context, tx *sqlitex.Tx, in StatusInput) (list jsontext.Value, err error) {
	return list, tx.QueryRowContext(ctx, "SELECT "+warnings, in.args()...).Scan((*[]byte)(&list))
}

func HubStatus(ctx context.Context, tx *sqlitex.Tx, in StatusInput) (status jsontext.Value, err error) {
	at := func(expr string) string { return "strftime(" + rfc3339 + ", " + expr + ", 'unixepoch')" }
	return status, tx.QueryRowContext(ctx, in.over(`SELECT json_object(
		'now', `+at("@now")+`, 'version', @version, 'latest_agent_version', @version,
		'started_at', `+at("@started")+`, 'uptime_seconds', @uptime,
		'public_url', coalesce(h.public_url, ''), 'https', json(iif(h.public_url GLOB 'https://*', 'true', 'false')),
		'restored_at', `+at("h.restored_at")+`,
		'restored_backup_at', `+at("h.restored_backup_at")+`,
		'restore_grace_until', `+at("iif(h.restored_at + h.restore_grace_seconds > @now, h.restored_at + h.restore_grace_seconds, NULL)")+`,
		'startup_grace_until', `+at(`(SELECT CAST(value AS INTEGER) FROM metrics.metrics_meta
			WHERE key = 'startup.grace_until' AND CAST(value AS INTEGER) > @now)`)+`,
		'offline_since', `+at("(SELECT nullif(value ->> 'cut', 0) FROM metrics.metrics_meta WHERE key = 'hub.outage')")+`,
		'dns_failing_since', `+at(`(SELECT nullif(value ->> 'cut', 0) FROM metrics.metrics_meta WHERE key = 'hub.names'
			AND NOT EXISTS (SELECT 1 FROM metrics.metrics_meta WHERE key = 'hub.outage' AND value ->> 'cut' > 0))`)+`,
		'secrets', json_object('state', m.key_state, 'key_id', iif(@admin, m.master_key_id, NULL),
			'needs_reentry', json((SELECT json_group_array(json_object('kind', kind, 'id', id, 'label', label)) FROM (
				SELECT 'channel' AS kind, id, name AS label FROM notification_channels WHERE needs_reentry AND @admin
				UNION ALL SELECT 'backup_s3', NULL, 'S3 backup target' FROM backup_settings WHERE s3_needs_reentry AND @admin
				UNION ALL SELECT 'heartbeat', NULL, 'Heartbeat URL' FROM hub_settings WHERE heartbeat_needs_reentry AND @admin)))),
		'heartbeat', json_object('configured', json(iif(h.heartbeat_url_enc IS NULL, 'false', 'true')),
			'skipped_reason', iif(@admin AND h.heartbeat_url_enc IS NOT NULL, nullif(@held, ''), NULL),
			'last_ok_at', `+at("(SELECT CAST(value AS INTEGER) FROM metrics.metrics_meta WHERE key = 'heartbeat.last_ok')")+`,
			'last_error', (SELECT value FROM metrics.metrics_meta WHERE key = 'heartbeat.last_error'),
			'last_error_at', `+at("(SELECT updated_at FROM metrics.metrics_meta WHERE key = 'heartbeat.last_error')")+`),
		'backup', json_object(
			'last_run_at', `+at("(SELECT max(started_at) FROM backup_runs)")+`,
			'last_success_at', `+at("b.last_success_at")+`,
			'last_status', (SELECT status FROM backup_runs ORDER BY rowid DESC LIMIT 1),
			'stale', json(iif(`+backupStale+`, 'true', 'false')), 'stale_after_hours', b.stale_after_hours),
		'storage', json_object(
			'config_db_bytes', (SELECT page_count FROM pragma_page_count()) * (SELECT page_size FROM pragma_page_size()),
			'metrics_db_bytes', (SELECT page_count FROM pragma_page_count('metrics')) * (SELECT page_size FROM pragma_page_size('metrics'))),
		'counts', json_object('hosts', (SELECT count(*) FROM hosts), 'checks', (SELECT count(*) FROM checks),
			'rules_enabled', (SELECT count(*) FROM alert_rules WHERE enabled)),
		'onboarding', json_object(
			'host_added', json(iif(EXISTS (SELECT 1 FROM hosts), 'true', 'false')),
			'channel_tested', json(iif(EXISTS (SELECT 1 FROM notification_channels WHERE last_test_ok), 'true', 'false')),
			'heartbeat_configured', json(iif(h.heartbeat_url_enc IS NULL, 'false', 'true')),
			's3_configured', json(iif(b.s3_enabled AND NOT `+s3Stale+` AND (SELECT ok FROM (
				SELECT started_at AS at, s3_status = 'ok' AS ok FROM backup_runs WHERE s3_status <> 'none'
				UNION ALL SELECT ts, outcome = 'ok' FROM audit_events
					WHERE target_type = 'backup_target' AND target_id = 's3' AND action = 'backup.test_target' AND meta_json ->> 'draft' IS NULL) ORDER BY at DESC LIMIT 1), 'true', 'false')),
			'backup_succeeded', json(iif(EXISTS (SELECT 1 FROM backup_runs WHERE status = 'ok'), 'true', 'false'))),
		'warnings', json(iif(@admin, `+warnings+`, '[]')))
		FROM hub_settings h JOIN backup_settings b JOIN secret_meta m`), in.args()...).Scan((*[]byte)(&status))
}
