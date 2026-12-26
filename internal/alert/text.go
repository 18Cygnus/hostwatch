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
	string(DiskForecast): {"disk", "Disk used %"},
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

func fitted(name, rest string) string {
	kept := []rune(name)
	return string(kept[:min(len(kept), titleLimit-utf8.RuneCountInString(rest))]) + rest
}

func roughly(d time.Duration) string {
	switch {
	case d < 10*time.Minute:
		return "under 10 minutes"
	case d < 2*time.Hour:
		return fmt.Sprintf("about %.0f minutes", 10*math.Round(d.Minutes()/10))
	case d < 48*time.Hour:
		return fmt.Sprintf("about %.0f hours", math.Round(d.Hours()))
	}
	return fmt.Sprintf("about %.0f days", math.Round(d.Hours()/24))
}

func rounded(v float64) string { return percent(math.Round(v*10) / 10) }

var s3Series = series{"s3_copy_age", "Hours since the last copy to S3"}

var backupFailures = map[string]string{
	"folder_missing":         "the backup folder is missing",
	"folder_not_writable":    "the hub cannot write to the folder",
	"disk_full":              "the disk is full",
	"integrity_check_failed": "the hub’s database is damaged",
	"database_too_large":     "the database is over 2 GB",
	"interrupted":            "the hub stopped while it was running",
}

var s3Failures = map[string]string{
	"s3_access_denied":        "the storage refused the key",
	"s3_bucket_not_found":     "the storage has no bucket of that name",
	"s3_wrong_region":         "the storage expects another region",
	"s3_clock_skew":           "the clock of the hub or of the storage is wrong",
	"s3_connect_failed":       "the storage did not answer",
	"s3_timeout":              "the storage did not answer",
	"s3_dns_failed":           "the name of the storage was not found",
	"s3_tls_failed":           "the secure connection to the storage failed",
	"s3_blocked_target":       "the hub does not connect to that address",
	"s3_not_stored":           "the storage said yes and does not have the file",
	"s3_secret_needs_reentry": "the S3 secret has to be entered again",
	"s3_folder_missing":       "the backup folder of the hub does not answer",
	"s3_archive_unreadable":   "the hub could not read the backup file",
	"s3_http_3xx":             "the storage address redirects elsewhere",
	"s3_http_4xx":             "the storage refused the request",
	"s3_http_5xx":             "the storage had an error",
	"s3_bad_endpoint":         "the storage address cannot be used",
	"s3_bad_response":         "the storage sent an answer the hub cannot read",
	"s3_incomplete":           "the transfer was cut off",
	"s3_interrupted":          "the copy was stopped before it finished",
	"s3_object_not_found":     "the storage did not find the file",
	"s3_too_large":            "the storage sent more than expected",
	"s3_failed":               "it did not go through",
	"s3_archive_damaged":      "the newest backup on the hub is damaged",
	"verify_failed":           "the newest backup on the hub is damaged",
}

func whyNotInS3(code string) string {
	if code == "" {
		return ""
	}
	return because(cmp.Or(s3Failures[code], s3Failures["s3_failed"]))
}

func because(why string) string {
	if why == "" {
		return ""
	}
	return ": " + why
}

func alarm(p *pass, r Rule, s subject, observed *float64, fill Fill) storeconfig.Alarm {
	name := s.name()
	a := storeconfig.Alarm{RuleID: r.ID, Key: s.key(r.ID), SubjectType: s.kind, HostID: s.hostID(), CheckID: s.checkID(),
		MetricKey: seriesOf(r).key, MetricLabel: seriesOf(r).label, Observed: observed, At: p.wall}
	seen := 0.0
	if observed != nil {
		seen = *observed
	}
	threshold := func(v float64) { a.Threshold = &v }
	titled := func(rest string) { a.Title = fitted(name, rest) }
	switch params := r.Params.(type) {
	case *HostOfflineParams:
		titled(" stopped reporting")
		a.Began = s.host.LastHeard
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
			titled(" disk " + storeconfig.ShortMount(s.mount) + " at " + shown)
			a.Lede = s.mount + " on " + name + " is " + side + " used."
			a.Note = "Mount: " + s.mount
		default:
			titled(" has " + shown + " memory available")
			a.Lede = "Available memory on " + name + " is " + side + "."
		}
	case *DiskForecastParams:
		if fill.Full {
			titled(" disk " + storeconfig.ShortMount(s.mount) + " full")
			a.Lede = fill.Mount + " on " + name + " has almost no space left (" + rounded(fill.UsedPct) + " used)."
		} else {
			titled(" disk " + storeconfig.ShortMount(s.mount) + " is filling up")
			a.Lede = fill.Mount + " on " + name + " is " + rounded(fill.UsedPct) + " used, and will be full in " + roughly(fill.Soon) + " at the current rate."
		}
		a.Note = "Mount: " + fill.Mount
	case *CheckFailingParams:
		titled(" is failing")
		a.Began = s.check.FailingSince
		a.Lede = failure(s.check)
		a.Observed = nil
	case *CertExpiryParams:
		threshold(float64(params.DaysLeft))
		suffix, expired := certTitle(s.check.CertNotAfter, int(seen), p.wall, p.zone)
		titled(suffix)
		a.Lede = certLede(name, params.DaysLeft, expired)
	case *HostRebootedParams:
		threshold(float64(params.UptimeBelowSeconds))
		titled(" rebooted")
		a.Lede = name + " restarted and had been up for " + shortDuration(time.Duration(seen)*time.Second) + "."
	case *BackupStaleParams:
		threshold(float64(params.MaxAgeHours))
		a.Title = "Backups are stale"
		a.Lede = fmt.Sprintf("There has been no successful backup for more than %d hours%s.", params.MaxAgeHours, because(backupFailures[p.view.LastBackupError]))
		if s.id == s3Copy {
			a.Title, a.MetricKey, a.MetricLabel = "Backups to S3 are stale", s3Series.key, s3Series.label
			a.Runbook = "- Open Settings, then Backups: it says what is wrong with the copy to S3 and what to do\n- Press Back up now there to try again. Each cause is under “When a copy fails” in docs/deploy/s3.md"
			a.Lede = fmt.Sprintf("No backup has reached S3 for more than %d hours%s.", params.MaxAgeHours, whyNotInS3(p.view.S3Failure))
		}
	}
	return a
}
