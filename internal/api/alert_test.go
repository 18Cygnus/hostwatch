package api

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type watched struct {
	*ruleWorld
	reporting []string
}

func newWatched(t *testing.T, rules ...string) *watched {
	t.Helper()
	w := &watched{ruleWorld: newRuleWorld(t)}
	w.exec(t, "UPDATE alert_rules SET enabled = 0")
	for _, id := range rules {
		w.exec(t, "UPDATE alert_rules SET enabled = 1 WHERE id = ?", id)
	}
	w.agents.Alerts = w.engine
	return w
}

func (w *watched) report(t *testing.T, id string) {
	t.Helper()
	if err := w.push(t, id); err != nil {
		t.Fatal(err)
	}
}

func (w *watched) watch(t *testing.T, d time.Duration) {
	t.Helper()
	for range d / (15 * time.Second) {
		w.clock.Advance(15 * time.Second)
		for _, id := range w.reporting {
			w.report(t, id)
		}
		w.evaluate(t)
	}
}

func (w *watched) evaluate(t *testing.T) {
	t.Helper()
	if err := w.engine.Evaluate(t.Context(), true); err != nil {
		t.Fatal(err)
	}
}

func (w *watched) incidentRows(t *testing.T) []string {
	t.Helper()
	return w.strings(t, `SELECT rule_kind || ' ' || status || ' ' || coalesce(resolve_reason, '-') || ' ' || coalesce(manual_latch, 0)
		FROM incidents ORDER BY rowid`)
}

func (w *watched) expect(t *testing.T, when string, rows ...string) {
	t.Helper()
	if got := w.incidentRows(t); !slices.Equal(got, rows) {
		t.Errorf("%s: %q, want %q", when, got, rows)
	}
}

func (w *watched) app(t *testing.T) string {
	t.Helper()
	id := w.enroll(t, w.invite(t, ""), "app").HostID
	w.reporting = []string{id}
	w.watch(t, 2*time.Minute)
	return id
}

func TestFR_HOST_06_2_4_L2_APausedAndResumedHostWaitsTheFullTimeAgain(t *testing.T) {
	w := newWatched(t, ruleOffline)
	id := w.app(t)
	w.reporting = nil
	w.watch(t, 150*time.Second)
	w.patch(t, id, `{"paused":true}`, 200)
	w.patch(t, id, `{"paused":false}`, 200)
	w.watch(t, 150*time.Second)
	w.expect(t, "a pause and a resume between two evaluations")
	w.published()
	w.watch(t, 45*time.Second)
	w.expect(t, "a full threshold after the resume", "host_offline open - 0")
	w.published()
	w.patch(t, id, `{"paused":true}`, 200)
	events := w.published()
	if len(events) != 1 || !strings.HasPrefix(events[0], "incident.changed") || !strings.Contains(events[0], `"change":"resolved"`) {
		t.Error(events)
	}
	w.watch(t, 10*time.Minute)
	w.expect(t, "while paused", "host_offline resolved host_paused 0")
}

func TestFR_ALERT_16_L2_SwitchingARuleOffAndOnBetweenEvaluationsStartsItsWindowAgain(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, w *watched){
		"off and on": func(t *testing.T, w *watched) {
			w.patchRule(t, ruleCPU, `{"enabled":false}`, 200)
			w.patchRule(t, ruleCPU, `{"enabled":true}`, 200)
		},
		"another metric and back": func(t *testing.T, w *watched) {
			w.patchRule(t, ruleCPU, `{"params":{"metric":"disk","operator":"above","threshold":10,"clear_threshold":5}}`, 200)
			w.patchRule(t, ruleCPU, `{"params":{"metric":"cpu","operator":"above","threshold":10,"clear_threshold":5}}`, 200)
		},
		"another scope and back": func(t *testing.T, w *watched) {
			host := w.enroll(t, w.invite(t, ""), "other").HostID
			w.patchRule(t, ruleCPU, `{"scope":{"type":"host","id":"`+host+`"}}`, 200)
			w.patchRule(t, ruleCPU, `{"scope":{"type":"all","id":null}}`, 200)
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWatched(t, ruleCPU)
			w.exec(t, `UPDATE alert_rules SET params_json = '{"metric":"cpu","op":"gt","threshold":10,"clear":5,"recover_for_seconds":0}', for_seconds = 300 WHERE id = ?`, ruleCPU)
			w.app(t)
			w.watch(t, 2*time.Minute)
			change(t, w)
			w.watch(t, 4*time.Minute+45*time.Second)
			w.expect(t, "less than the window after the change")
			w.watch(t, 30*time.Second)
			w.expect(t, "the window after the change", "metric_threshold open - 0")
		})
	}
}

func TestFR_HOST_07_3_L2_DeletingAHostClosesItsOwnIncidentsAndLeavesThoseOfItsChecks(t *testing.T) {
	w := newWatched(t, ruleDisk, ruleCheck)
	w.exec(t, `UPDATE alert_rules SET params_json = '{"metric":"disk","op":"gt","threshold":10,"clear":5,"recover_for_seconds":0}', for_seconds = 0 WHERE id = ?`, ruleDisk)
	id := w.app(t)
	w.exec(t, "INSERT INTO checks (id, name, type, target, host_id) VALUES ('chk_00000000000000000000000001', 'web', 'icmp', 'example.test', ?)", id)
	if err := w.db.Metrics.Writer.Do(t.Context(), failing(5)); err != nil {
		t.Fatal(err)
	}
	w.watch(t, 30*time.Second)
	if err := w.db.Metrics.Writer.Do(t.Context(), failing(8)); err != nil {
		t.Fatal(err)
	}
	w.watch(t, 30*time.Second)
	w.expect(t, "before", "metric_threshold open - 0", "metric_threshold open - 0", "check_failing open - 0")
	w.published()
	w.reporting = nil
	w.send(t, "DELETE", "/api/v1/hosts/{host_id}", "/api/v1/hosts/"+id, "", 204)
	w.watch(t, time.Minute)
	w.expect(t, "after", "metric_threshold resolved host_deleted 0", "metric_threshold resolved host_deleted 0", "check_failing open - 0")
	if events := w.published(); len(events) == 0 || !strings.HasPrefix(events[0], "incident.changed") {
		t.Error(events)
	}
	if n := w.metricRows(t, id); n != 0 {
		t.Error("rows of the deleted host are left", n)
	}
}

func TestFR_ALERT_04_L2_10_TheRuleListShowsPendingAndNoDataAsTheStreamSaidIt(t *testing.T) {
	w := newWatched(t, ruleCPU)
	w.exec(t, `UPDATE alert_rules SET params_json = '{"metric":"cpu","op":"gt","threshold":10,"clear":5,"recover_for_seconds":0}', for_seconds = 300 WHERE id = ?`, ruleCPU)
	w.app(t)
	said := func(state string) bool {
		return slices.Contains(w.published(), `rule.state_changed {"rule_id":"`+ruleCPU+`","state":"`+state+`"}`)
	}
	if got := w.rule(t, ruleCPU).Status; got.State != "pending" || got.Health != "ok" || !said("pending") {
		t.Error(asText(got))
	}
	if got := w.list(t, "state=pending"); len(got.Items) != 1 || got.Items[0].ID != ruleCPU {
		t.Error("the pending filter", ruleNames(got.Items))
	}
	w.watch(t, 5*time.Minute)
	if got := w.rule(t, ruleCPU).Status; got.State != "firing" || len(got.Firing) != 1 || !said("firing") {
		t.Error(asText(got))
	}
	w.reporting = nil
	w.watch(t, 2*time.Minute)
	if got := w.rule(t, ruleCPU).Status; got.State != "firing" || got.Health != "no_data" || !said("firing") {
		t.Error(asText(got))
	}
	w.patchRule(t, ruleCPU, `{"enabled":false}`, 200)
	if got := w.rule(t, ruleCPU).Status; got.State != "off" || got.Health != "ok" {
		t.Error(asText(got))
	}
}

func failing(failures int) func(*sqlitex.Tx) error {
	return func(tx *sqlitex.Tx) error {
		_, err := tx.Exec(`INSERT INTO check_state (check_id, state_since, consecutive_failures, last_result_at) VALUES ('chk_00000000000000000000000001', 0, ?1, 1)
			ON CONFLICT (check_id) DO UPDATE SET consecutive_failures = ?1`, failures)
		return err
	}
}

func TestFR_ALERT_04_L2_10_APatchThatEndsAPendingRuleSaysOkAtOnce(t *testing.T) {
	w := newWatched(t, ruleCPU)
	w.exec(t, `UPDATE alert_rules SET params_json = '{"metric":"cpu","op":"gt","threshold":10,"clear":5,"recover_for_seconds":0}', for_seconds = 300 WHERE id = ?`, ruleCPU)
	w.app(t)
	w.watch(t, time.Minute)
	w.published()
	got := w.patchRule(t, ruleCPU, `{"params":{"metric":"disk","operator":"above","threshold":99,"clear_threshold":98}}`, 200)
	if events := w.published(); got.Status.State != "ok" || len(events) != 1 || events[0] != `rule.state_changed {"rule_id":"`+ruleCPU+`","state":"ok"}` {
		t.Error(got.Status.State, events)
	}
}

func TestFR_ALERT_04_L2_10_AnAdminChangeThatEndsOrSwitchesOffAlertsIsOnTheStream(t *testing.T) {
	w := newWatched(t, ruleDisk)
	w.exec(t, `UPDATE alert_rules SET params_json = '{"metric":"disk","op":"gt","threshold":10,"clear":5,"recover_for_seconds":0}', for_seconds = 0 WHERE id = ?`, ruleDisk)
	id := w.app(t)
	w.channel(t, "a", `["wake"]`)
	scoped := w.createRule(t, `{"name":"mine","kind":"host_offline","scope":{"type":"host","id":"`+id+`"}}`).ID
	w.watch(t, time.Minute)
	said := func(rule, state string) bool {
		return slices.Contains(w.published(), `rule.state_changed {"rule_id":"`+rule+`","state":"`+state+`"}`)
	}
	w.patch(t, id, `{"paused":true}`, 200)
	w.watch(t, 30*time.Second)
	if !said(ruleDisk, "ok") {
		t.Error("the pause left the rule firing on the stream")
	}
	w.reporting = nil
	w.send(t, "DELETE", "/api/v1/hosts/{host_id}", "/api/v1/hosts/"+id, "", 204)
	w.watch(t, 30*time.Second)
	if !said(scoped, "off") {
		t.Error("the rule of the deleted host was not said to be off")
	}
}
