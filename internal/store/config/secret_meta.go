package config

import "github.com/18cygnus/hostwatch/internal/store/sqlitex"

func MarkKeyMissing(tx *sqlitex.Tx) error {
	_, err := tx.Exec("UPDATE secret_meta SET key_state = 'missing' WHERE master_key_id IS NOT NULL")
	return err
}

func ScanSecrets(tx *sqlitex.Tx, keyID string) (previous, state string, err error) {
	if err := tx.QueryRow("SELECT coalesce(master_key_id, '') FROM secret_meta").Scan(&previous); err != nil {
		return "", "", err
	}
	for _, statement := range []string{
		"UPDATE notification_channels SET needs_reentry = config_enc IS NULL OR lower(hex(substr(config_enc, 2, 8))) IS NOT ?1",
		"UPDATE backup_settings SET s3_needs_reentry = s3_secret_enc IS NOT NULL AND lower(hex(substr(s3_secret_enc, 2, 8))) IS NOT ?1",
		"UPDATE hub_settings SET heartbeat_needs_reentry = heartbeat_url_enc IS NOT NULL AND lower(hex(substr(heartbeat_url_enc, 2, 8))) IS NOT ?1",
	} {
		if _, err := tx.Exec(statement, keyID); err != nil {
			return "", "", err
		}
	}
	err = tx.QueryRow(`UPDATE secret_meta SET
		key_state = CASE
			WHEN NOT (EXISTS (SELECT 1 FROM notification_channels WHERE needs_reentry AND config_enc IS NOT NULL)
				OR (SELECT s3_needs_reentry FROM backup_settings)
				OR (SELECT heartbeat_needs_reentry FROM hub_settings)) THEN 'ok'
			WHEN key_state = 'missing' AND (master_key_id = ?1
				OR NOT EXISTS (SELECT 1 FROM json_each(known_key_ids) WHERE value = ?1)) THEN 'missing'
			ELSE 'mismatch'
		END,
		known_key_ids = CASE
			WHEN EXISTS (SELECT 1 FROM json_each(known_key_ids) WHERE value = ?1) THEN known_key_ids
			ELSE json_insert(known_key_ids, '$[#]', ?1)
		END,
		master_key_id = ?1,
		last_checked_at = unixepoch()
		RETURNING key_state`, keyID).Scan(&state)
	return previous, state, err
}
