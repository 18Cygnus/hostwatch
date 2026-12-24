package notify_test

import (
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
