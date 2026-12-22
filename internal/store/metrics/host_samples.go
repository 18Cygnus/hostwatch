package metrics

import (
	"context"
	"math"

	"github.com/18cygnus/hostwatch/internal/proto"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func InsertSample(ctx context.Context, tx *sqlitex.Tx, hostID string, ts int64, s *proto.Sample) (bool, error) {
	var usedPct, mount, used, total any
	if d := fullest(s.Disks); d != nil {
		usedPct, mount, used, total = 100*ratio(d), d.Mount, d.UsedBytes, d.TotalBytes
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO host_samples (host_id, ts, agent_ts, cpu_pct, load1, load5, load15,
		mem_total_bytes, mem_available_bytes, swap_total_bytes, swap_used_bytes, net_rx_bps, net_tx_bps,
		disk_used_pct, disk_used_bytes, disk_total_bytes, disk_worst_mount, uptime_seconds)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		hostID, ts, s.TS.Unix(), s.CPUPct, s.Load1, s.Load5, s.Load15,
		s.MemTotalBytes, s.MemAvailableBytes, s.SwapTotalBytes, s.SwapUsedBytes, rounded(s.NetRxBps), rounded(s.NetTxBps),
		usedPct, used, total, mount, s.UptimeSeconds)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

func ratio(d *proto.Disk) float64 { return float64(*d.UsedBytes) / float64(d.TotalBytes) }

func fullest(disks []proto.Disk) (worst *proto.Disk) {
	for i := range disks {
		if worst == nil || ratio(&disks[i]) > ratio(worst) {
			worst = &disks[i]
		}
	}
	return worst
}

func rounded(v *float64) any {
	if v == nil {
		return nil
	}
	return int64(math.Round(*v))
}
