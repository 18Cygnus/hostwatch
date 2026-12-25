package alert

import (
	"cmp"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/readmodel"
)

const titleLimit = 120

type series struct{ key, label string }

var chart = map[string]series{
	"cpu":                {"cpu", "CPU %"},
	"disk":               {"disk", "Disk used %"},
	"mem_available":      {"mem_available", "Available memory %"},
	string(DiskForecast): {"disk", "Fullest disk used %"},
	string(HostOffline):  {"heartbeat", "Heartbeats per minute"},
	string(CheckFailing): {"check_latency_ms", "Response time (ms)"},
	string(CertExpiry):   {"tls_days_left", "Days left on the certificate"},
	string(HostRebooted): {"uptime", "Uptime (seconds)"},
	string(BackupStale):  {"backup_age", "Hours since the last backup"},
}

func seriesOf(r Rule) series {
	if p, ok := r.Params.(*MetricThresholdParams); ok {
		return chart[p.Metric]
	}
	return chart[r.Kind]
}

func shortDuration(d time.Duration) string {
	d = max(d.Round(time.Second), 0)
	var parts []string
	for _, unit := range []struct {
		size time.Duration
		name string
	}{{time.Hour, "h"}, {time.Minute, "m"}, {time.Second, "s"}} {
		if n := d / unit.size; n > 0 {
			parts = append(parts, strconv.Itoa(int(n))+unit.name)
			d -= n * unit.size
		}
	}
	if parts == nil {
		return "0s"
	}
	return strings.Join(parts, " ")
}

var reasons = map[string]string{
	"timeout":      "no answer in time",
	"dns":          "the name was not found",
	"refused":      "the connection was refused",
	"unreachable":  "the address could not be reached",
	"tls":          "the secure connection failed",
	"cert_expired": "the certificate has expired",
	"status":       "unexpected status",
	"keyword":      "the keyword was not in the page",
	"blocked":      "the hub does not connect to this address",
	"internal":     "the hub could not run the check",
}

func failure(c *readmodel.EngineCheck) string {
	why := cmp.Or(reasons[c.Error], "it failed")
	if c.StatusCode > 0 {
		why += " " + strconv.Itoa(c.StatusCode)
	}
	counted := "checks"
	if c.Failures == 1 {
		counted = "check"
	}
	return fmt.Sprintf("%s: %s, %d %s in a row.", cmp.Or(bare(c.Target), c.Name), why, c.Failures, counted)
}

func bare(target string) string {
	if !strings.Contains(target, "://") {
		return target
	}
	u, err := url.Parse(target)
	if err != nil {
		return ""
	}
	u.User, u.RawQuery, u.ForceQuery, u.Fragment, u.RawFragment = nil, "", false, "", ""
	return u.String()
}

func percent(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) + "%" }

func roughly(d time.Duration) string {
	count, unit := int(math.Round(d.Hours())), "hour"
	switch {
	case d < time.Hour:
		return "under an hour"
	case d >= 48*time.Hour:
		count, unit = int(math.Round(d.Hours()/24)), "day"
	}
	if count != 1 {
		unit += "s"
	}
	return fmt.Sprintf("about %d %s", count, unit)
}

func rounded(v float64) string { return percent(math.Round(v*10) / 10) }

func alarm(p *pass, r Rule, s subject, observed *float64, fill Fill) storeconfig.Alarm {
	name := s.name()
	a := storeconfig.Alarm{RuleID: r.ID, Key: s.key(r.ID), SubjectType: s.kind, HostID: s.hostID(), CheckID: s.checkID(),
		MetricKey: seriesOf(r).key, MetricLabel: seriesOf(r).label, Observed: observed, At: p.wall}
	seen := 0.0
	if observed != nil {
		seen = *observed
	}
	threshold := func(v float64) { a.Threshold = &v }
	titled := func(rest string) {
		kept := []rune(name)
		a.Title = string(kept[:min(len(kept), titleLimit-utf8.RuneCountInString(rest))]) + rest
	}
	switch params := r.Params.(type) {
	case *HostOfflineParams:
		titled(" stopped reporting")
		a.Lede = "No data from " + name + " for " + shortDuration(offlineAfter(r, s.host)) + ", so its metrics are unknown."
		a.Note = fmt.Sprintf("Expected %d per minute", 60/s.host.IntervalSeconds)
	case *MetricThresholdParams:
		threshold(params.Threshold)
		shown := rounded(seen)
		side := map[string]string{"gt": "above ", "lt": "below "}[params.Op] + percent(params.Threshold)
		switch params.Metric {
		case "cpu":
			titled(" CPU at " + shown)
			a.Lede = "CPU on " + name + " is " + side + "."
		case "disk":
			titled(" disk at " + shown)
			a.Lede = "The fullest disk on " + name + " is " + side + " used."
			if mount := s.host.Latest.DiskWorstMount; mount != nil {
				a.Note = "Fullest mount: " + *mount
			}
		default:
			titled(" has " + shown + " memory available")
			a.Lede = "Available memory on " + name + " is " + side + "."
		}
	case *DiskForecastParams:
		outlook, coming := " disk full in "+roughly(fill.Left), " used and will be full in "+roughly(fill.Left)+" at the current rate."
		lede := fill.Mount + " on " + name + " is " + rounded(fill.UsedPct) + coming
		if fill.Full {
			outlook, lede = " disk full", fill.Mount+" on "+name+" has no space left to write ("+rounded(fill.UsedPct)+" used)."
		}
		titled(outlook)
		a.Lede = lede
		a.Note = "Mount: " + fill.Mount
	case *CheckFailingParams:
		titled(" is failing")
		a.Lede = failure(s.check)
		a.Observed = nil
	case *CertExpiryParams:
		threshold(float64(params.DaysLeft))
		titled(fmt.Sprintf(" certificate expiring, days left: %d", int(seen)))
		a.Lede = fmt.Sprintf("The TLS certificate of %s has fewer than %d days left.", name, params.DaysLeft)
		if seen < 0 {
			titled(fmt.Sprintf(" certificate expired, days ago: %d", -int(seen)))
			a.Lede = "The TLS certificate of " + name + " has expired."
		}
	case *HostRebootedParams:
		threshold(float64(params.UptimeBelowSeconds))
		titled(" rebooted")
		a.Lede = name + " restarted and had been up for " + shortDuration(time.Duration(seen)*time.Second) + "."
	case *BackupStaleParams:
		threshold(float64(params.MaxAgeHours))
		a.Title = "Backups are stale"
		a.Lede = fmt.Sprintf("There has been no successful backup for more than %d hours.", params.MaxAgeHours)
	}
	return a
}
