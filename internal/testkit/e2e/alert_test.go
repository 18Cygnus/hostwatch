package e2e

import (
	"context"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/agent/run"
)

func TestFR_ALERT_04_L2_03_AHostThatStopsReportingIsFiringWithinThreeMinutesAndAQuarter(t *testing.T) {
	w := newWorld(t)
	w.start()
	b := w.admin()
	live := b.stream()
	secret := b.want(201, "POST", "/api/v1/enrollment-tokens", `{"ttl_seconds":3600,"auto_ping":false}`).text("secret")
	a := w.agent("app", secret)
	if err := run.Enroll(context.Background(), a.options, false); err != nil {
		t.Fatal(err)
	}
	a.start()
	a.reports(time.Minute)
	w.pass(5 * time.Minute)
	const offline = "/api/v1/alert-rules/rul_01JFSEED000000000000000001"
	state := func() string { return b.want(200, "GET", offline, "").text("status", "state") }
	changes := func() (out []string) {
		for _, e := range live.events("incident.changed") {
			if change := e["change"].(string); change != "updated" {
				out = append(out, change)
			}
		}
		return out
	}
	if got := state(); got != "ok" {
		t.Fatal("a reporting host:", got)
	}
	a.stop()
	w.pass(150 * time.Second)
	if got := state(); got != "ok" {
		t.Fatal("under the threshold:", got)
	}
	w.pass(45 * time.Second)
	w.sync()
	if got := state(); got != "firing" {
		t.Fatal("three and a quarter minutes after the last report:", got)
	}
	w.eventually("the stream says it opened", func() bool { got := changes(); return len(got) == 1 && got[0] == "opened" })
	a.start()
	a.reports(time.Minute)
	w.pass(time.Minute)
	w.sync()
	if got := state(); got != "ok" {
		t.Fatal("after it came back:", got)
	}
	w.eventually("the stream says it resolved", func() bool { got := changes(); return len(got) == 2 && got[1] == "resolved" })
}
