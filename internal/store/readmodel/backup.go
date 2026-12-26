package readmodel

const s3Copied = `(SELECT max(finished_at) FROM backup_runs WHERE status = 'ok' AND s3_status = 'ok' AND finished_at <= @now + 3600)`

const s3Clock = `coalesce(nullif(max(coalesce(` + s3Copied + `, 0), coalesce((SELECT max(ts) FROM audit_events INDEXED BY idx_audit_target
	WHERE target_type = 'backup_settings' AND action = 'backup.settings_update' AND ts <= @now + 3600
		AND EXISTS (SELECT 1 FROM json_each(meta_json, '$.fields') WHERE value IN ('s3_enabled', 's3_endpoint', 's3_bucket', 's3_prefix'))), 0),
	coalesce((SELECT restored_at FROM hub_settings WHERE restored_at <= @now + 3600), 0),
	iif(` + s3Fresh + ` OR ` + s3Due + `, @now, 0)), 0),
	(SELECT created_at FROM hub_settings))`

const s3Fresh = `(SELECT coalesce(` + s3Copied + ` >= min(last_success_at, @now - stale_after_hours * 3600), FALSE) FROM backup_settings)`

const s3Due = `(SELECT min(finished_at) BETWEEN @now - 3600 AND @now + 3600 FROM backup_runs NOT INDEXED WHERE status = 'ok'
	AND rowid > coalesce((SELECT max(rowid) FROM backup_runs WHERE s3_status = 'ok'), 0))`

const s3Stale = `(SELECT s3_enabled AND ` + s3Clock + ` < @now - stale_after_hours * 3600 FROM backup_settings)`

const s3Failure = `coalesce((SELECT error FROM backup_runs WHERE s3_status = 'failed' AND (error GLOB 's3_*' OR error = 'verify_failed')
	AND rowid > coalesce((SELECT max(rowid) FROM backup_runs WHERE s3_status = 'ok'), 0) ORDER BY rowid DESC LIMIT 1), '')`

const lastBackupError = `coalesce((SELECT error FROM backup_runs WHERE status <> 'running' AND started_at <= @now + 3600
	ORDER BY started_at DESC, id DESC LIMIT 1), '')`
