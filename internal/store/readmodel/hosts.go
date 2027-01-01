package readmodel

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"net/netip"
	"slices"
	"time"

	"github.com/18cygnus/hostwatch/internal/netguard"
	"github.com/18cygnus/hostwatch/internal/proto"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/version"
)

const (
	latestMaxAge   = 10 * time.Minute
	sampleMaxAhead = 600 * time.Second
)

type Group struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type Tag struct {
	ID    string  `json:"id"`
	Name  string  `json:"name"`
	Color *string `json:"color"`
}

type Disk struct {
	Mount       string  `json:"mount"`
	TotalBytes  int64   `json:"total_bytes"`
	UsedBytes   int64   `json:"used_bytes"`
	UsedPct     float64 `json:"used_pct"`
	FullIn      *int64  `json:"full_in_seconds"`
	FileManager bool    `json:"file_manager,omitzero"`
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

type Presence struct {
	State                   PresenceState `json:"state"`
	LastSeenAt              *time.Time    `json:"last_seen_at"`
	OfflineSince            *time.Time    `json:"offline_since"`
	ReportedIntervalSeconds *int64        `json:"reported_interval_seconds"`
	ClockSkewMS             *int64        `json:"clock_skew_ms"`
	ClockSkewed             bool          `json:"clock_skewed"`
}

type Host struct {
	ID                string     `json:"id"`
	Name              string     `json:"name"`
	Role              *string    `json:"role"`
	Provider          *string    `json:"provider"`
	Region            *string    `json:"region"`
	Group             Group      `json:"group"`
	Tags              []Tag      `json:"tags"`
	Address           *string    `json:"address"`
	OS                *string    `json:"os"`
	Arch              *string    `json:"arch"`
	Cores             *int64     `json:"cores"`
	RAMTotalBytes     *int64     `json:"ram_total_bytes"`
	DiskTotalBytes    *int64     `json:"disk_total_bytes"`
	AgentVersion      *string    `json:"agent_version"`
	AgentOutdated     bool       `json:"agent_outdated"`
	Notes             *string    `json:"notes"`
	Status            Status     `json:"status"`
	StatusReason      *string    `json:"status_reason"`
	Paused            bool       `json:"paused"`
	PausedAt          *time.Time `json:"paused_at"`
	Presence          Presence   `json:"presence"`
	Latest            *Latest    `json:"latest"`
	OpenIncidentCount int        `json:"open_incident_count"`
	AlertsOffMounts   []string   `json:"alerts_off_mounts,omitzero"`
	CreatedAt         time.Time  `json:"created_at"`
	TokenID           string     `json:"-"`
	FirstSeenAt       *time.Time `json:"-"`
	state             HostState
}

func UnixTime(seconds *int64) *time.Time {
	if seconds == nil || *seconds == 0 {
		return nil
	}
	t := time.Unix(*seconds, 0).UTC()
	return &t
}

func (h *Host) derive(now time.Time) {
	health := HealthAt(now, h.state)
	h.Status, h.Paused = health.Status, h.state.Paused
	if health.Reason != "" {
		h.StatusReason = &health.Reason
	}
	h.FirstSeenAt = UnixTime(&h.state.FirstSeenAt)
	h.Presence.State, h.Presence.OfflineSince = health.Presence, UnixTime(&health.OfflineSince)
	if health.Presence != NeverSeen {
		h.Presence.LastSeenAt = UnixTime(&h.state.LastSeenAt)
	}
	if health.Presence != Online || h.Latest != nil && now.Sub(h.Latest.SampledAt) > latestMaxAge {
		h.Latest = nil
	}
	skew := h.Presence.ClockSkewMS
	h.Presence.ClockSkewed = skew != nil && max(*skew, -*skew) > proto.SkewLimitMS
	h.AgentOutdated = h.AgentVersion != nil && version.Older(*h.AgentVersion, version.MinAgent)
}

func Hosts(ctx context.Context, tx *sqlitex.Tx, id string, now time.Time) ([]*Host, error) {
	var zone string
	var interval int
	var cut int64
	if err := tx.QueryRowContext(ctx, `SELECT timezone, agent_interval_seconds,
		coalesce((SELECT value ->> 'cut' FROM metrics.metrics_meta WHERE key = 'hub.outage'), 0) FROM hub_settings`).Scan(&zone, &interval, &cut); err != nil {
		return nil, err
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		loc = time.UTC
	}
	var out []*Host
	byID := map[string]*Host{}
	err = each(ctx, tx, func(rows *sql.Rows) error {
		h, latest := &Host{}, &Latest{}
		var paused, sampled *int64
		var created int64
		var from string
		if err := rows.Scan(&h.ID, &h.Name, &h.Group.ID, &h.Group.Name, &h.TokenID, &h.Role, &h.Provider, &h.Region, &h.Address,
			&h.OS, &h.Arch, &h.AgentVersion, &h.Notes, &h.Cores, &h.RAMTotalBytes, &h.DiskTotalBytes, &paused, &created,
			&h.state.FirstSeenAt, &h.state.LastSeenAt, &h.Presence.ReportedIntervalSeconds, &h.Presence.ClockSkewMS, &h.state.IntervalSeconds,
			&sampled, &latest.CPUPct, &latest.MemUsedPct, &latest.MemAvailPct, &latest.MemTotalBytes, &latest.MemAvailableBytes,
			&latest.SwapTotalBytes, &latest.SwapUsedBytes, &latest.Load1, &latest.Load5, &latest.Load15, &latest.NetRxBps,
			&latest.NetTxBps, &latest.DiskUsedPct, &latest.DiskUsedBytes, &latest.DiskTotalBytes, &latest.DiskWorstMount,
			&latest.UptimeSeconds, &from); err != nil {
			return err
		}
		if address, err := netip.ParseAddr(from); err == nil && netguard.Beyond(address) {
			h.state.UnjudgedSince = cut
		}
		h.CreatedAt, h.PausedAt, h.state.Paused = time.Unix(created, 0).UTC(), UnixTime(paused), paused != nil
		if sampled != nil {
			latest.SampledAt = time.Unix(*sampled, 0).UTC()
			h.Latest = latest
		}
		out, byID[h.ID] = append(out, h), h
		return nil
	}, `SELECT h.id, h.name, g.id, g.name, coalesce(h.created_via_token_id, ''), h.role, h.provider, h.region, h.address,
			h.os, h.arch, h.agent_version, h.notes, h.cores, h.ram_total_bytes, h.disk_total_bytes, h.paused_at, h.created_at,
			coalesce(p.first_seen_at, 0), coalesce(p.last_seen_at, 0), p.reported_interval_seconds, p.clock_skew_ms,
			coalesce(p.reported_interval_seconds, ?2),
			s.ts, s.cpu_pct, s.mem_used_pct, s.mem_avail_pct, s.mem_total_bytes, s.mem_available_bytes,
			s.swap_total_bytes, s.swap_used_bytes, s.load1, s.load5, s.load15, s.net_rx_bps,
			s.net_tx_bps, s.disk_used_pct, s.disk_used_bytes, s.disk_total_bytes, s.disk_worst_mount, s.uptime_seconds,
			coalesce(p.last_remote_ip, '')
		FROM hosts h
		JOIN groups g ON g.id = h.group_id
		LEFT JOIN metrics.host_presence p ON p.host_id = h.id
		LEFT JOIN metrics.host_samples s ON s.host_id = h.id
			AND s.ts = (SELECT ts FROM metrics.host_samples WHERE host_id = h.id AND ts <= ?3 ORDER BY ts DESC LIMIT 1)
		WHERE ?1 = '' OR h.id = ?1`, id, interval, now.Add(sampleMaxAhead).Unix())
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
	}, "SELECT ht.host_id, t.id, t.name, t.color FROM host_tags ht JOIN tags t ON t.id = ht.tag_id WHERE ?1 = '' OR ht.host_id = ?1 ORDER BY t.name", id)
	if err != nil {
		return nil, err
	}
	err = each(ctx, tx, func(rows *sql.Rows) error {
		var hostID, urgency, title string
		if err := rows.Scan(&hostID, &urgency, &title); err != nil {
			return err
		}
		h := byID[hostID]
		if h == nil {
			return nil
		}
		h.OpenIncidentCount++
		if urgency == "wake" {
			h.state.Wake = title
		} else {
			h.state.Today = title
		}
		return nil
	}, `SELECT host_id, urgency, title FROM incidents
		WHERE status IN ('open', 'ack') AND urgency IN ('wake', 'today') AND host_id IS NOT NULL AND (?1 = '' OR host_id = ?1)
		ORDER BY opened_at, id`, id)
	if err != nil {
		return nil, err
	}
	err = each(ctx, tx, func(rows *sql.Rows) error {
		var hostID, mount string
		if err := rows.Scan(&hostID, &mount); err != nil {
			return err
		}
		if h := byID[hostID]; h != nil {
			h.AlertsOffMounts = append(h.AlertsOffMounts, mount)
		}
		return nil
	}, "SELECT host_id, mount FROM disk_alerts_off WHERE ?1 = '' OR host_id = ?1 ORDER BY host_id, mount", id)
	at := now.In(loc)
	for _, h := range out {
		h.derive(at)
		if err == nil {
			err = h.fullestWatched(ctx, tx)
		}
	}
	return out, err
}

func (h *Host) fullestWatched(ctx context.Context, tx *sqlitex.Tx) error {
	l := h.Latest
	if l == nil || l.DiskWorstMount == nil || !slices.Contains(h.AlertsOffMounts, *l.DiskWorstMount) {
		return nil
	}
	l.DiskUsedPct, l.DiskUsedBytes, l.DiskTotalBytes, l.DiskWorstMount = nil, nil, nil, nil
	sampled := l.SampledAt.Unix()
	return each(ctx, tx, func(rows *sql.Rows) error {
		var d Disk
		if err := rows.Scan(&d.Mount, &d.UsedBytes, &d.TotalBytes, &d.UsedPct); err != nil {
			return err
		}
		if l.DiskWorstMount == nil && !proto.FromFileManager(d.Mount) && !slices.Contains(h.AlertsOffMounts, d.Mount) {
			l.DiskUsedPct, l.DiskUsedBytes, l.DiskTotalBytes, l.DiskWorstMount = &d.UsedPct, &d.UsedBytes, &d.TotalBytes, &d.Mount
		}
		return nil
	}, "SELECT mount, used_bytes, total_bytes, used_pct FROM metrics.host_disks_1m WHERE host_id = ? AND ts = ? ORDER BY used_pct DESC, mount",
		h.ID, sampled-sampled%60)
}

func KnowsDisk(ctx context.Context, tx *sqlitex.Tx, hostID, mount string) (known bool, err error) {
	err = tx.QueryRowContext(ctx, `SELECT TRUE FROM metrics.host_disks_1m WHERE host_id = ?1 AND mount = ?2
		UNION ALL SELECT TRUE FROM disk_alerts_off WHERE host_id = ?1 AND mount = ?2 LIMIT 1`, hostID, mount).Scan(&known)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return known, err
}

func Disks(ctx context.Context, tx *sqlitex.Tx, hosts []*Host, fullIn func(hostID, mount string) *int64) error {
	latest, minutes := map[string]*Latest{}, map[string]int64{}
	for _, h := range hosts {
		if h.Latest != nil {
			sampled := h.Latest.SampledAt.Unix()
			latest[h.ID], minutes[h.ID] = h.Latest, sampled-sampled%60
		}
	}
	page, err := json.Marshal(minutes)
	if err != nil {
		return err
	}
	return each(ctx, tx, func(rows *sql.Rows) error {
		var hostID string
		var d Disk
		if err := rows.Scan(&hostID, &d.Mount, &d.UsedBytes, &d.TotalBytes, &d.UsedPct); err != nil {
			return err
		}
		d.FullIn, d.FileManager = fullIn(hostID, d.Mount), proto.FromFileManager(d.Mount)
		latest[hostID].Disks = append(latest[hostID].Disks, d)
		return nil
	}, `WITH RECURSIVE m(host, minute, mount) AS (
			SELECT key, value, (SELECT min(mount) FROM metrics.host_disks_1m WHERE host_id = key) FROM json_each(?1)
			UNION ALL
			SELECT host, minute, (SELECT min(mount) FROM metrics.host_disks_1m WHERE host_id = m.host AND mount > m.mount)
			FROM m WHERE mount IS NOT NULL)
		SELECT d.host_id, d.mount, d.used_bytes, d.total_bytes, d.used_pct FROM m
		CROSS JOIN metrics.host_disks_1m d ON d.host_id = m.host AND d.mount = m.mount AND d.ts = m.minute
		ORDER BY d.host_id, d.mount`, string(page))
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
