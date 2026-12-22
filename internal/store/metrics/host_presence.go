package metrics

import (
	"context"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type Push struct {
	HostID, RemoteIP, AgentVersion string
	Received, SkewMS, LastSampleTS int64
	ShiftMS, Uptime                *int64
	IntervalSeconds                int
}

func EnsurePresence(ctx context.Context, tx *sqlitex.Tx, hostID string, at int64) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO host_presence (host_id, last_seen_at) VALUES (?, ?) ON CONFLICT DO NOTHING", hostID, at)
	return err
}

func Touch(ctx context.Context, tx *sqlitex.Tx, hostID string, at int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO host_presence (host_id, last_seen_at) VALUES (?, ?)
		ON CONFLICT(host_id) DO UPDATE SET last_seen_at = max(last_seen_at, excluded.last_seen_at)`, hostID, at)
	return err
}

func SetSkew(ctx context.Context, tx *sqlitex.Tx, hostID string, skewMS int64) error {
	_, err := tx.ExecContext(ctx, "UPDATE host_presence SET clock_skew_ms = ? WHERE host_id = ?", skewMS, hostID)
	return err
}

func ClockShift(ctx context.Context, tx *sqlitex.Tx, hostID string) (shiftMS *int64, err error) {
	err = tx.QueryRowContext(ctx, "SELECT clock_shift_ms FROM host_presence WHERE host_id = ?", hostID).Scan(&shiftMS)
	return shiftMS, err
}

func SetPresence(ctx context.Context, tx *sqlitex.Tx, p Push) error {
	_, err := tx.ExecContext(ctx, `UPDATE host_presence SET first_seen_at = coalesce(first_seen_at, ?1), reported_interval_seconds = ?2,
		last_remote_ip = ?3, last_agent_version = ?4, clock_skew_ms = ?5,
		clock_shift_ms = CASE WHEN ?8 > 0 THEN ?6 ELSE clock_shift_ms END,
		last_uptime_seconds = CASE WHEN ?8 >= coalesce(last_sample_ts, 0) THEN coalesce(?7, last_uptime_seconds) ELSE last_uptime_seconds END,
		last_sample_ts = nullif(max(coalesce(last_sample_ts, 0), ?8), 0) WHERE host_id = ?9`,
		p.Received, p.IntervalSeconds, p.RemoteIP, p.AgentVersion, p.SkewMS, p.ShiftMS, p.Uptime, p.LastSampleTS, p.HostID)
	return err
}

func DeleteHost(ctx context.Context, tx *sqlitex.Tx, hostID string) error {
	for _, table := range []string{"host_samples", "host_disks_1m", "host_presence", "host_rollups_1m", "host_rollups_1h"} {
		if _, err := tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE host_id = ?", hostID); err != nil {
			return err
		}
	}
	return nil
}
