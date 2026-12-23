package readmodel

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type Source struct {
	Name, table string
	pair        func(metric string) string
}

var (
	Samples = Source{"samples", "host_samples", func(metric string) string {
		if metric == "samples" {
			return "count(*), count(*)"
		}
		return "avg(" + metric + "), max(" + metric + ")"
	}}
	MinuteRollups = Source{"rollup_1m", "host_rollups_1m", rolled}
	HourRollups   = Source{"rollup_1h", "host_rollups_1h", rolled}
)

func rolled(metric string) string {
	column, most := metric, metric
	switch metric {
	case "samples":
		return "sum(n), sum(n)"
	case "mem_avail_pct":
		return "100 - " + mean("mem_used_avg") + ", NULL"
	case "disk_used_pct", "disk_used_bytes":
		column, most = metric+"_max", metric+"_max"
	default:
		base := strings.TrimSuffix(strings.TrimSuffix(metric, "_pct"), "_bps")
		column, most = base+"_avg", base+"_max"
	}
	return mean(column) + ", max(" + most + ")"
}

func mean(column string) string {
	return "sum(" + column + " * n) / sum(n) FILTER (WHERE " + column + " IS NOT NULL)"
}

func (s Source) query(metrics []string) string {
	columns := make([]string, len(metrics))
	for i, metric := range metrics {
		columns[i] = s.pair(metric)
	}
	return "SELECT (ts - ?2) / ?3, " + strings.Join(columns, ", ") + " FROM " + s.table + " WHERE host_id = ?1 AND ts >= ?2 AND ts < ?4 GROUP BY 1"
}

type Series struct {
	Avg, Max []*float64
}

func ReadSeries(ctx context.Context, tx *sqlitex.Tx, source Source, metrics []string, host string, from, step int64, points int) (map[string]Series, error) {
	out, columns := map[string]Series{}, make([]sql.Null[float64], 2*len(metrics))
	var bucket int
	into := []any{&bucket}
	for i := range columns {
		into = append(into, &columns[i])
	}
	for _, metric := range metrics {
		out[metric] = Series{make([]*float64, points), make([]*float64, points)}
	}
	rows, err := tx.QueryContext(ctx, source.query(metrics), host, from, step, from+step*int64(points))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		if err := rows.Scan(into...); err != nil {
			return nil, err
		}
		for i, metric := range metrics {
			out[metric].Avg[bucket], out[metric].Max[bucket] = finite(columns[2*i]), finite(columns[2*i+1])
		}
	}
	return out, rows.Err()
}

const hostSeen = `SELECT coalesce(p.first_seen_at, 0), coalesce(p.last_seen_at, 0), coalesce(p.reported_interval_seconds, s.agent_interval_seconds),
	h.paused_at IS NOT NULL FROM hosts h CROSS JOIN hub_settings s LEFT JOIN metrics.host_presence p ON p.host_id = h.id WHERE h.id = ?`

func ReadHost(ctx context.Context, tx *sqlitex.Tx, id string) (h HostState, found bool, err error) {
	err = tx.QueryRowContext(ctx, hostSeen, id).Scan(&h.FirstSeenAt, &h.LastSeenAt, &h.IntervalSeconds, &h.Paused)
	if errors.Is(err, sql.ErrNoRows) {
		return h, false, nil
	}
	return h, err == nil, err
}

const scoped = `SELECT id FROM hosts WHERE (?1 = '' OR group_id = ?1) AND (?2 = '[]' OR id IN (SELECT value FROM json_each(?2)))`

func ScopedHosts(ctx context.Context, tx *sqlitex.Tx, group string, only []string) (ids []string, err error) {
	rows, err := tx.QueryContext(ctx, scoped, group, list(only))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func list(values []string) string {
	if len(values) == 0 {
		return "[]"
	}
	encoded, _ := json.Marshal(values)
	return string(encoded)
}
