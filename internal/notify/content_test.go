package notify_test

import (
	"fmt"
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
	t.Parallel()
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

func crowd(count int) notify.Message {
	m := notify.Message{Event: notify.Digest, Urgency: "today", Title: fmt.Sprint(count, " alerts overnight"), Link: "https://hw.example/#/incidents"}
	for i := range count {
		m.Alerts = append(m.Alerts, notify.Alert{Title: fmt.Sprintf("Disk %02d almost full", i), Host: fmt.Sprintf("host-%02d", i), Value: "91%", Threshold: "85%",
			Seconds: 600, Link: "https://hw.example/#/incidents/inc_01JXEXAMPLEEXAMPLEEXAMPL", Runbook: "- grow it"})
	}
	return m
}

func unnamed(t *testing.T, text string, alerts int) (missing int) {
	t.Helper()
	for i := range alerts {
		if !strings.Contains(text, fmt.Sprintf("Disk %02d almost full", i)) {
			missing++
		}
	}
	if note := fmt.Sprintf("\n\n%d more not shown, open the dashboard", missing); missing > 0 && !strings.HasSuffix(text, note+"\n\nhttps://hw.example/#/incidents") {
		t.Errorf("%d of %d alerts are missing without a word: %q", missing, alerts, text[max(0, len(text)-120):])
	}
	return missing
}

func TestFR_ALERT_06_5_10_ALongMessageSaysHowManyAlertsDidNotFit(t *testing.T) {
	t.Parallel()
	bot := &notify.Telegram{BotToken: "123456:TESTTESTTEST", ChatID: "1"}
	for name, text := range map[string]func(notify.Message) string{
		"ntfy": func(m notify.Message) string { return body(t, m) },
		"telegram": func(m notify.Message) string {
			r := receive(t, nil)
			if _, err := telegram(t, r, bot, m); err != nil {
				t.Fatal(err)
			}
			return words(t, r.only(t).body)
		},
		"discord": func(m notify.Message) string { return words(t, chat(t, "discord", m)) },
		"slack":   func(m notify.Message) string { return words(t, chat(t, "slack", m)) },
	} {
		shown, whole := 0, 0
		for count := 1; count <= 50; count++ {
			missing := unnamed(t, text(crowd(count)), count)
			if missing == 0 {
				whole = count
			} else if shown == 0 {
				shown = count - missing
			}
			if missing > 0 && count-missing < shown-1 {
				t.Errorf("%s: %d of %d alerts named, although %d fit before", name, count-missing, count, shown)
			}
		}
		if whole < 10 || shown < whole-1 || shown > 40 {
			t.Errorf("%s: whole up to %d alerts, then %d named", name, whole, shown)
		}
	}
}

func words(t *testing.T, body string) string {
	t.Helper()
	var sent struct{ Text, Content string }
	unmarshal(t, body, &sent)
	return sent.Text + sent.Content
}

func TestFR_NOTIF_05_EventsAreNamedAsTheOutboxNamesThem(t *testing.T) {
	t.Parallel()
	got := []notify.Event{notify.Firing, notify.Repeat, notify.Resolved, notify.MuteExpired, notify.Digest, notify.Test}
	if want := []notify.Event{"firing", "repeat", "resolved", "mute_expired", "digest", "test"}; !slices.Equal(got, want) {
		t.Error(got)
	}
	r := receive(t, nil)
	if _, err := send(&notify.Ntfy{BaseURL: r.URL, Topic: "t"}, notify.Message{Event: notify.MuteExpired, Urgency: "today", Title: "Disk full"}); err != nil {
		t.Fatal(err)
	}
	if title := r.only(t).header.Get("Title"); title != "Still firing: Disk full (mute ended)" {
		t.Error(title)
	}
}

func TestFR_ALERT_10_1_ARecoveredAlertOfADigestIsMarked(t *testing.T) {
	t.Parallel()
	m := notify.Message{Event: notify.Digest, Urgency: "today", Title: "2 alerts overnight", Alerts: []notify.Alert{
		{Title: "was fixed", Seconds: 600, Recovered: true}, {Title: "still broken", Seconds: 600}, {Title: "fixed at once", Recovered: true}}}
	want := "was fixed\nRecovered after 10m\n\nstill broken\nDuration: 10m\n\nfixed at once\nRecovered"
	if got := body(t, m); got != want {
		t.Errorf("%q", got)
	}
}

func TestFR_INC_01_NOTIF_05_TheFirstLineSaysWhere(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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

func TestFR_NOTIF_05_3_ATitleThatThePrefixCutsIsWholeInTheBody(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", 110) + " on db-1"
	for event, want := range map[notify.Event]string{notify.Firing: "Severity: critical", notify.Repeat: "Severity: critical\n\n" + long} {
		if got := body(t, notify.Message{Event: event, Urgency: "wake", Title: long, Alerts: []notify.Alert{{Title: long}}}); got != want {
			t.Errorf("%s: %q", event, got)
		}
	}
}

func TestFR_NOTIF_06_GoodNewsOfAWakeRuleDoesNotWakeAnyone(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
	for seconds, want := range map[int64]string{1: "1s", 59: "59s", 60: "1m", 3599: "59m", 3600: "1h 0m", 86399: "23h 59m", 86400: "1d 0h"} {
		m := notify.Message{Event: notify.Firing, Urgency: "today", Title: "t", Alerts: []notify.Alert{{Title: "t", Seconds: seconds, Runbook: "-\tstep"}}}
		if got := body(t, m); got != "Severity: warning\n\nDuration: "+want+"\n\n-\tstep" {
			t.Errorf("%d: %q", seconds, got)
		}
	}
}
