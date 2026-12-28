package metrics

import (
	"context"
	"math"

	"github.com/18cygnus/hostwatch/internal/proto"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func InsertSample(ctx context.Context, tx *sqlitex.Tx, hostID string, ts int64, s *proto.Sample) (bool, error) {
	var usedPct, mount, used, total any
	if d, pct := Fullest(s.Disks); d != nil {
		usedPct, mount, used, total = pct, d.Mount, d.UsedBytes, d.TotalBytes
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

func Free(d *proto.Disk) int64 {
	if d.FreeBytes != nil {
		return *d.FreeBytes
	}
	return d.TotalBytes - *d.UsedBytes
}

func UsedPct(d *proto.Disk) float64 {
	used, free := float64(*d.UsedBytes), float64(Free(d))
	if used+free <= 0 {
		return 0
	}
	return 100 * used / (used + free)
}

func Fullest(disks []proto.Disk) (worst *proto.Disk, usedPct float64) {
	for i := range disks {
		if !proto.FromFileManager(disks[i].Mount) && (worst == nil || UsedPct(&disks[i]) > UsedPct(worst)) {
			worst = &disks[i]
		}
	}
	if worst != nil {
		usedPct = UsedPct(worst)
	}
	return worst, usedPct
}

func rounded(v *float64) any {
	if v == nil {
		return nil
	}
	return int64(math.Round(*v))
}
