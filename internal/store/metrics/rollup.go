package metrics

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const (
	minuteMark = "rollup_1m.watermark"
	hourMark   = "rollup_1h.watermark"
	checkMark  = "check_rollup_1h.watermark"

	chunkRows = 2000
)

const rollupColumns = `(host_id, ts, n, cpu_n, mem_n, load1_n, net_rx_n, net_tx_n, cpu_avg, cpu_max, mem_used_avg, mem_used_max, mem_avail_pct_min,
	load1_avg, load1_max, net_rx_avg, net_rx_max, net_tx_avg, net_tx_max, disk_used_pct_max,
	disk_used_bytes_max, disk_total_bytes_max, uptime_min_seconds) `

const rollupConflict = ` ON CONFLICT (host_id, ts) DO UPDATE SET
	n = excluded.n, cpu_n = excluded.cpu_n, mem_n = excluded.mem_n, load1_n = excluded.load1_n, net_rx_n = excluded.net_rx_n,
	net_tx_n = excluded.net_tx_n, cpu_avg = excluded.cpu_avg, cpu_max = excluded.cpu_max, mem_used_avg = excluded.mem_used_avg,
	mem_used_max = excluded.mem_used_max, mem_avail_pct_min = excluded.mem_avail_pct_min, load1_avg = excluded.load1_avg,
	load1_max = excluded.load1_max, net_rx_avg = excluded.net_rx_avg, net_rx_max = excluded.net_rx_max,
	net_tx_avg = excluded.net_tx_avg, net_tx_max = excluded.net_tx_max, disk_used_pct_max = excluded.disk_used_pct_max,
	disk_used_bytes_max = excluded.disk_used_bytes_max, disk_total_bytes_max = excluded.disk_total_bytes_max,
	uptime_min_seconds = excluded.uptime_min_seconds WHERE excluded.n > n`

type tier struct {
	mark, source string
	size, width  int64
	roll         func(ctx context.Context, tx *sqlitex.Tx, from, to int64, host string) error
}

var minuteTier = tier{minuteMark, "host_samples", 60, 5, statement("INSERT INTO host_rollups_1m " + rollupColumns + `
	SELECT s.host_id, s.ts / 60 * 60, count(*), count(cpu_pct), count(mem_used_pct), count(load1), count(net_rx_bps), count(net_tx_bps),
		avg(cpu_pct), max(cpu_pct), avg(mem_used_pct), max(mem_used_pct), min(mem_avail_pct),
		avg(load1), max(load1), avg(net_rx_bps), max(net_rx_bps), avg(net_tx_bps), max(net_tx_bps), max(disk_used_pct),
		max(disk_used_bytes), max(disk_total_bytes), min(uptime_seconds)
	FROM host_presence p CROSS JOIN host_samples s ON s.host_id = p.host_id AND s.ts >= ?1 AND s.ts < ?2
	WHERE ?3 IN ('', p.host_id) GROUP BY s.host_id, s.ts / 60` + rollupConflict)}

var hourTier = tier{hourMark, "host_rollups_1m", 3600, 1, statement("INSERT INTO host_rollups_1h " + rollupColumns + `
	SELECT s.host_id, s.ts / 3600 * 3600, sum(n), sum(cpu_n), sum(mem_n), sum(load1_n), sum(net_rx_n), sum(net_tx_n),
		sum(cpu_avg * cpu_n) / sum(cpu_n), max(cpu_max),
		sum(mem_used_avg * mem_n) / sum(mem_n), max(mem_used_max), min(mem_avail_pct_min),
		sum(load1_avg * load1_n) / sum(load1_n), max(load1_max),
		sum(net_rx_avg * net_rx_n) / sum(net_rx_n), max(net_rx_max),
		sum(net_tx_avg * net_tx_n) / sum(net_tx_n), max(net_tx_max),
		max(disk_used_pct_max), max(disk_used_bytes_max), max(disk_total_bytes_max), min(uptime_min_seconds)
	FROM host_presence p CROSS JOIN host_rollups_1m s ON s.host_id = p.host_id AND s.ts >= ?1 AND s.ts < ?2
	WHERE ?3 IN ('', p.host_id) GROUP BY s.host_id, s.ts / 3600` + rollupConflict)}

var checkTier = tier{checkMark, "check_results", 3600, 1, rollChecks}

func statement(query string) func(context.Context, *sqlitex.Tx, int64, int64, string) error {
	return func(ctx context.Context, tx *sqlitex.Tx, from, to int64, host string) error {
		_, err := tx.ExecContext(ctx, query, from, to, host)
		return err
	}
}

func RollupMinutes(ctx context.Context, w *sqlitex.Writer, now, floor int64) error {
	return catchUp(ctx, w, minuteTier, now, floor, func(*sqlitex.Tx) (int64, error) { return now - 60, nil })
}

func RollupHours(ctx context.Context, w *sqlitex.Writer, now, floor int64) error {
	return catchUp(ctx, w, hourTier, now, floor, func(tx *sqlitex.Tx) (int64, error) {
		minute, ok, err := watermark(ctx, tx, minuteMark)
		if !ok {
			return 0, err
		}
		return minute + 60, nil
	})
}

func RollupChecks(ctx context.Context, w *sqlitex.Writer, now, floor int64) error {
	return catchUp(ctx, w, checkTier, now, floor, func(*sqlitex.Tx) (int64, error) { return now - 60, nil })
}

func catchUp(ctx context.Context, w *sqlitex.Writer, t tier, now, floor int64, closed func(*sqlitex.Tx) (int64, error)) error {
	return repeat(ctx, w, func(tx *sqlitex.Tx) (bool, error) {
		from, ok, err := watermark(ctx, tx, t.mark)
		if err != nil {
			return false, err
		}
		if !ok {
			from = roundUp(floor, t.size)
		}
		limit, err := closed(tx)
		if err != nil {
			return false, err
		}
		limit -= limit % t.size
		if !ok {
			empty := false
			if err := tx.QueryRowContext(ctx, "SELECT NOT EXISTS (SELECT 1 FROM "+t.source+")").Scan(&empty); err != nil {
				return false, err
			}
			if empty {
				from = limit
			}
		}
		if limit == 0 {
			return true, nil
		}
		from = min(from, limit-t.size)
		to := min(from+(t.width+1)*t.size, limit)
		if from >= to {
			return true, nil
		}
		if err := t.roll(ctx, tx, from, to, ""); err != nil {
			return false, err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO metrics_meta (key, value, updated_at) VALUES (?, ?, ?)
			ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, t.mark, to-t.size, now)
		return to == limit, err
	})
}

func repeat(ctx context.Context, w *sqlitex.Writer, chunk func(*sqlitex.Tx) (done bool, err error)) error {
	for done := false; !done; {
		if err := w.Do(ctx, func(tx *sqlitex.Tx) (err error) {
			done, err = chunk(tx)
			return err
		}); err != nil {
			return err
		}
	}
	return nil
}

func watermark(ctx context.Context, tx *sqlitex.Tx, key string) (bucket int64, ok bool, err error) {
	err = tx.QueryRowContext(ctx, "SELECT CAST(value AS INTEGER) FROM metrics_meta WHERE key = ?", key).Scan(&bucket)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return bucket, err == nil, err
}

func roundUp(ts, size int64) int64 { return (ts + size - 1) / size * size }

func RollLate(ctx context.Context, tx *sqlitex.Tx, host string, samples []int64, minuteFloor, hourFloor int64) error {
	for i, t := range []tier{minuteTier, hourTier} {
		floor := []int64{minuteFloor, hourFloor}[i]
		mark, _, err := watermark(ctx, tx, t.mark)
		if err != nil {
			return err
		}
		var rolled []int64
		for _, ts := range samples {
			if bucket := ts - ts%t.size; bucket <= mark && bucket >= floor {
				rolled = append(rolled, bucket)
			}
		}
		slices.Sort(rolled)
		for _, bucket := range slices.Compact(rolled) {
			if err := t.roll(ctx, tx, bucket, bucket+t.size, host); err != nil {
				return err
			}
		}
	}
	return nil
}
