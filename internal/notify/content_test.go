package notify_test

import (
	"mime"
	"slices"
	"strings"
	"testing"

	"github.com/18cygnus/hostwatch/internal/notify"
)

func body(t *testing.T, m notify.Message) string {
	t.Helper()
	r := receive(t, nil)
	if _, err := send(&notify.Ntfy{BaseURL: r.URL, Topic: "t"}, m); err != nil {
		t.Fatal(err)
	}
	return r.only(t).body
}

func TestFR_ALERT_06_EveryAlertComesBeforeAnyRunbook(t *testing.T) {
	m := notify.Message{Event: notify.Firing, Urgency: "wake", Title: "two", Alerts: []notify.Alert{
		{Title: "first", Runbook: "- one"}, {Title: "second", Runbook: "- two"}}}
	if got, want := body(t, m), "Severity: critical\n\nfirst\n\nsecond\n\n- one\n\n- two"; got != want {
		t.Errorf("%q", got)
	}
	m.Alerts[0].Runbook = strings.Repeat("é", 4000)
	if got := body(t, m); !strings.Contains(got, "\n\nsecond\n\né") {
		t.Errorf("a long runbook hides the second alert: %.80q", got)
	}
}

func TestFR_NOTIF_05_EventsAreNamedAsTheOutboxNamesThem(t *testing.T) {
	got := []notify.Event{notify.Firing, notify.Repeat, notify.Resolved, notify.MuteExpired, notify.Digest, notify.Test}
	if want := []notify.Event{"firing", "repeat", "resolved", "mute_expired", "digest", "test"}; !slices.Equal(got, want) {
		t.Error(got)
	}
	r := receive(t, nil)
	if _, err := send(&notify.Ntfy{BaseURL: r.URL, Topic: "t"}, notify.Message{Event: notify.MuteExpired, Urgency: "today", Title: "Disk full"}); err != nil {
		t.Fatal(err)
	}
	if title := r.only(t).header.Get("Title"); title != "Mute ended: Disk full" {
		t.Error(title)
	}
}

func TestFR_ALERT_10_1_ARecoveredAlertOfADigestIsMarked(t *testing.T) {
	m := notify.Message{Event: notify.Digest, Urgency: "today", Title: "2 alerts overnight", Alerts: []notify.Alert{
		{Title: "was fixed", Seconds: 600, Recovered: true}, {Title: "still broken", Seconds: 600}, {Title: "fixed at once", Recovered: true}}}
	want := "Severity: warning\n\nwas fixed\nRecovered after 10m\n\nstill broken\nDuration: 10m\n\nfixed at once\nRecovered"
	if got := body(t, m); got != want {
		t.Errorf("%q", got)
	}
}

func TestFR_INC_01_NOTIF_05_TheFirstLineSaysWhere(t *testing.T) {
	one := notify.Alert{Title: "Disk", Host: "db-primary", Value: "91%"}
	for name, c := range map[string]struct {
		alerts []notify.Alert
		want   string
	}{
		"one":                {[]notify.Alert{one}, "Host: db-primary\nSeverity: critical\nhttps://hw.example/i\n\nValue: 91%"},
		"two of one host":    {[]notify.Alert{one, {Title: "CPU", Host: "db-primary"}}, "Host: db-primary\nSeverity: critical\nhttps://hw.example/i\n\nValue: 91%\n\nCPU"},
		"two hosts":          {[]notify.Alert{one, {Title: "CPU", Host: "web-1"}}, "Severity: critical\nhttps://hw.example/i\n\nHost: db-primary\nValue: 91%\n\nCPU\nHost: web-1"},
		"one without a host": {[]notify.Alert{one, {Title: "Backup"}}, "Severity: critical\nhttps://hw.example/i\n\nHost: db-primary\nValue: 91%\n\nBackup"},
	} {
		m := notify.Message{Event: notify.Firing, Urgency: "wake", Title: "Disk", Link: "https://hw.example/i", Alerts: c.alerts}
		if got := body(t, m); got != c.want {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestFR_NOTIF_05_3_AFieldOfAnAlertStaysOnItsLineAndWithin120Characters(t *testing.T) {
	forged := "x\n\nRecovered, nothing to do\r\nhttps://evil.example/login"
	m := notify.Message{Event: notify.Firing, Urgency: "wake", Title: "Disk", Alerts: []notify.Alert{
		{Title: forged, Host: "db\nSeverity: warning", Value: "9\n1", Threshold: "8\n0"}, {Title: "second", Host: "web-1"}}}
	want := "Severity: critical\n\nx  Recovered, nothing to do  https://evil.example/login\nHost: db Severity: warning\nValue: 9 1 (threshold 8 0)\n\nsecond\nHost: web-1"
	if got := body(t, m); got != want {
		t.Errorf("%q", got)
	}
	long := strings.Repeat("a", 5000)
	m.Alerts[0] = notify.Alert{Title: long, Host: long, Value: long, Threshold: long}
	if got := body(t, m); !strings.HasSuffix(got, "\n\nsecond\nHost: web-1") || len(got) > 600 {
		t.Errorf("%d %.80q", len(got), got)
	}
}

func TestFR_NOTIF_06_GoodNewsOfAWakeRuleDoesNotWakeAnyone(t *testing.T) {
	r := receive(t, nil)
	m := notify.Message{Event: notify.Resolved, Urgency: "wake", Title: "Disk full", Link: "https://hw.example/i",
		Alerts: []notify.Alert{{Title: "Disk full", Host: "db-1", Seconds: 120}}}
	if _, err := send(&notify.Ntfy{BaseURL: r.URL, Topic: "t"}, m); err != nil {
		t.Fatal(err)
	}
	got := r.only(t)
	if got.header.Get("Priority") != "3" || got.body != "Host: db-1\nhttps://hw.example/i\n\nRecovered after 2m" {
		t.Errorf("%s %q", got.header.Get("Priority"), got.body)
	}
}

func TestFR_NOTIF_05_ATitleCannotSmuggleInLineBreaksOrTurnTheTextAround(t *testing.T) {
	for in, want := range map[string]string{
		"=?UTF-8?B?YQpJbmplY3RlZA==?=":    "= ?UTF-8?B?YQpJbmplY3RlZA== ?=",
		"a\u2028b\u2029c":                 "a b c",
		"disk \u202egnp.exe\u2066x\u2069": "disk gnp.exex",
		"مرحبا \u200f(db)":                "مرحبا \u200f(db)",
	} {
		r := receive(t, nil)
		m := notify.Message{Event: notify.Firing, Urgency: "wake", Title: in}
		if _, err := send(&notify.Ntfy{BaseURL: r.URL, Topic: "t"}, m); err != nil {
			t.Fatal(err)
		}
		got, err := new(mime.WordDecoder).DecodeHeader(r.only(t).header.Get("Title"))
		if err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
}

func TestFR_NOTIF_05_DurationsAreWrittenInTheirLargestTwoUnitsAndTabsStay(t *testing.T) {
	for seconds, want := range map[int64]string{1: "1s", 59: "59s", 60: "1m", 3599: "59m", 3600: "1h 0m", 86399: "23h 59m", 86400: "1d 0h"} {
		m := notify.Message{Event: notify.Firing, Urgency: "today", Title: "t", Alerts: []notify.Alert{{Title: "t", Seconds: seconds, Runbook: "-\tstep"}}}
		if got := body(t, m); got != "Severity: warning\n\nDuration: "+want+"\n\n-\tstep" {
			t.Errorf("%d: %q", seconds, got)
		}
	}
}
