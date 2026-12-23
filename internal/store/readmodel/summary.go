package readmodel

import (
	"context"
	"database/sql"
	"math"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const (
	fleet = `SELECT h.id, coalesce(p.first_seen_at, 0), coalesce(p.last_seen_at, 0),
		coalesce(p.reported_interval_seconds, s.agent_interval_seconds), h.paused_at IS NOT NULL, m.cpu_pct, m.net_tx_bps
		FROM hosts h CROSS JOIN hub_settings s
		LEFT JOIN metrics.host_presence p ON p.host_id = h.id
		LEFT JOIN metrics.host_samples m ON m.host_id = h.id
			AND m.ts = (SELECT ts FROM metrics.host_samples WHERE host_id = h.id ORDER BY ts DESC LIMIT 1)
		WHERE (?1 = '' OR h.group_id = ?1)
			AND NOT EXISTS (SELECT 1 FROM json_each(?2) t WHERE NOT EXISTS (SELECT 1 FROM host_tags g WHERE g.host_id = h.id AND g.tag_id = t.value))`
	firing = `SELECT host_id, urgency, title FROM incidents WHERE status IN ('open', 'ack') AND urgency IN ('wake', 'today') AND host_id IS NOT NULL`
)

type FleetHost struct {
	State      HostState
	CPU, NetTx sql.Null[float64]
}

func ReadFleet(ctx context.Context, tx *sqlitex.Tx, group string, tags []string) ([]FleetHost, error) {
	wake, today, err := readFiring(ctx, tx)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, fleet, group, list(tags))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var hosts []FleetHost
	for rows.Next() {
		var id string
		var h FleetHost
		if err := rows.Scan(&id, &h.State.FirstSeenAt, &h.State.LastSeenAt, &h.State.IntervalSeconds, &h.State.Paused, &h.CPU, &h.NetTx); err != nil {
			return nil, err
		}
		h.State.Wake, h.State.Today = wake[id], today[id]
		hosts = append(hosts, h)
	}
	return hosts, rows.Err()
}

func readFiring(ctx context.Context, tx *sqlitex.Tx) (wake, today map[string]string, err error) {
	rows, err := tx.QueryContext(ctx, firing)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	wake, today = map[string]string{}, map[string]string{}
	for rows.Next() {
		var host, urgency, title string
		if err := rows.Scan(&host, &urgency, &title); err != nil {
			return nil, nil, err
		}
		if urgency == "wake" {
			wake[host] = title
		} else {
			today[host] = title
		}
	}
	return wake, today, rows.Err()
}

func finite(v sql.Null[float64]) *float64 {
	if !v.Valid || math.IsInf(v.V, 0) || math.IsNaN(v.V) {
		return nil
	}
	return &v.V
}
