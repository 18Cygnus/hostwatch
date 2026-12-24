package alert

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

type Kind string

const (
	HostOffline     Kind = "host_offline"
	CheckFailing    Kind = "check_failing"
	MetricThreshold Kind = "metric_threshold"
	DiskForecast    Kind = "disk_forecast"
	CertExpiry      Kind = "cert_expiry"
	HostRebooted    Kind = "host_rebooted"
	BackupStale     Kind = "backup_stale"
)

type FieldError struct{ Field, Code, Message string }

type Params interface {
	View() map[string]any
	read(*reader)
}

type HostOfflineParams struct {
	RecoverSamples int `json:"recover_samples"`
}

type CheckFailingParams struct {
	FailCount    int `json:"fail_count"`
	RecoverCount int `json:"recover_count"`
}

type MetricThresholdParams struct {
	Metric            string   `json:"metric"`
	Op                string   `json:"op"`
	Threshold         float64  `json:"threshold"`
	Clear             *float64 `json:"clear"`
	RecoverForSeconds int      `json:"recover_for_seconds"`
}

type DiskForecastParams struct {
	HorizonSeconds      int `json:"horizon_seconds"`
	MinUsedPct          int `json:"min_used_pct"`
	LookbackSeconds     int `json:"lookback_seconds"`
	ClearHorizonSeconds int `json:"clear_horizon_seconds"`
}

type CertExpiryParams struct {
	DaysLeft int `json:"days_left"`
}

type HostRebootedParams struct {
	UptimeBelowSeconds int `json:"uptime_below_seconds"`
	AutoResolveSeconds int `json:"auto_resolve_seconds"`
}

type BackupStaleParams struct {
	MaxAgeHours    int  `json:"-"`
	BackupsEnabled bool `json:"-"`
}

var operators = map[string]string{"above": "gt", "below": "lt"}

var metricOperator = map[string]string{"cpu": "above", "disk": "above", "mem_available": "below"}

func Defaults(k Kind) Params {
	switch k {
	case HostOffline:
		return &HostOfflineParams{RecoverSamples: 2}
	case CheckFailing:
		return &CheckFailingParams{FailCount: 2, RecoverCount: 2}
	case MetricThreshold:
		return &MetricThresholdParams{RecoverForSeconds: 120}
	case DiskForecast:
		return &DiskForecastParams{HorizonSeconds: 14400, MinUsedPct: 70, LookbackSeconds: 21600, ClearHorizonSeconds: 28800}
	case CertExpiry:
		return &CertExpiryParams{DaysLeft: 14}
	case HostRebooted:
		return &HostRebootedParams{UptimeBelowSeconds: 180, AutoResolveSeconds: 600}
	case BackupStale:
		return &BackupStaleParams{MaxAgeHours: 36}
	}
	return nil
}

func stored(k Kind, data string) (Params, error) {
	p := Defaults(k)
	if p == nil {
		return nil, fmt.Errorf("alert: unknown rule kind %q", k)
	}
	if err := json.Unmarshal([]byte(data), p); err != nil {
		return nil, err
	}
	view, err := json.Marshal(p.View())
	if err != nil {
		return nil, err
	}
	var shown map[string]jsontext.Value
	if err := json.Unmarshal(view, &shown); err != nil {
		return nil, err
	}
	if bad := Apply(Defaults(k), shown); bad != nil {
		return nil, fmt.Errorf("alert: %s %s", bad[0].Field, bad[0].Code)
	}
	return p, nil
}

func Apply(p Params, sent map[string]jsontext.Value) []FieldError {
	r := &reader{sent: maps.Clone(sent)}
	p.read(r)
	for _, name := range slices.Sorted(maps.Keys(r.sent)) {
		r.fail(name, "unknown_field", "Not a parameter of this kind.")
	}
	return r.bad
}

type reader struct {
	sent map[string]jsontext.Value
	bad  []FieldError
}

func (r *reader) fail(name, code, message string) {
	r.bad = append(r.bad, FieldError{"params." + name, code, message})
}

func (r *reader) take(name string) (jsontext.Value, bool) {
	raw, ok := r.sent[name]
	delete(r.sent, name)
	return raw, ok
}

func (r *reader) integer(name string, into *int, least, most int) bool {
	raw, ok := r.take(name)
	if !ok {
		return false
	}
	n, code := Integer(raw, least, most)
	if code != "" {
		r.fail(name, code, fmt.Sprintf("Must be a whole number from %d to %d.", least, most))
		return false
	}
	*into = n
	return true
}

func Integer(raw jsontext.Value, least, most int) (n int, code string) {
	if raw.Kind() != '0' || strings.ContainsAny(string(raw), ".eE") {
		return 0, "invalid_format"
	}
	n, err := strconv.Atoi(string(raw))
	if err != nil || n < least || n > most {
		return 0, "out_of_range"
	}
	return n, ""
}

func (r *reader) percent(name string, raw jsontext.Value) (float64, bool) {
	if raw.Kind() != '0' || strings.ContainsAny(string(raw), "eE") {
		r.fail(name, "invalid_format", "Must be a number from 1 to 100.")
		return 0, false
	}
	n, err := strconv.ParseFloat(string(raw), 64)
	if err != nil || n < 1 || n > 100 {
		r.fail(name, "out_of_range", "Must be a number from 1 to 100.")
		return 0, false
	}
	return n, true
}

func (r *reader) choice(name string, into *string, stored map[string]string) {
	raw, ok := r.take(name)
	if !ok {
		return
	}
	var value string
	if raw.Kind() == '"' && json.Unmarshal(raw, &value) == nil && stored[value] != "" {
		*into = stored[value]
		return
	}
	r.fail(name, "invalid_format", "Must be one of "+strings.Join(slices.Sorted(maps.Keys(stored)), ", ")+".")
}

func (p *HostOfflineParams) read(*reader) {}

func (p *HostOfflineParams) View() map[string]any { return map[string]any{} }

func (p *CheckFailingParams) read(r *reader) {
	r.integer("consecutive_failures", &p.FailCount, 1, 10)
	r.integer("recover_passes", &p.RecoverCount, 1, 10)
}

func (p *CheckFailingParams) View() map[string]any {
	return map[string]any{"consecutive_failures": p.FailCount, "recover_passes": p.RecoverCount}
}

func (p *MetricThresholdParams) operator() string {
	return map[string]string{"gt": "above", "lt": "below"}[p.Op]
}

func (p *MetricThresholdParams) read(r *reader) {
	r.choice("metric", &p.Metric, map[string]string{"cpu": "cpu", "disk": "disk", "mem_available": "mem_available"})
	r.choice("operator", &p.Op, operators)
	if raw, ok := r.take("threshold"); ok {
		if n, ok := r.percent("threshold", raw); ok {
			p.Threshold = n
		}
	}
	if raw, ok := r.take("clear_threshold"); ok {
		if raw.Kind() == 'n' {
			p.Clear = nil
		} else if n, ok := r.percent("clear_threshold", raw); ok {
			p.Clear = &n
		}
	}
	r.integer("recover_for_seconds", &p.RecoverForSeconds, 0, 7200)
	if len(r.bad) > 0 {
		return
	}
	for _, f := range []struct {
		name    string
		missing bool
	}{{"metric", p.Metric == ""}, {"operator", p.Op == ""}, {"threshold", p.Threshold == 0}} {
		if f.missing {
			r.fail(f.name, "required", "Required.")
		}
	}
	if len(r.bad) > 0 {
		return
	}
	if want := metricOperator[p.Metric]; p.operator() != want {
		r.fail("operator", "invalid_format", "Must be "+want+" for "+p.Metric+".")
		return
	}
	if p.Op == "gt" && p.Threshold > 99 {
		r.fail("threshold", "out_of_range", "Must be at most 99 for above.")
		return
	}
	if p.Clear != nil && (p.Op == "gt" && *p.Clear > p.Threshold || p.Op == "lt" && *p.Clear < p.Threshold) {
		r.fail("clear_threshold", "out_of_range", "Must be on the safe side of threshold or equal to it.")
	}
}

func (p *MetricThresholdParams) View() map[string]any {
	return map[string]any{"metric": p.Metric, "operator": p.operator(), "threshold": p.Threshold,
		"clear_threshold": p.Clear, "recover_for_seconds": p.RecoverForSeconds}
}

func (p *DiskForecastParams) read(r *reader) {
	hours := 0
	if r.integer("fills_within_hours", &hours, 1, 720) {
		p.HorizonSeconds, p.ClearHorizonSeconds = hours*3600, 2*hours*3600
	}
	r.integer("only_above_pct", &p.MinUsedPct, 1, 99)
}

func (p *DiskForecastParams) View() map[string]any {
	return map[string]any{"fills_within_hours": p.HorizonSeconds / 3600, "only_above_pct": p.MinUsedPct}
}

func (p *CertExpiryParams) read(r *reader) { r.integer("days_below", &p.DaysLeft, 1, 90) }

func (p *CertExpiryParams) View() map[string]any { return map[string]any{"days_below": p.DaysLeft} }

func (p *HostRebootedParams) read(r *reader) {
	r.integer("uptime_below_seconds", &p.UptimeBelowSeconds, 30, 3600)
}

func (p *HostRebootedParams) View() map[string]any {
	return map[string]any{"uptime_below_seconds": p.UptimeBelowSeconds}
}

func (p *BackupStaleParams) read(r *reader) { r.integer("max_age_hours", &p.MaxAgeHours, 2, 720) }

func (p *BackupStaleParams) View() map[string]any {
	return map[string]any{"max_age_hours": p.MaxAgeHours}
}
