package config

import (
	"context"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func SetDiskAlerts(ctx context.Context, tx *sqlitex.Tx, hostID, mount string, on bool, userID string, now int64) (changed bool, err error) {
	if on {
		return changedOne(tx.ExecContext(ctx, "DELETE FROM disk_alerts_off WHERE host_id = ? AND mount = ?", hostID, mount))
	}
	return changedOne(tx.ExecContext(ctx, "INSERT INTO disk_alerts_off (host_id, mount, off_by, off_at) VALUES (?, ?, nullif(?, ''), ?) ON CONFLICT DO NOTHING",
		hostID, mount, userID, now))
}

func CloseUnwatchedDisk(ctx context.Context, tx *sqlitex.Tx, hostID, mount string, c Closing) ([]IncidentRef, error) {
	return closeIncidents(ctx, tx, "subject_type = 'host' AND substr(dedup_key, instr(dedup_key, '|host:') + 6) = ?1", hostID+"|mount:"+mount, c)
}
