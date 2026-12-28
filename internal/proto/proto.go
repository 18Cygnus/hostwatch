package proto

import (
	"strings"
	"time"
)

const SkewLimitMS = 300_000

type HostInfo struct {
	Hostname       string    `json:"hostname"`
	OSName         *string   `json:"os_name,omitzero"`
	Arch           string    `json:"arch,omitzero"`
	Cores          int       `json:"cores"`
	RAMTotalBytes  *int64    `json:"ram_total_bytes"`
	DiskTotalBytes *int64    `json:"disk_total_bytes,omitzero"`
	BootTime       time.Time `json:"boot_time,omitzero"`
	Addresses      []string  `json:"addresses,omitzero"`
}

type Disk struct {
	Mount      string `json:"mount"`
	TotalBytes int64  `json:"total_bytes"`
	UsedBytes  *int64 `json:"used_bytes"`
	FreeBytes  *int64 `json:"free_bytes,omitzero"`
}

type Sample struct {
	TS                time.Time `json:"ts"`
	IntervalSeconds   *int      `json:"interval_seconds,omitzero"`
	CPUPct            *float64  `json:"cpu_pct,omitzero"`
	Load1             *float64  `json:"load1,omitzero"`
	Load5             *float64  `json:"load5,omitzero"`
	Load15            *float64  `json:"load15,omitzero"`
	MemTotalBytes     *int64    `json:"mem_total_bytes,omitzero"`
	MemAvailableBytes *int64    `json:"mem_available_bytes,omitzero"`
	SwapTotalBytes    *int64    `json:"swap_total_bytes,omitzero"`
	SwapUsedBytes     *int64    `json:"swap_used_bytes,omitzero"`
	Disks             []Disk    `json:"disks,omitzero"`
	NetRxBps          *float64  `json:"net_rx_bps,omitzero"`
	NetTxBps          *float64  `json:"net_tx_bps,omitzero"`
	UptimeSeconds     *int64    `json:"uptime_seconds,omitzero"`
}

type Stats struct {
	BufferedSamples     int `json:"buffered_samples,omitzero"`
	DroppedSamples      int `json:"dropped_samples,omitzero"`
	ConsecutiveFailures int `json:"consecutive_failures,omitzero"`
}

type PushRequest struct {
	ProtocolVersion int       `json:"protocol_version"`
	AgentVersion    string    `json:"agent_version"`
	SentAt          time.Time `json:"sent_at"`
	IntervalSeconds int       `json:"interval_seconds"`
	Host            HostInfo  `json:"host"`
	Stats           Stats     `json:"stats,omitzero"`
	Samples         []Sample  `json:"samples"`
}

type Hints struct {
	IntervalSeconds    int    `json:"interval_seconds"`
	MinAgentVersion    string `json:"min_agent_version"`
	LatestAgentVersion string `json:"latest_agent_version"`
	PublicURL          string `json:"public_url,omitzero"`
}

type PushResponse struct {
	ServerTime  time.Time `json:"server_time"`
	HostID      string    `json:"host_id"`
	Paused      bool      `json:"paused,omitzero"`
	Accepted    int       `json:"accepted"`
	Duplicate   int       `json:"duplicate"`
	TooOld      int       `json:"too_old"`
	ClockSkewMS int64     `json:"clock_skew_ms"`
	TSReplaced  bool      `json:"ts_replaced"`
	Hints       Hints     `json:"hints"`
}

type EnrollRequest struct {
	ProtocolVersion int      `json:"protocol_version"`
	AgentVersion    string   `json:"agent_version"`
	Name            *string  `json:"name,omitzero"`
	Group           *string  `json:"group,omitzero"`
	Provider        *string  `json:"provider,omitzero"`
	Region          *string  `json:"region,omitzero"`
	AgentSecret     Secret   `json:"agent_secret,omitzero"`
	Host            HostInfo `json:"host"`
}

type GroupRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type EnrollResponse struct {
	HostID       string    `json:"host_id"`
	Name         string    `json:"name"`
	Group        GroupRef  `json:"group"`
	AgentSecret  string    `json:"agent_secret"`
	ServerTime   time.Time `json:"server_time"`
	HubPublicURL string    `json:"hub_public_url"`
	Hints        Hints     `json:"hints"`
}

func FromFileManager(mount string) bool {
	rest, under := strings.CutPrefix(mount, "/run/media/")
	if !under {
		rest, under = strings.CutPrefix(mount, "/media/")
	}
	person, volume, two := strings.Cut(rest, "/")
	return under && two && person != "" && volume != "" && !strings.Contains(volume, "/")
}
