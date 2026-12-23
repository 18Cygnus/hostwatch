package readmodel

import (
	"context"
	"database/sql"
	"time"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type Tag struct {
	ID    string  `json:"id"`
	Name  string  `json:"name"`
	Color *string `json:"color"`
}

type Disk struct {
	Mount      string  `json:"mount"`
	TotalBytes int64   `json:"total_bytes"`
	UsedBytes  int64   `json:"used_bytes"`
	FreeBytes  int64   `json:"free_bytes"`
	UsedPct    float64 `json:"used_pct"`
}

type Latest struct {
	SampledAt         time.Time `json:"sampled_at"`
	CPUPct            *float64  `json:"cpu_pct"`
	MemUsedPct        *float64  `json:"mem_used_pct"`
	MemAvailPct       *float64  `json:"mem_avail_pct"`
	MemTotalBytes     *int64    `json:"mem_total_bytes"`
	MemAvailableBytes *int64    `json:"mem_available_bytes"`
	SwapTotalBytes    *int64    `json:"swap_total_bytes"`
	SwapUsedBytes     *int64    `json:"swap_used_bytes"`
	Load1             *float64  `json:"load1"`
	Load5             *float64  `json:"load5"`
	Load15            *float64  `json:"load15"`
	NetRxBps          *int64    `json:"net_rx_bps"`
	NetTxBps          *int64    `json:"net_tx_bps"`
	DiskUsedPct       *float64  `json:"disk_used_pct"`
	DiskUsedBytes     *int64    `json:"disk_used_bytes"`
	DiskTotalBytes    *int64    `json:"disk_total_bytes"`
	DiskWorstMount    *string   `json:"disk_worst_mount"`
	Disks             []Disk    `json:"disks"`
	UptimeSeconds     *int64    `json:"uptime_seconds"`
}

type Host struct {
	ID, Name, GroupID, GroupName, TokenID                          string
	Role, Provider, Region, Address, OS, Arch, AgentVersion, Notes *string
	Cores, RAMTotalBytes, DiskTotalBytes                           *int64
	PausedAt, ReportedInterval, ClockSkewMS                        *int64
	CreatedAt                                                      int64
	State                                                          HostState
	OpenIncidents                                                  int
	Tags                                                           []Tag
	Latest                                                         *Latest
}

func Location(ctx context.Context, tx *sqlitex.Tx) (*time.Location, error) {
	var name string
	if err := tx.QueryRowContext(ctx, "SELECT timezone FROM hub_settings").Scan(&name); err != nil {
		return nil, err
	}
	if loc, err := time.LoadLocation(name); err == nil {
		return loc, nil
	}
	return time.UTC, nil
}

func Hosts(ctx context.Context, tx *sqlitex.Tx, id string) ([]*Host, error) {
	var out []*Host
	byID := map[string]*Host{}
	err := each(ctx, tx, func(rows *sql.Rows) error {
		h, latest, sampled := &Host{}, &Latest{}, (*int64)(nil)
		if err := rows.Scan(&h.ID, &h.Name, &h.GroupID, &h.GroupName, &h.TokenID, &h.Role, &h.Provider, &h.Region, &h.Address,
			&h.OS, &h.Arch, &h.AgentVersion, &h.Notes, &h.Cores, &h.RAMTotalBytes, &h.DiskTotalBytes, &h.PausedAt, &h.CreatedAt,
			&h.State.FirstSeenAt, &h.State.LastSeenAt, &h.ReportedInterval, &h.ClockSkewMS, &h.State.IntervalSeconds,
			&sampled, &latest.CPUPct, &latest.MemUsedPct, &latest.MemAvailPct, &latest.MemTotalBytes, &latest.MemAvailableBytes,
			&latest.SwapTotalBytes, &latest.SwapUsedBytes, &latest.Load1, &latest.Load5, &latest.Load15, &latest.NetRxBps,
			&latest.NetTxBps, &latest.DiskUsedPct, &latest.DiskUsedBytes, &latest.DiskTotalBytes, &latest.DiskWorstMount,
			&latest.UptimeSeconds); err != nil {
			return err
		}
		h.State.Paused = h.PausedAt != nil
		if sampled != nil {
			latest.SampledAt = time.Unix(*sampled, 0).UTC()
			h.Latest = latest
		}
		out, byID[h.ID] = append(out, h), h
		return nil
	}, `SELECT h.id, h.name, g.id, g.name, coalesce(h.created_via_token_id, ''), h.role, h.provider, h.region, h.address,
			h.os, h.arch, h.agent_version, h.notes, h.cores, h.ram_total_bytes, h.disk_total_bytes, h.paused_at, h.created_at,
			coalesce(p.first_seen_at, 0), coalesce(p.last_seen_at, 0), p.reported_interval_seconds, p.clock_skew_ms,
			coalesce(p.reported_interval_seconds, (SELECT agent_interval_seconds FROM hub_settings)),
			s.ts, s.cpu_pct, s.mem_used_pct, s.mem_avail_pct, s.mem_total_bytes, s.mem_available_bytes,
			s.swap_total_bytes, s.swap_used_bytes, s.load1, s.load5, s.load15, s.net_rx_bps,
			s.net_tx_bps, s.disk_used_pct, s.disk_used_bytes, s.disk_total_bytes, s.disk_worst_mount, s.uptime_seconds
		FROM hosts h
		JOIN groups g ON g.id = h.group_id
		LEFT JOIN metrics.host_presence p ON p.host_id = h.id
		LEFT JOIN metrics.host_samples s ON s.host_id = h.id
			AND s.ts = (SELECT ts FROM metrics.host_samples WHERE host_id = h.id ORDER BY ts DESC LIMIT 1)
		WHERE ?1 = '' OR h.id = ?1`, id)
	if err != nil {
		return nil, err
	}
	err = each(ctx, tx, func(rows *sql.Rows) error {
		var hostID string
		var tag Tag
		if err := rows.Scan(&hostID, &tag.ID, &tag.Name, &tag.Color); err != nil {
			return err
		}
		if h := byID[hostID]; h != nil {
			h.Tags = append(h.Tags, tag)
		}
		return nil
	}, "SELECT ht.host_id, t.id, t.name, t.color FROM host_tags ht JOIN tags t ON t.id = ht.tag_id ORDER BY t.name")
	if err != nil {
		return nil, err
	}
	return out, each(ctx, tx, func(rows *sql.Rows) error {
		var hostID, urgency, title string
		if err := rows.Scan(&hostID, &urgency, &title); err != nil {
			return err
		}
		h := byID[hostID]
		if h == nil {
			return nil
		}
		h.OpenIncidents++
		if urgency == "wake" {
			h.State.Wake = title
		} else {
			h.State.Today = title
		}
		return nil
	}, `SELECT host_id, urgency, title FROM incidents
		WHERE status IN ('open', 'ack') AND urgency IN ('wake', 'today') AND host_id IS NOT NULL ORDER BY opened_at, id`)
}

func Disks(ctx context.Context, tx *sqlitex.Tx, hostID string, sampledAt time.Time) (out []Disk, err error) {
	return out, each(ctx, tx, func(rows *sql.Rows) error {
		var d Disk
		if err := rows.Scan(&d.Mount, &d.UsedBytes, &d.TotalBytes, &d.UsedPct); err != nil {
			return err
		}
		d.FreeBytes = d.TotalBytes - d.UsedBytes
		out = append(out, d)
		return nil
	}, `WITH RECURSIVE m(mount) AS (
			SELECT min(mount) FROM metrics.host_disks_1m WHERE host_id = ?1
			UNION ALL
			SELECT (SELECT min(mount) FROM metrics.host_disks_1m WHERE host_id = ?1 AND mount > m.mount) FROM m WHERE m.mount IS NOT NULL)
		SELECT d.mount, d.used_bytes, d.total_bytes, d.used_pct FROM m
		JOIN metrics.host_disks_1m d ON d.host_id = ?1 AND d.mount = m.mount AND d.ts = ?2 - ?2 % 60`, hostID, sampledAt.Unix())
}

func each(ctx context.Context, tx *sqlitex.Tx, scan func(*sql.Rows) error, query string, args ...any) error {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}
