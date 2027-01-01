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

const (
	turnedOff        = " turned off alerts for this disk"
	closedForOffDisk = "(i.resolve_reason IS 'out_of_scope' AND i.lede LIKE '%" + turnedOff + ".')"
)

func CloseUnwatchedDisk(ctx context.Context, tx *sqlitex.Tx, hostID, mount string, c Closing) ([]IncidentRef, error) {
	c.Reason, c.Event, c.Text = "out_of_scope", "resolved", "Closed because "+c.ActorLabel+turnedOff
	closed, err := closeIncidents(ctx, tx, "subject_type = 'host' AND substr(dedup_key, instr(dedup_key, '|host:') + 6) = ?1", hostID+"|mount:"+mount, c)
	for i := range closed {
		if _, err := tx.ExecContext(ctx, "UPDATE incidents SET lede = ? WHERE id = ?", c.Text+".", closed[i].ID); err != nil {
			return nil, err
		}
		closed[i].Said = closed[i].Title + " closed. " + c.ActorLabel + turnedOff + "."
	}
	return closed, err
}
