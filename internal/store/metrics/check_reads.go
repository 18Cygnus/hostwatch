package metrics

import (
	"context"
	"database/sql"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type Runs struct{ OK, Counted int }

func rolledBefore(ctx context.Context, tx *sqlitex.Tx, now int64) (int64, error) {
	mark, ok, err := watermark(ctx, tx, checkMark)
	if !ok {
		return 0, err
	}
	return min(mark+3600, now-now%3600), nil
}

const checkHours = `WITH h(ts, ok, fail, latency) AS (
	SELECT ts, ok_runs, fail_runs, latency_avg_ms FROM check_rollups_1h WHERE check_id = ?1 AND probe = 'hub' AND ts >= ?2 AND ts < ?3
	UNION ALL SELECT ts / 3600 * 3600, sum(ok AND NOT in_maintenance), sum(NOT ok AND NOT in_maintenance), avg(latency_ms)
	FROM check_results WHERE check_id = ?1 AND probe = 'hub' AND ts >= max(?2, ?3) AND ts <= ?4 AND trigger = 'scheduled' GROUP BY ts / 3600) `

func Uptime(ctx context.Context, tx *sqlitex.Tx, checkID string, now int64, since [3]int64) (out [3]Runs, err error) {
	rolled, err := rolledBefore(ctx, tx, now)
	if err != nil {
		return out, err
	}
	var ok, counted [3]sql.Null[int]
	err = tx.QueryRowContext(ctx, checkHours+`SELECT
			sum(ok) FILTER (WHERE ts >= ?5), sum(ok + fail) FILTER (WHERE ts >= ?5),
			sum(ok) FILTER (WHERE ts >= ?6), sum(ok + fail) FILTER (WHERE ts >= ?6),
			sum(ok), sum(ok + fail) FROM h`, checkID, since[2], rolled, now, since[0], since[1]).
		Scan(&ok[0], &counted[0], &ok[1], &counted[1], &ok[2], &counted[2])
	for i := range out {
		out[i] = Runs{ok[i].V, counted[i].V}
	}
	return out, err
}

type CheckHour struct {
	TS        int64
	OK, Fail  int
	LatencyMS *float64
}

func CheckHours(ctx context.Context, tx *sqlitex.Tx, checkID string, since, now int64) ([]CheckHour, error) {
	rolled, err := rolledBefore(ctx, tx, now)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, checkHours+"SELECT ts, ok, fail, latency FROM h", checkID, since, rolled, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CheckHour
	for rows.Next() {
		var h CheckHour
		if err := rows.Scan(&h.TS, &h.OK, &h.Fail, &h.LatencyMS); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func CheckLatencies(ctx context.Context, tx *sqlitex.Tx, checkID string, from, step int64, points int) (avg, most []*float64, err error) {
	avg, most = make([]*float64, points), make([]*float64, points)
	rows, err := tx.QueryContext(ctx, `SELECT (ts - ?2) / ?3, avg(latency_ms), max(latency_ms) FROM check_results
		WHERE check_id = ?1 AND probe = 'hub' AND ts >= ?2 AND ts < ?4 AND ok GROUP BY 1`, checkID, from, step, from+step*int64(points))
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var i int
		var a, m *float64
		if err := rows.Scan(&i, &a, &m); err != nil {
			return nil, nil, err
		}
		avg[i], most[i] = a, m
	}
	return avg, most, rows.Err()
}
