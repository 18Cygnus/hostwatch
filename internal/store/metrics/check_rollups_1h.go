package metrics

import (
	"context"
	"database/sql"
	"slices"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type checkHour struct {
	check, probe                      string
	ts                                int64
	runs, ok, fail, slow, maintenance int
	latencies                         []int64
	tlsDaysLeft                       sql.Null[int64]
}

func rollChecks(ctx context.Context, tx *sqlitex.Tx, from, to int64, _ string) error {
	rows, err := tx.QueryContext(ctx, `SELECT r.check_id, r.probe, r.ts / 3600 * 3600, r.ok, r.slow, r.in_maintenance, r.latency_ms, r.tls_days_left
		FROM check_state c CROSS JOIN check_results r ON r.check_id = c.check_id AND r.probe = 'hub' AND r.ts >= ?1 AND r.ts < ?2
			AND r.trigger = 'scheduled'
		ORDER BY r.check_id, r.ts`, from, to)
	if err != nil {
		return err
	}
	defer rows.Close()
	var hours []checkHour
	for rows.Next() {
		var h checkHour
		var ok, slow, maintenance int
		var latency, tls sql.Null[int64]
		if err := rows.Scan(&h.check, &h.probe, &h.ts, &ok, &slow, &maintenance, &latency, &tls); err != nil {
			return err
		}
		if n := len(hours); n == 0 || hours[n-1].check != h.check || hours[n-1].ts != h.ts {
			hours = append(hours, h)
		}
		last := &hours[len(hours)-1]
		last.runs, last.slow, last.maintenance = last.runs+1, last.slow+slow, last.maintenance+maintenance
		if maintenance == 0 {
			last.ok, last.fail = last.ok+ok, last.fail+1-ok
		}
		if latency.Valid {
			last.latencies = append(last.latencies, latency.V)
		}
		if tls.Valid && (!last.tlsDaysLeft.Valid || tls.V < last.tlsDaysLeft.V) {
			last.tlsDaysLeft = tls
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, h := range hours {
		if err := h.upsert(ctx, tx); err != nil {
			return err
		}
	}
	return nil
}

func (h checkHour) upsert(ctx context.Context, tx *sqlitex.Tx) error {
	var avg, least, most, p95 any
	if n := len(h.latencies); n > 0 {
		slices.Sort(h.latencies)
		sum := int64(0)
		for _, v := range h.latencies {
			sum += v
		}
		avg, least, most, p95 = float64(sum)/float64(n), h.latencies[0], h.latencies[n-1], h.latencies[(n*95+99)/100-1]
	}
	_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO check_rollups_1h (check_id, probe, ts, runs, ok_runs, fail_runs, slow_runs,
		maint_runs, latency_avg_ms, latency_min_ms, latency_max_ms, latency_p95_ms, tls_days_left_min)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		h.check, h.probe, h.ts, h.runs, h.ok, h.fail, h.slow, h.maintenance, avg, least, most, p95, h.tlsDaysLeft)
	return err
}
