package alert

import (
	"context"
	"slices"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/readmodel"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type Rule struct {
	storeconfig.AlertRule
	Params Params
}

func Rules(ctx context.Context, tx *sqlitex.Tx, id string) ([]Rule, error) {
	rows, err := storeconfig.AlertRules(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	out := make([]Rule, len(rows))
	for i, row := range rows {
		params, err := stored(Kind(row.Kind), row.ParamsJSON)
		if err != nil {
			params = nil
		}
		if backup, ok := params.(*BackupStaleParams); ok {
			if backup.BackupsEnabled, backup.MaxAgeHours, err = storeconfig.BackupRule(ctx, tx); err != nil {
				return nil, err
			}
		}
		out[i] = Rule{row, params}
	}
	return out, nil
}

var kindScopes = map[Kind][]string{
	HostOffline:     {"all", "group", "host"},
	CheckFailing:    {"all", "group", "host", "check"},
	MetricThreshold: {"all", "group", "host"},
	DiskForecast:    {"all", "group", "host"},
	CertExpiry:      {"all", "group", "host", "check"},
	HostRebooted:    {"all", "group", "host"},
	BackupStale:     {"hub"},
}

func (k Kind) Valid() bool { return kindScopes[k] != nil }

func (k Kind) Scope() string { return kindScopes[k][0] }

func (k Kind) Scopes(scope string) bool { return slices.Contains(kindScopes[k], scope) }

func (p *MetricThresholdParams) value(latest *readmodel.Latest) *float64 {
	return map[string]*float64{"cpu": latest.CPUPct, "disk": latest.DiskUsedPct, "mem_available": latest.MemAvailPct}[p.Metric]
}

func (p *MetricThresholdParams) Breach(latest *readmodel.Latest) (value float64, breached bool) {
	read := p.value(latest)
	if read == nil {
		return 0, false
	}
	return *read, p.Op == "gt" && *read > p.Threshold || p.Op == "lt" && *read < p.Threshold
}

func (p *MetricThresholdParams) Cleared(latest *readmodel.Latest) (value float64, cleared bool) {
	read, level := p.value(latest), p.Threshold
	if p.Clear != nil {
		level = *p.Clear
	}
	if read == nil {
		return 0, false
	}
	return *read, p.Op == "gt" && *read <= level || p.Op == "lt" && *read >= level
}

type Preset struct {
	Key, Name, Description string
	Kind                   Kind
	Urgency                string
	Enabled, Safety        bool
	ForSeconds             int
	Params                 string
	Runbook                string
	Unavailable            string
}

var Presets = []Preset{
	{Key: "host_offline", Name: "Host offline", Description: "No data from the agent for 3 minutes.",
		Kind: HostOffline, Urgency: "wake", Enabled: true, ForSeconds: 180, Params: `{"recover_samples":2}`,
		Runbook: "- Open the provider console and check the VM state\n- Ping the host address from another machine\n- Check that the agent service is running"},
	{Key: "check_failing", Name: "Uptime check failing", Description: "2 failed checks in a row, recovers after 2 passes.",
		Kind: CheckFailing, Urgency: "wake", Enabled: true, Params: `{"fail_count":2,"recover_count":2}`},
	{Key: "disk_will_fill", Name: "Disk will fill", Description: "Full within 4 hours at the current rate, once it is above 70 %.",
		Kind: DiskForecast, Urgency: "wake", Enabled: true, Safety: true, ForSeconds: 300,
		Params: `{"horizon_seconds":14400,"min_used_pct":70,"lookback_seconds":21600,"clear_horizon_seconds":28800}`},
	{Key: "disk_almost_full", Name: "Disk almost full", Description: "Disk above 90 % for 2 minutes, clears below 80 %.",
		Kind: MetricThreshold, Urgency: "today", Enabled: true, ForSeconds: 120,
		Params: `{"metric":"disk","op":"gt","threshold":90,"clear":80,"recover_for_seconds":120}`},
	{Key: "tls_expiring", Name: "TLS certificate expiring", Description: "Less than 14 days left on an HTTPS check.",
		Kind: CertExpiry, Urgency: "today", Enabled: true, Safety: true, Params: `{"days_left":14}`},
	{Key: "backup_stale", Name: "Backup stale", Description: "The last successful backup is older than the limit.",
		Kind: BackupStale, Urgency: "today", Enabled: true, Safety: true, Params: `{}`,
		Runbook: "- Open Settings, then Backups, and read the last error\n- Press Back up now and watch the result"},
	{Key: "cpu_busy", Name: "CPU busy", Description: "CPU above 85 % for 10 minutes, clears below 75 %.",
		Kind: MetricThreshold, Urgency: "log", Enabled: true, ForSeconds: 600,
		Params: `{"metric":"cpu","op":"gt","threshold":85,"clear":75,"recover_for_seconds":120}`},
	{Key: "host_rebooted", Name: "Host rebooted", Description: "Uptime under 3 minutes.",
		Kind: HostRebooted, Urgency: "log", Enabled: true, Params: `{"uptime_below_seconds":180,"auto_resolve_seconds":600}`},
	{Key: "ram_low", Name: "RAM running out", Description: "Available memory under 10 % for 5 minutes, clears above 15 %.",
		Kind: MetricThreshold, Urgency: "today", ForSeconds: 300,
		Params: `{"metric":"mem_available","op":"lt","threshold":10,"clear":15,"recover_for_seconds":120}`},
	{Key: "drive_failing", Name: "Drive or RAID failing", Description: "SMART failure, media errors or a degraded array.",
		Unavailable: "The agent does not read drive health in v0.1."},
	{Key: "restart_loop", Name: "Container restart loop", Description: "A container keeps restarting.",
		Unavailable: "The agent does not watch containers in v0.1."},
	{Key: "oom_kill", Name: "Out-of-memory kill", Description: "The kernel killed a process to free memory.",
		Unavailable: "The agent does not read the kernel log in v0.1."},
	{Key: "backup_missed", Name: "Backup missed twice", Description: "Your own cron job stopped reporting.",
		Unavailable: "v0.1 has no ping endpoint for cron jobs."},
	{Key: "too_hot", Name: "Too hot", Description: "Above the sensor's own limit.",
		Unavailable: "The agent does not read temperatures in v0.1."},
}

func (p Preset) Decode() (Params, error) { return stored(p.Kind, p.Params) }

func (p Preset) RemindSeconds() int {
	if p.Urgency == "wake" {
		return storeconfig.WakeRemindSeconds
	}
	return storeconfig.DefaultRemindSeconds
}

func PresetFor(key string) (Preset, bool) {
	i := slices.IndexFunc(Presets, func(p Preset) bool { return p.Key == key && p.Unavailable == "" })
	if i < 0 {
		return Preset{}, false
	}
	return Presets[i], true
}

func (k Kind) Default() Preset {
	return Presets[slices.IndexFunc(Presets, func(p Preset) bool { return p.Kind == k })]
}
