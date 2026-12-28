package readmodel

import (
	"context"
	"database/sql"
	"math"
	"strings"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type Source struct {
	Name, table string
	pair        func(metric string) string
	mount       []any
}

var (
	Samples = Source{Name: "samples", table: "host_samples", pair: func(metric string) string {
		if metric == "samples" {
			return "count(*), count(*)"
		}
		return "avg(" + metric + "), max(" + metric + ")"
	}}
	MinuteRollups = Source{Name: "rollup_1m", table: "host_rollups_1m", pair: rolled}
	HourRollups   = Source{Name: "rollup_1h", table: "host_rollups_1h", pair: rolled}
)

func OneDisk(mount string) Source {
	return Source{table: "host_disks_1m", mount: []any{mount}, pair: func(metric string) string {
		column := strings.TrimPrefix(metric, "disk_")
		return "avg(" + column + "), max(" + column + ")"
	}}
}

func rolled(metric string) string {
	switch metric {
	case "samples":
		return "sum(n), sum(n)"
	case "mem_avail_pct":
		return "100 - sum(mem_used_avg * mem_n) / sum(mem_n), NULL"
	case "disk_used_pct", "disk_used_bytes":
		column := metric + "_max"
		return "sum(1.0 * " + column + " * n) / sum(n) FILTER (WHERE " + column + " IS NOT NULL), max(" + column + ")"
	}
	base := strings.TrimSuffix(strings.TrimSuffix(metric, "_pct"), "_bps")
	count := strings.TrimSuffix(base, "_used") + "_n"
	return "sum(" + base + "_avg * " + count + ") / sum(" + count + "), max(" + base + "_max)"
}

func (s Source) query(metrics []string) string {
	columns := make([]string, len(metrics))
	for i, metric := range metrics {
		columns[i] = s.pair(metric)
	}
	where := " WHERE host_id = ?1 AND ts >= ?2 AND ts < ?4"
	if s.mount != nil {
		where += " AND mount = ?5"
	}
	return "SELECT (ts - ?2) / ?3, " + strings.Join(columns, ", ") + " FROM " + s.table + where + " GROUP BY 1"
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
	rows, err := tx.QueryContext(ctx, source.query(metrics), append([]any{host, from, step, from + step*int64(points)}, source.mount...)...)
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

func finite(v sql.Null[float64]) *float64 {
	if !v.Valid || math.IsInf(v.V, 0) || math.IsNaN(v.V) {
		return nil
	}
	return &v.V
}

func (h *Host) Interval() int64 { return int64(h.state.IntervalSeconds) }
