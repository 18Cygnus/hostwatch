package testkit

import (
	"context"
	"fmt"
	"time"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type Spans struct{ Samples, Disks, Minutes, Hours time.Duration }

var FullRetention = Spans{48 * time.Hour, 72 * time.Hour, 14 * 24 * time.Hour, 90 * 24 * time.Hour}

func HostID(n int) string { return fmt.Sprintf("hst_%026d", n) }

const series = "WITH RECURSIVE at(ts) AS (SELECT ?2 UNION ALL SELECT ts + ?3 FROM at WHERE ts + ?3 < ?4) "

const rollupValues = ` (host_id, ts, n, cpu_n, mem_n, load1_n, net_rx_n, net_tx_n, cpu_avg, cpu_max, mem_used_avg, mem_used_max, mem_avail_pct_min, load1_avg, load1_max,
	net_rx_avg, net_rx_max, net_tx_avg, net_tx_max, disk_used_pct_max, disk_used_bytes_max, disk_total_bytes_max, uptime_min_seconds)
	SELECT ?1, ts, 4, 4, 4, 4, 4, 4, abs(random() % 1000) / 10.0, 99, 40, 60, 40, 1, 2, abs(random() % 1000000), 1000000, abs(random() % 1000000), 1000000, 50, 500, 1000, ts FROM at`

var fills = []struct {
	step  int64
	span  func(Spans) time.Duration
	query string
}{
	{15, func(s Spans) time.Duration { return s.Samples }, `INSERT INTO host_samples (host_id, ts, agent_ts, cpu_pct, load1, load5, load15,
		mem_total_bytes, mem_available_bytes, swap_total_bytes, swap_used_bytes, net_rx_bps, net_tx_bps, disk_used_pct, disk_used_bytes,
		disk_total_bytes, disk_worst_mount, uptime_seconds) SELECT ?1, ts, ts, abs(random() % 1000) / 10.0, 1, 1, 1, 8000000000,
		abs(random() % 8000000000), 0, 0, abs(random() % 1000000), abs(random() % 1000000), 50, 500, 1000, '/', ts FROM at`},
	{60, func(s Spans) time.Duration { return s.Disks }, `INSERT INTO host_disks_1m (host_id, mount, ts, used_bytes, total_bytes)
		SELECT ?1, m, ts, 500, 1000 FROM at, (SELECT '/' AS m UNION ALL SELECT '/data')`},
	{60, func(s Spans) time.Duration { return s.Minutes }, "INSERT INTO host_rollups_1m" + rollupValues},
	{3600, func(s Spans) time.Duration { return s.Hours }, "INSERT INTO host_rollups_1h" + rollupValues},
}

func Fill(ctx context.Context, db *sqlitex.DB, now time.Time, hosts int, spans Spans) error {
	end := now.Unix() / 60 * 60
	for n := range hosts {
		id := HostID(n)
		if err := db.Hostwatch.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
			_, err := tx.Exec("INSERT INTO hosts (id, name, agent_secret_hash) VALUES (?, ?, ?)", id, fmt.Sprintf("host-%d", n), fmt.Sprintf("%064d", n))
			return err
		}); err != nil {
			return err
		}
		if err := db.Metrics.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
			for _, f := range fills {
				to := end / f.step * f.step
				if _, err := tx.Exec(series+f.query, id, (end-int64(f.span(spans)/time.Second))/f.step*f.step, f.step, to); err != nil {
					return err
				}
			}
			_, err := tx.Exec("INSERT INTO host_presence (host_id, first_seen_at, last_seen_at, reported_interval_seconds) VALUES (?, ?, ?, 15)", id, end, now.Unix())
			return err
		}); err != nil {
			return err
		}
	}
	return db.Metrics.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		_, err := tx.Exec("INSERT INTO metrics_meta (key, value) VALUES ('rollup_1m.watermark', ?), ('rollup_1h.watermark', ?)",
			end-60, end/3600*3600-3600)
		return err
	})
}
