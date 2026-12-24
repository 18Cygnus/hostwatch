package alert

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
)

const titleLimit = 120

type series struct{ key, label string }

var chart = map[string]series{
	"cpu":                {"cpu", "CPU %"},
	"disk":               {"disk", "Disk used %"},
	"mem_available":      {"mem_available", "Available memory %"},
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

func percent(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) + "%" }

func alarm(p *pass, r Rule, s subject, observed *float64) storeconfig.Alarm {
	name := s.name()
	a := storeconfig.Alarm{RuleID: r.ID, Key: s.key(r.ID), SubjectType: s.kind, HostID: s.hostID(), CheckID: s.checkID(),
		MetricKey: seriesOf(r).key, MetricLabel: seriesOf(r).label, Observed: observed, At: p.wall}
	seen := 0.0
	if observed != nil {
		seen = *observed
	}
	threshold := func(v float64) { a.Threshold = &v }
	switch params := r.Params.(type) {
	case *HostOfflineParams:
		a.Title = name + " stopped reporting"
		a.Lede = "No data from " + name + " for " + shortDuration(offlineAfter(r, s.host)) + ", so nothing on it can be checked."
		a.Note = fmt.Sprintf("Expected %d per minute", 60/s.host.IntervalSeconds)
	case *MetricThresholdParams:
		threshold(params.Threshold)
		shown := percent(float64(int(seen*10+0.5)) / 10)
		side := map[string]string{"gt": "above ", "lt": "below "}[params.Op] + percent(params.Threshold)
		switch params.Metric {
		case "cpu":
			a.Title, a.Lede = name+" CPU at "+shown, "CPU on "+name+" is "+side+"."
		case "disk":
			a.Title, a.Lede = name+" disk at "+shown, "The fullest disk on "+name+" is "+side+" used."
			if mount := s.host.Latest.DiskWorstMount; mount != nil {
				a.Note = "Fullest mount: " + *mount
			}
		default:
			a.Title, a.Lede = name+" has "+shown+" memory available", "Available memory on "+name+" is "+side+"."
		}
	case *CheckFailingParams:
		a.Title = name + " is failing"
		a.Lede = fmt.Sprintf("Failed checks of %s in a row: %d.", name, int(seen))
		a.Observed = nil
	case *CertExpiryParams:
		threshold(float64(params.DaysLeft))
		a.Title = fmt.Sprintf("%s certificate expiring, days left: %d", name, int(seen))
		a.Lede = fmt.Sprintf("The TLS certificate of %s has fewer than %d days left.", name, params.DaysLeft)
		if seen < 0 {
			a.Title = fmt.Sprintf("%s certificate expired, days ago: %d", name, -int(seen))
			a.Lede = "The TLS certificate of " + name + " has expired."
		}
	case *HostRebootedParams:
		threshold(float64(params.UptimeBelowSeconds))
		a.Title = name + " rebooted"
		a.Lede = name + " restarted and had been up for " + shortDuration(time.Duration(seen)*time.Second) + "."
	case *BackupStaleParams:
		threshold(float64(params.MaxAgeHours))
		a.Title = "Backups are stale"
		a.Lede = fmt.Sprintf("There has been no successful backup for more than %d hours.", params.MaxAgeHours)
	}
	if utf8.RuneCountInString(a.Title) > titleLimit {
		a.Title = string([]rune(a.Title)[:titleLimit])
	}
	return a
}
