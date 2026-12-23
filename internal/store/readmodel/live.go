package readmodel

import (
	"context"
	"database/sql"
	"encoding/json/jsontext"
	"errors"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type LiveHost struct {
	ID, Name string
	SampleTS int64
	State    HostState
}

func LiveHosts(ctx context.Context, tx *sqlitex.Tx) (hosts []LiveHost, err error) {
	rows, err := tx.QueryContext(ctx, `SELECT h.id, h.name, coalesce(p.last_sample_ts, 0), h.paused_at IS NOT NULL,
			coalesce(p.first_seen_at, 0), coalesce(p.last_seen_at, 0), coalesce(p.reported_interval_seconds, s.agent_interval_seconds),
			coalesce((SELECT title FROM incidents WHERE host_id = h.id AND urgency = 'wake' AND status IN ('open', 'ack') ORDER BY opened_at DESC LIMIT 1), ''),
			coalesce((SELECT title FROM incidents WHERE host_id = h.id AND urgency = 'today' AND status IN ('open', 'ack') ORDER BY opened_at DESC LIMIT 1), '')
		FROM hosts h JOIN hub_settings s LEFT JOIN metrics.host_presence p ON p.host_id = h.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var h LiveHost
		if err := rows.Scan(&h.ID, &h.Name, &h.SampleTS, &h.State.Paused, &h.State.FirstSeenAt, &h.State.LastSeenAt,
			&h.State.IntervalSeconds, &h.State.Wake, &h.State.Today); err != nil {
			return nil, err
		}
		hosts = append(hosts, h)
	}
	return hosts, rows.Err()
}

func LatestJSON(ctx context.Context, tx *sqlitex.Tx, hostID string, sampleTS int64) (jsontext.Value, error) {
	var latest []byte
	err := tx.QueryRowContext(ctx, `SELECT json_object('sampled_at', strftime('%Y-%m-%dT%H:%M:%SZ', ts, 'unixepoch'),
			'cpu_pct', cpu_pct, 'mem_used_pct', mem_used_pct, 'mem_avail_pct', mem_avail_pct,
			'mem_total_bytes', mem_total_bytes, 'mem_available_bytes', mem_available_bytes,
			'swap_total_bytes', swap_total_bytes, 'swap_used_bytes', swap_used_bytes,
			'load1', load1, 'load5', load5, 'load15', load15, 'net_rx_bps', net_rx_bps, 'net_tx_bps', net_tx_bps,
			'disk_used_pct', disk_used_pct, 'disk_used_bytes', disk_used_bytes, 'disk_total_bytes', disk_total_bytes,
			'disk_worst_mount', disk_worst_mount, 'uptime_seconds', uptime_seconds,
			'disks', json((WITH RECURSIVE m(mount) AS (
					SELECT min(mount) FROM metrics.host_disks_1m WHERE host_id = ?1
					UNION ALL
					SELECT (SELECT min(mount) FROM metrics.host_disks_1m WHERE host_id = ?1 AND mount > m.mount) FROM m WHERE m.mount IS NOT NULL)
				SELECT json_group_array(json_object('mount', d.mount, 'total_bytes', d.total_bytes, 'used_bytes', d.used_bytes,
					'free_bytes', d.total_bytes - d.used_bytes, 'used_pct', d.used_pct))
				FROM m JOIN metrics.host_disks_1m d ON d.host_id = ?1 AND d.mount = m.mount AND d.ts = ?2 - ?2 % 60)))
		FROM metrics.host_samples WHERE host_id = ?1 AND ts = ?2`, hostID, sampleTS).Scan(&latest)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return latest, err
}
