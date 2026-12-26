package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/alert"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/proto"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type incidentBody struct {
	ID   string `json:"id"`
	Rule struct {
		ID   *string `json:"id"`
		Name string  `json:"name"`
		Kind string  `json:"kind"`
	} `json:"rule"`
	Urgency     string  `json:"urgency"`
	Severity    string  `json:"severity"`
	Status      string  `json:"status"`
	SubjectType string  `json:"subject_type"`
	Host        *ref    `json:"host"`
	Check       *ref    `json:"check"`
	Title       string  `json:"title"`
	Note        *string `json:"note"`
	OpenedAt    string  `json:"opened_at"`
	ReopenedAt  *string `json:"reopened_at"`
	AckedAt     *string `json:"acked_at"`
	AckedBy     *struct {
		ID          string `json:"id"`
		DisplayName string `json:"display_name"`
	} `json:"acked_by"`
	ResolvedAt *string `json:"resolved_at"`
	ResolvedBy *struct {
		DisplayName string `json:"display_name"`
	} `json:"resolved_by"`
	ResolveReason   *string `json:"resolve_reason"`
	MutedUntil      *string `json:"muted_until"`
	SuppressedCount int     `json:"suppressed_count"`
	ReopenedCount   int     `json:"reopened_count"`
}

type ref struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type incidentPage struct {
	Items      []incidentBody `json:"items"`
	NextCursor *string        `json:"next_cursor"`
}

type detailBody struct {
	Incident     incidentBody `json:"incident"`
	Runbook      string       `json:"runbook"`
	RunbookSteps []string     `json:"runbook_steps"`
	CheckedSteps []int        `json:"checked_steps"`
	Timeline     []struct {
		Type       string               `json:"type"`
		Text       string               `json:"text"`
		Hot        bool                 `json:"hot"`
		Actor      *struct{ ID string } `json:"actor"`
		ActorLabel *string              `json:"actor_label"`
		Channel    *ref                 `json:"channel"`
		Meta       map[string]any       `json:"meta"`
	} `json:"timeline"`
	TimelineTruncated bool `json:"timeline_truncated"`
	Suppressed        []struct {
		RuleID   string `json:"rule_id"`
		RuleName string `json:"rule_name"`
		Host     ref    `json:"host"`
		Check    *ref   `json:"check"`
		Reason   string `json:"reason"`
	} `json:"suppressed"`
	Chart *struct {
		MetricLabel *string    `json:"metric_label"`
		Note        *string    `json:"note"`
		Threshold   *float64   `json:"threshold"`
		BreachedAt  *string    `json:"breached_at"`
		From        string     `json:"from"`
		To          string     `json:"to"`
		StepSeconds int        `json:"step_seconds"`
		Buckets     []string   `json:"buckets"`
		Values      []*float64 `json:"values"`
	} `json:"chart"`
}

const incidentPath = "/api/v1/incidents/{incident_id}"

func (w *watched) act(t *testing.T, id, action, body string, as cred) *httptest.ResponseRecorder {
	t.Helper()
	w.clock.Advance(time.Second)
	return w.call(t, incidentPath+"/"+action, request{method: "POST", url: "/api/v1/incidents/" + id + "/" + action, body: body, as: as})
}

func (w *watched) done(t *testing.T, id, action string, status int, problem string) (out incidentBody) {
	t.Helper()
	rec := w.act(t, id, action, `{}`, w.admin)
	if rec.Code != status || code(rec) != problem {
		t.Fatalf("%s %s: got %d %s, want %d %s", action, id, rec.Code, rec.Body, status, problem)
	}
	if status == 200 {
		out = into[incidentBody](t, rec, 200)
	}
	return out
}

type problem struct {
	Code       string `json:"code"`
	Detail     string `json:"detail"`
	IncidentID string `json:"incident_id"`
}

func (w *watched) unjudged(t *testing.T, id, why string) {
	t.Helper()
	rec := w.act(t, id, "reopen", `{}`, w.admin)
	if got := into[problem](t, rec, 409); got.Code != "subject_not_evaluated" || got.Detail != why || got.IncidentID != "" {
		t.Error(rec.Body, "want", why)
	}
}

func (w *watched) detail(t *testing.T, id string) detailBody {
	t.Helper()
	return into[detailBody](t, w.get(t, incidentPath, "/api/v1/incidents/"+id, w.viewer), 200)
}

func (w *watched) incidents(t *testing.T, query string) incidentPage {
	t.Helper()
	return into[incidentPage](t, w.get(t, "/api/v1/incidents", "/api/v1/incidents?"+query, w.viewer), 200)
}

func (w *watched) counts(t *testing.T, query string) string {
	t.Helper()
	got := into[struct{ Open, Ack, Resolved int }](t, w.get(t, "/api/v1/incidents/summary", "/api/v1/incidents/summary?"+query, w.viewer), 200)
	return fmt.Sprint(got.Open, got.Ack, got.Resolved)
}

func (w *watched) events(t *testing.T) []string {
	t.Helper()
	return w.strings(t, "SELECT type || ' ' || hot || ' ' || coalesce(actor_label, '-') || ' ' || text FROM incident_events ORDER BY rowid")
}

func (w *watched) audits(t *testing.T) []string {
	t.Helper()
	out := w.strings(t, `SELECT action || ' ' || actor_label || ' ' || target_type || ' ' || meta_json FROM audit_events
		WHERE action GLOB 'incident.*' ORDER BY rowid`)
	w.exec(t, "DELETE FROM audit_events")
	return out
}

func (w *watched) diskHost(t *testing.T) (w2 *watched, host, incident string) {
	t.Helper()
	w.exec(t, `UPDATE alert_rules SET params_json = '{"metric":"disk","op":"gt","threshold":40,"clear":5,"recover_for_seconds":0}', for_seconds = 0 WHERE id = ?`, ruleDisk)
	host = w.app(t)
	ids := w.strings(t, "SELECT id FROM incidents WHERE rule_id = 'rul_01JFSEED000000000000000004'")
	if len(ids) != 1 {
		t.Fatal("no disk incident", ids)
	}
	return w, host, ids[0]
}

func (w *watched) used(t *testing.T, id string, pct int64) {
	t.Helper()
	w.clock.Advance(15 * time.Second)
	if err := w.push(t, id, disk(pct)); err != nil {
		t.Fatal(err)
	}
	w.evaluate(t)
}

func TestFR_INC_02_1_2_L3_01_EveryTransitionAnswersWithItsEventAuditAndStream(t *testing.T) {
	w, host, id := newWatched(t, ruleDisk).diskHost(t)
	token := w.tokenFor(t, w.admin, "write")
	changed := func(change, status string) string {
		return `incident.changed {"incident_id":"` + id + `","change":"` + change + `","status":"` + status + `","severity":"warn","host_id":"` + host + `","check_id":null}`
	}
	set := func(status string) {
		t.Helper()
		w.exec(t, "DELETE FROM incident_events")
		w.exec(t, "DELETE FROM audit_events")
		switch status {
		case "open":
			w.exec(t, `UPDATE incidents SET status = 'open', acked_at = NULL, acked_by = NULL, resolved_at = NULL, resolved_by = NULL,
				resolve_reason = NULL, manual_latch = 0 WHERE id = ?`, id)
		case "ack":
			w.exec(t, `UPDATE incidents SET status = 'ack', acked_at = 5, resolved_at = NULL, resolve_reason = NULL, manual_latch = 0 WHERE id = ?`, id)
		case "resolved":
			w.exec(t, `UPDATE incidents SET status = 'resolved', resolved_at = 7, resolve_reason = 'recovered', manual_latch = 0 WHERE id = ?`, id)
		}
		w.published()
	}
	for _, c := range []struct {
		from, action string
		status       int
		problem, to  string
		event, audit string
		stream       string
	}{
		{"open", "acknowledge", 200, "", "ack", "acknowledged 1 admin Acknowledged by admin", "incident.acknowledge", "acknowledged"},
		{"ack", "acknowledge", 200, "", "ack", "", "", ""},
		{"resolved", "acknowledge", 409, "invalid_transition", "resolved", "", "", ""},
		{"open", "resolve", 200, "", "resolved", "resolved 1 admin Resolved by admin", "incident.resolve", "resolved"},
		{"ack", "resolve", 200, "", "resolved", "resolved 1 admin Resolved by admin", "incident.resolve", "resolved"},
		{"resolved", "resolve", 409, "invalid_transition", "resolved", "", "", ""},
		{"open", "reopen", 409, "invalid_transition", "open", "", "", ""},
		{"ack", "reopen", 409, "invalid_transition", "ack", "", "", ""},
		{"resolved", "reopen", 200, "", "open", "reopened 1 admin Reopened by admin", "incident.reopen", "reopened"},
	} {
		name := c.from + " " + c.action
		set(c.from)
		for _, as := range []cred{w.viewer, w.tokenFor(t, w.admin, "read")} {
			if rec := w.act(t, id, c.action, `{}`, as); rec.Code != 403 {
				t.Error(name, as.name, rec.Code, rec.Body)
			}
		}
		if events, stream := w.events(t), w.published(); len(events) != 0 || len(stream) != 0 {
			t.Error(name, "a refused caller changed something", events, stream)
		}
		w.exec(t, "DELETE FROM audit_events")
		got := w.done(t, id, c.action, c.status, c.problem)
		if c.status == 200 && got.Status != c.to {
			t.Error(name, "answered", got.Status)
		}
		if now := w.strings(t, "SELECT status FROM incidents WHERE id = '"+id+"'")[0]; now != c.to {
			t.Error(name, "stored", now)
		}
		var events, audits, stream []string
		if c.event != "" {
			events = []string{c.event}
			audits = []string{c.audit + " ada@example.test incident {}"}
			stream = []string{changed(c.stream, c.to)}
		}
		if got := w.events(t); !slices.Equal(got, events) {
			t.Error(name, "events", got)
		}
		if got := w.audits(t); !slices.Equal(got, audits) {
			t.Error(name, "audit", got)
		}
		if got := w.published(); !slices.Equal(got, stream) {
			t.Error(name, "stream", got)
		}
	}
	set("open")
	rec := w.act(t, id, "acknowledge", `{"note":"  on it\nnow  "}`, token)
	if got := into[incidentBody](t, rec, 200); got.AckedBy == nil || got.AckedBy.DisplayName != "admin" || got.AckedAt == nil {
		t.Error(rec.Body)
	}
	events := w.events(t)
	if len(events) != 1 || !strings.HasPrefix(events[0], "acknowledged 1 token:hwt_") || !strings.HasSuffix(events[0], ": on it now") {
		t.Error("a token is named in the timeline, with the note on one line", events)
	}
}

func TestFR_INC_02_L3_01_TheRuleStateOnTheStreamFollowsAnAdminAction(t *testing.T) {
	w, host, id := newWatched(t, ruleDisk).diskHost(t)
	said := func(state string) bool {
		w.used(t, host, 75)
		return slices.Contains(w.published(), `rule.state_changed {"rule_id":"`+ruleDisk+`","state":"`+state+`"}`)
	}
	w.used(t, host, 75)
	w.published()
	w.done(t, id, "resolve", 200, "")
	if !said("ok") {
		t.Error("the rule of a resolved incident still fires on the stream")
	}
	w.done(t, id, "reopen", 200, "")
	if !said("firing") {
		t.Error("the rule of a reopened incident is not said to fire")
	}
	var lines []string
	if err := w.db.Metrics.Reader.Do(t.Context(), func(tx *sqlitex.Tx) error {
		rows, err := tx.Query("SELECT kind || ' ' || level || ' ' || text FROM hub_events WHERE incident_id = ? ORDER BY id", id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				return err
			}
			lines = append(lines, line)
		}
		return rows.Err()
	}); err != nil {
		t.Fatal(err)
	}
	title := w.strings(t, "SELECT title FROM incidents")[0]
	want := []string{"incident_opened warn " + title, "incident_resolved ok Resolved: " + title, "incident_opened warn Reopened: " + title}
	if !slices.Equal(lines, want) {
		t.Error(lines)
	}
}

func TestFR_ALERT_04_FR_INC_02_L3_01_TheRuleStateFollowsAnAdminActionWithoutWaitingForATick(t *testing.T) {
	w, _, id := newWatched(t, ruleDisk).diskHost(t)
	timers := ticked{w.clock, make(chan struct{}, 4)}
	w.replaceEngine(timers)
	ctx, stop := context.WithCancel(t.Context())
	var running sync.WaitGroup
	running.Go(func() { w.engine.Run(ctx) })
	defer running.Wait()
	defer stop()
	<-timers.ticks
	for _, c := range []struct{ action, state string }{{"resolve", "ok"}, {"reopen", "firing"}} {
		w.published()
		w.done(t, id, c.action, 200, "")
		want := `rule.state_changed {"rule_id":"` + ruleDisk + `","state":"` + c.state + `"}`
		var heard []string
		for end := time.Now().Add(5 * time.Second); !slices.Contains(heard, want); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal(c.action, "the stream still waits for the next tick", heard)
			}
			heard = append(heard, w.published()...)
		}
	}
}

func TestFR_INC_02_L3_01_RefusedActionBodiesChangeNothing(t *testing.T) {
	w, _, id := newWatched(t, ruleDisk).diskHost(t)
	before := w.events(t)
	for body, want := range map[string]string{
		"":                 "400 bad_request",
		"null":             "400 bad_request",
		"[]":               "400 bad_request",
		`{"status":"ack"}`: "400 bad_request",
		`{"note":1}`:       "400 bad_request",
		`{"note":"` + strings.Repeat("é", 501) + `"}`: "422 validation_failed",
		`{"note":"a\u0000b"}`:                         "422 validation_failed",
	} {
		for _, action := range []string{"acknowledge", "resolve", "reopen"} {
			rec := w.act(t, id, action, body, w.admin)
			if got := fmt.Sprint(rec.Code, " ", code(rec)); got != want {
				t.Error(action, body, got, rec.Body)
			}
		}
	}
	for _, missing := range []string{"inc_00000000000000000000000000", "nonsense"} {
		for _, action := range []string{"acknowledge", "resolve", "reopen"} {
			if rec := w.act(t, missing, action, `{}`, w.admin); rec.Code != 404 {
				t.Error(action, missing, rec.Code, rec.Body)
			}
		}
		if rec := w.get(t, incidentPath, "/api/v1/incidents/"+missing, w.viewer); rec.Code != 404 {
			t.Error("get", missing, rec.Code, rec.Body)
		}
	}
	if after := w.events(t); !slices.Equal(before, after) {
		t.Error(after)
	}
	w.exec(t, "UPDATE alert_rules SET enabled = 0")
	w.done(t, id, "reopen", 409, "invalid_transition")
	for _, body := range []string{`{"note":null}`, `{"note":"` + strings.Repeat("é", 500) + `"}`} {
		w.exec(t, "UPDATE incidents SET status = 'open', acked_at = NULL")
		if rec := w.act(t, id, "acknowledge", body, w.admin); rec.Code != 200 {
			t.Error(rec.Code, rec.Body)
		}
	}
}

func TestFR_AUTH_07_L3_01_SessionRevokedWhileTheBodyIsSentChangesNoIncident(t *testing.T) {
	w, _, id := newWatched(t, ruleDisk).diskHost(t)
	used, err := w.auth.Session(t.Context(), w.admin.cookie)
	if err != nil {
		t.Fatal(err)
	}
	before := w.strings(t, "SELECT status || runbook_checked_json FROM incidents")
	w.exec(t, "UPDATE incidents SET runbook_snapshot = '- a'")
	for _, attack := range []struct{ method, url, body string }{
		{"POST", "/api/v1/incidents/" + id + "/acknowledge", `{}`},
		{"POST", "/api/v1/incidents/" + id + "/resolve", `{}`},
		{"PUT", "/api/v1/incidents/" + id + "/runbook/0", `{"checked":true}`},
	} {
		w.exec(t, "UPDATE sessions SET revoked_at = NULL, revoked_reason = NULL")
		body := &whileReading{strings.NewReader(attack.body), func() {
			w.exec(t, "UPDATE sessions SET revoked_at = 1, revoked_reason = 'admin' WHERE id = ?", used.Session.ID)
		}}
		req := httptest.NewRequest(attack.method, attack.url, body)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", hubURL)
		req.Header.Set("X-CSRF-Token", w.admin.csrf)
		req.AddCookie(&http.Cookie{Name: "hw_session", Value: w.admin.cookie})
		w.clock.Advance(time.Second)
		rec := httptest.NewRecorder()
		w.handler.ServeHTTP(rec, req)
		if rec.Code != 401 || code(rec) != "unauthenticated" || !slices.Equal(before, w.strings(t, "SELECT status || runbook_checked_json FROM incidents")) {
			t.Error(attack.method, attack.url, rec.Code, rec.Body)
		}
	}
}

func TestFR_INC_02_3_L3_04_AManualResolveHoldsThroughRestartsAndValuesBetweenTheThresholds(t *testing.T) {
	w, host, id := newWatched(t, ruleDisk).diskHost(t)
	w.exec(t, `UPDATE alert_rules SET params_json = '{"metric":"disk","op":"gt","threshold":50,"clear":20,"recover_for_seconds":0}' WHERE id = ?`, ruleDisk)
	got := w.done(t, id, "resolve", 200, "")
	if got.Status != "resolved" || *got.ResolveReason != "manual" || got.ResolvedBy.DisplayName != "admin" || got.ResolvedAt == nil {
		t.Error(asText(got))
	}
	quiet := func(when string) {
		t.Helper()
		w.expect(t, when, "metric_threshold resolved manual 1")
	}
	for range 20 {
		w.used(t, host, 80)
	}
	quiet("still breaching")
	w.restart(t)
	for _, pct := range []int64{30, 80, 30, 80} {
		for range 10 {
			w.used(t, host, pct)
		}
	}
	quiet("between the thresholds after a restart")
	w.used(t, host, 10)
	w.expect(t, "one safe evaluation", "metric_threshold resolved manual 0")
	w.used(t, host, 80)
	w.expect(t, "breaching again", "metric_threshold resolved manual 0", "metric_threshold open - 0")
}

func TestFR_INC_02_L3_05_ReopenAfterTheConditionClearedClosesAtTheNextEvaluation(t *testing.T) {
	w, host, id := newWatched(t, ruleDisk).diskHost(t)
	w.used(t, host, 1)
	w.expect(t, "recovered", "metric_threshold resolved recovered 0")
	got := w.done(t, id, "reopen", 200, "")
	if got.Status != "open" || got.ResolvedAt != nil || got.ResolveReason != nil || got.ResolvedBy != nil || got.ReopenedCount != 1 {
		t.Error(asText(got))
	}
	w.used(t, host, 1)
	w.expect(t, "the next evaluation", "metric_threshold resolved recovered 0")
	if got := w.strings(t, "SELECT type FROM incident_events ORDER BY rowid"); !slices.Equal(got, []string{"opened", "recovered", "reopened", "recovered"}) {
		t.Error(got)
	}
}

func TestFR_INC_02_FR_INC_05_L3_05_AnEpisodeAfterAReopenIsCountedFromTheLastReopen(t *testing.T) {
	w, host, id := newWatched(t, ruleDisk).diskHost(t)
	opened := w.detail(t, id).Incident.OpenedAt
	w.done(t, id, "resolve", 200, "")
	for _, pause := range []time.Duration{90 * 24 * time.Hour, 48 * time.Hour} {
		w.clock.Advance(pause)
		w.evaluate(t)
		w.admin, w.viewer = w.sessionFor(t, "ada@example.test", "admin"), w.sessionFor(t, "eve@example.test", "viewer")
		w.done(t, id, "reopen", 200, "")
		reopened := w.clock.Now().UTC().Truncate(time.Second)
		w.used(t, host, 1)
		got := w.detail(t, id)
		if got.Incident.Status != "resolved" || got.Timeline[0].Text != "Recovered. The alert was open for 15s" {
			t.Error(pause, got.Incident.Status, got.Timeline[0].Text)
		}
		if got.Incident.OpenedAt != opened {
			t.Error("the incident is still shown as opened when it first opened", got.Incident.OpenedAt, opened)
		}
		chart := got.Chart
		if chart == nil || chart.BreachedAt == nil || *chart.BreachedAt != reopened.Format(time.RFC3339) {
			t.Fatal(pause, "the chart is around the reopen", asText(chart), reopened)
		}
		to, err := time.Parse(time.RFC3339, chart.To)
		if err != nil || to.Before(reopened) || to.Sub(reopened) > time.Hour+5*time.Minute {
			t.Error(pause, chart.To, reopened, err)
		}
	}
}

func TestFR_INC_02_FR_INC_07_L3_05_AnIncidentSaysWhenItWasLastReopened(t *testing.T) {
	w, host, id := newWatched(t, ruleDisk).diskHost(t)
	w.used(t, host, 1)
	everywhere := func(want string, answer incidentBody) {
		t.Helper()
		said := func(at *string) string {
			if at == nil {
				return ""
			}
			return *at
		}
		detail := w.detail(t, id).Incident
		for where, got := range map[string]*string{"answer": answer.ReopenedAt, "list": w.incidents(t, "").Items[0].ReopenedAt, "detail": detail.ReopenedAt} {
			if said(got) != want {
				t.Error(where, "reopened_at", said(got), "want", want)
			}
		}
		if detail.OpenedAt >= want && want != "" {
			t.Error("the opening time stays", detail.OpenedAt, want)
		}
	}
	everywhere("", w.incidents(t, "").Items[0])
	for range 2 {
		w.clock.Advance(time.Hour)
		answer := w.done(t, id, "reopen", 200, "")
		reopened := w.clock.Now().UTC().Format("2006-01-02T15:04:05Z")
		everywhere(reopened, answer)
		everywhere(reopened, w.done(t, id, "acknowledge", 200, ""))
		everywhere(reopened, w.done(t, id, "resolve", 200, ""))
	}
}

func TestFR_INC_02_L3_05_ReopenPreparesRemindersAndSendsNoFiringMessage(t *testing.T) {
	w, _, id := newWatched(t, ruleDisk).diskHost(t)
	columns := func() string {
		return w.strings(t, `SELECT coalesce(next_repeat_at, 0) || ' ' || coalesce(acked_at, 0) || ' ' || coalesce(acked_by, '') || ' ' ||
			coalesce(held_since, 0) || ' ' || notify_count || ' ' || manual_latch FROM incidents`)[0]
	}
	outbox := func() (n int) {
		if err := w.db.Metrics.Reader.Do(t.Context(), func(tx *sqlitex.Tx) error {
			return tx.QueryRow("SELECT count(*) FROM notification_outbox").Scan(&n)
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for _, c := range []struct {
		urgency string
		every   int
		due     bool
	}{{"today", 3600, true}, {"wake", 0, false}, {"log", 3600, false}, {"wake", 60, true}} {
		w.exec(t, "UPDATE alert_rules SET remind_every_seconds = ?", c.every)
		w.exec(t, "UPDATE incidents SET urgency = ?1, severity = iif(?1 = 'wake', 'crit', 'warn')", c.urgency)
		w.exec(t, "UPDATE incidents SET status = 'open', resolved_at = NULL, resolve_reason = NULL, next_repeat_at = 99, held_since = 99, notify_count = 3")
		w.done(t, id, "acknowledge", 200, "")
		if got := columns(); !strings.HasPrefix(got, "0 ") || !strings.HasSuffix(got, " 0 3 0") {
			t.Error("acknowledged", got)
		}
		w.exec(t, "UPDATE incidents SET next_repeat_at = 99, held_since = 99")
		w.done(t, id, "resolve", 200, "")
		if got := columns(); !strings.HasPrefix(got, "0 ") || !strings.HasSuffix(got, " 0 3 1") {
			t.Error("resolved", got)
		}
		w.exec(t, "UPDATE incidents SET next_repeat_at = 99, held_since = 99")
		w.done(t, id, "reopen", 200, "")
		due := int64(0)
		if c.due {
			due = w.clock.Now().Unix() + int64(max(c.every, 300))
		}
		if got := columns(); got != fmt.Sprint(due, " 0  0 3 0") {
			t.Error(c.urgency, c.every, "reopened", got, due)
		}
	}
	if n := outbox(); n != 0 {
		t.Error("messages queued", n)
	}
}

func TestFR_INC_02_5_L3_05_ReopenOfAPairThatIsNotJudgedIsRefused(t *testing.T) {
	check := "chk_00000000000000000000000001"
	causes := map[string]string{
		"rule off":                    "The alert rule is switched off.",
		"rule deleted":                "The alert rule was deleted.",
		"rule broken":                 "The alert rule is broken and is not evaluated.",
		"another metric":              "The alert rule now watches another metric.",
		"another scope":               "The host is outside the scope of the alert rule.",
		"host moved out of the group": "The host is outside the scope of the alert rule.",
		"host paused":                 "The host is paused.",
		"host deleted":                "The host was deleted.",
	}
	for name, change := range map[string]func(t *testing.T, w *watched, host string){
		"rule off": func(t *testing.T, w *watched, _ string) { w.patchRule(t, ruleDisk, `{"enabled":false}`, 200) },
		"rule deleted": func(t *testing.T, w *watched, _ string) {
			w.send(t, "DELETE", "/api/v1/alert-rules/{rule_id}", "/api/v1/alert-rules/"+ruleDisk, "", 204)
		},
		"rule broken": func(t *testing.T, w *watched, _ string) { w.exec(t, `UPDATE alert_rules SET params_json = '{}'`) },
		"another metric": func(t *testing.T, w *watched, _ string) {
			w.patchRule(t, ruleDisk, `{"params":{"metric":"cpu","operator":"above","threshold":10,"clear_threshold":5}}`, 200)
		},
		"another scope": func(t *testing.T, w *watched, _ string) {
			other := w.enroll(t, w.invite(t, ""), "other").HostID
			w.patchRule(t, ruleDisk, `{"scope":{"type":"host","id":"`+other+`"}}`, 200)
		},
		"host moved out of the group": func(t *testing.T, w *watched, host string) {
			group := w.group(t, "prod").ID
			w.patch(t, host, `{"group_id":"`+group+`"}`, 200)
			w.patchRule(t, ruleDisk, `{"scope":{"type":"group","id":"`+group+`"}}`, 200)
			w.patch(t, host, `{"group_id":"`+storeconfig.Ungrouped+`"}`, 200)
		},
		"host paused": func(t *testing.T, w *watched, host string) { w.patch(t, host, `{"paused":true}`, 200) },
		"host deleted": func(t *testing.T, w *watched, host string) {
			w.send(t, "DELETE", "/api/v1/hosts/{host_id}", "/api/v1/hosts/"+host, "", 204)
		},
	} {
		t.Run(name, func(t *testing.T) {
			w, host, id := newWatched(t, ruleDisk).diskHost(t)
			w.done(t, id, "resolve", 200, "")
			change(t, w, host)
			w.published()
			before := w.events(t)
			w.unjudged(t, id, causes[name])
			if after := w.events(t); !slices.Equal(before, after) || len(w.published()) != 0 {
				t.Error("a refused reopen left a trace", after)
			}
		})
	}
	for name, c := range map[string]struct {
		rule, change, why string
	}{
		"check":                {ruleCheck, "SELECT 1", ""},
		"check paused":         {ruleCheck, "UPDATE checks SET paused_at = 1", "The check is paused."},
		"check deleted":        {ruleCheck, "DELETE FROM checks", "The check was deleted."},
		"check of another one": {ruleCheck, "UPDATE alert_rules SET scope_type = 'check', scope_id = 'chk_00000000000000000000000002' WHERE kind = 'check_failing'", "The check is outside the scope of the alert rule."},
		"check on the host of the scope": {ruleCheck, `INSERT INTO hosts (id, name, agent_secret_hash) VALUES ('hst_00000000000000000000000001', 'h', printf('%064d', 1));
			UPDATE checks SET host_id = 'hst_00000000000000000000000001';
			UPDATE alert_rules SET scope_type = 'host', scope_id = 'hst_00000000000000000000000001' WHERE kind = 'check_failing'`, ""},
		"certificate":          {"rul_01JFSEED000000000000000005", "SELECT 1", ""},
		"certificate on http":  {"rul_01JFSEED000000000000000005", "UPDATE checks SET target = 'http://example.test'", "The check does not use HTTPS, so it has no certificate to watch."},
		"backups":              {ruleBackup, "SELECT 1", ""},
		"backups switched off": {ruleBackup, "UPDATE backup_settings SET enabled = 0", "Backups are switched off."},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWatched(t, c.rule)
			w.exec(t, "INSERT INTO checks (id, name, type, target) VALUES (?, 'web', 'http', 'https://example.test')", check)
			kind, subject, column := "check_failing", "check:"+check, "check"
			switch c.rule {
			case ruleBackup:
				kind, subject, column = "backup_stale", "hub", "hub"
			case "rul_01JFSEED000000000000000005":
				kind = "cert_expiry"
			}
			id := "inc_00000000000000000000000009"
			w.exec(t, `INSERT INTO incidents (id, rule_id, rule_name, rule_kind, urgency, severity, dedup_key, subject_type, check_id, title, status, resolved_at, resolve_reason)
				VALUES (?, ?, 'r', ?, 'today', 'warn', ? || '|' || ?, ?, iif(? = 'check', ?, NULL), 't', 'resolved', 1, 'recovered')`,
				id, c.rule, kind, c.rule, subject, column, column, check)
			w.exec(t, c.change)
			if c.why == "" {
				w.done(t, id, "reopen", 200, "")
				return
			}
			w.unjudged(t, id, c.why)
		})
	}
}

func TestFR_INC_02_5_L3_05_ReopenOfASilentHostWhoseRuleIgnoresNoDataIsRefused(t *testing.T) {
	for ignore, status := range map[bool]int{false: 200, true: 409} {
		w := newWatched(t, ruleOffline)
		host := w.enroll(t, w.invite(t, ""), "app").HostID
		w.report(t, host)
		id := w.seed(t, 1, map[string]any{"subject_type": "host", "host_id": host, "rule_id": ruleOffline, "rule_kind": "host_offline",
			"urgency": "wake", "severity": "crit", "dedup_key": ruleOffline + "|host:" + host, "status": "resolved"})
		w.exec(t, "UPDATE alert_rules SET ignore_no_data = ?", ignore)
		if status == 200 {
			w.done(t, id, "reopen", 200, "")
			continue
		}
		w.unjudged(t, id, "The alert rule ignores missing data, so it never reports a host as offline.")
	}
}

func TestFR_INC_02_L3_05_ReopenNeverMakesASecondActiveIncident(t *testing.T) {
	w, host, first := newWatched(t, ruleDisk).diskHost(t)
	w.used(t, host, 1)
	w.used(t, host, 80)
	w.expect(t, "a second one opened", "metric_threshold resolved recovered 0", "metric_threshold open - 0")
	blocked := func() {
		t.Helper()
		rec := w.act(t, first, "reopen", `{}`, w.admin)
		got, want := into[problem](t, rec, 409), w.strings(t, "SELECT id FROM incidents ORDER BY rowid")[1]
		if got.Code != "conflict" || got.IncidentID != want || got.Detail != "Another incident for the same rule and subject is active." {
			t.Error(rec.Body, want)
		}
	}
	blocked()
	w.done(t, w.strings(t, "SELECT id FROM incidents ORDER BY rowid")[1], "acknowledge", 200, "")
	blocked()
	w.done(t, w.strings(t, "SELECT id FROM incidents ORDER BY rowid")[1], "resolve", 200, "")
	w.done(t, first, "reopen", 200, "")
	w.expect(t, "the latch of the later incident is lifted too", "metric_threshold open - 0", "metric_threshold resolved manual 0")
	w.patchRule(t, ruleDisk, `{"enabled":false}`, 200)
	w.done(t, first, "reopen", 409, "subject_not_evaluated")
	w.patchRule(t, ruleDisk, `{"enabled":true}`, 200)
	second := w.strings(t, "SELECT id FROM incidents ORDER BY rowid")[1]
	codes := w.race(20, func(i int) (string, string, string) {
		return "POST", "/api/v1/incidents/" + []string{first, second}[i%2] + "/reopen", `{}`
	})
	if codes[200] != 1 || codes[200]+codes[409] != 20 {
		t.Error(codes)
	}
	if active := w.strings(t, "SELECT id FROM incidents WHERE status IN ('open', 'ack')"); len(active) != 1 {
		t.Error(active)
	}
}

func TestFR_INC_02_L3_03_AcknowledgeAndResolveAtOnceEndInOneState(t *testing.T) {
	w, _, id := newWatched(t, ruleDisk).diskHost(t)
	for round := range 10 {
		w.exec(t, "UPDATE incidents SET status = 'open', acked_at = NULL, resolved_at = NULL, resolve_reason = NULL, manual_latch = 0")
		w.exec(t, "DELETE FROM incident_events")
		codes := w.race(10, func(i int) (string, string, string) {
			return "POST", "/api/v1/incidents/" + id + "/" + []string{"acknowledge", "resolve"}[i%2], `{}`
		})
		events := w.strings(t, "SELECT type FROM incident_events ORDER BY rowid")
		if codes[200]+codes[409] != 10 || w.strings(t, "SELECT status FROM incidents")[0] != "resolved" ||
			!slices.Equal(events, []string{"resolved"}) && !slices.Equal(events, []string{"acknowledged", "resolved"}) {
			t.Fatal(round, codes, events)
		}
	}
}

func TestFR_INC_02_03_L3_03_ResolveAtTheMomentTheEngineRecoversWritesOneEnd(t *testing.T) {
	w, host, id := newWatched(t, ruleDisk).diskHost(t)
	for round := range 40 {
		w.exec(t, "UPDATE incidents SET status = 'open', resolved_at = NULL, resolve_reason = NULL, manual_latch = 0")
		w.exec(t, "DELETE FROM incident_events")
		w.clock.Advance(time.Minute)
		if err := w.push(t, host, disk(1)); err != nil {
			t.Fatal(err)
		}
		w.published()
		var wg sync.WaitGroup
		wg.Go(func() { w.evaluate(t) })
		var status int
		wg.Go(func() {
			status = w.do(request{method: "POST", url: "/api/v1/incidents/" + id + "/resolve", body: `{}`, as: w.admin}).Code
		})
		wg.Wait()
		events := w.strings(t, "SELECT type FROM incident_events")
		reason := w.strings(t, "SELECT resolve_reason FROM incidents")[0]
		ended := 0
		for _, e := range w.published() {
			if strings.HasPrefix(e, "incident.changed") {
				ended++
			}
		}
		want := map[int]string{200: "resolved manual", 409: "recovered recovered"}[status]
		if ended != 1 || len(events) != 1 || events[0]+" "+reason != want {
			t.Fatal(round, status, events, reason, ended)
		}
	}
}

func (w *watched) seed(t *testing.T, n int, set map[string]any) string {
	t.Helper()
	id := fmt.Sprintf("inc_%026d", n)
	row := map[string]any{"id": id, "rule_name": "r", "rule_kind": "metric_threshold", "urgency": "today", "severity": "warn",
		"dedup_key": id, "subject_type": "hub", "title": fmt.Sprint("incident ", n), "status": "open", "opened_at": 1000 + n}
	for k, v := range set {
		row[k] = v
	}
	if row["status"] == "resolved" {
		row["resolved_at"], row["resolve_reason"] = 5000, "recovered"
	}
	if row["status"] == "ack" {
		row["acked_at"] = 5000
	}
	var columns, marks []string
	var args []any
	for k, v := range row {
		columns, marks, args = append(columns, k), append(marks, "?"), append(args, v)
	}
	w.exec(t, "INSERT INTO incidents ("+strings.Join(columns, ",")+") VALUES ("+strings.Join(marks, ",")+")", args...)
	return id
}

func titles(items []incidentBody) (out []string) {
	for _, i := range items {
		out = append(out, strings.TrimPrefix(i.Title, "incident "))
	}
	return out
}

func TestFR_INC_07_FR_INC_08_1_2_L3_07_ListFiltersAndCountsAgree(t *testing.T) {
	w := newWatched(t)
	group := w.group(t, "prod").ID
	host := w.enroll(t, w.invite(t, group), "app").HostID
	other := w.enroll(t, w.invite(t, ""), "other").HostID
	check := "chk_00000000000000000000000001"
	w.exec(t, "INSERT INTO checks (id, name, type, target, host_id, group_id) VALUES (?, 'web', 'http', 'https://example.test', ?, ?)", check, other, group)
	w.seed(t, 1, map[string]any{"subject_type": "host", "host_id": host})
	w.seed(t, 2, map[string]any{"subject_type": "host", "host_id": other, "status": "ack", "urgency": "wake", "severity": "crit"})
	w.seed(t, 3, map[string]any{"subject_type": "check", "host_id": other, "check_id": check})
	w.seed(t, 4, map[string]any{"status": "resolved", "rule_id": ruleDisk, "title": "incident 4 Disk"})
	w.seed(t, 5, map[string]any{"subject_type": "host", "host_id": host, "urgency": "log"})
	w.seed(t, 6, map[string]any{"subject_type": "host", "host_id": host, "status": "resolved", "opened_at": 1001})
	for query, want := range map[string][]string{
		"":                          {"4 Disk", "3", "2", "6", "1"},
		"include_log=true":          {"5", "4 Disk", "3", "2", "6", "1"},
		"include_log=false":         {"4 Disk", "3", "2", "6", "1"},
		"status=open":               {"3", "1"},
		"status=ack":                {"2"},
		"status=resolved":           {"4 Disk", "6"},
		"severity=crit":             {"2"},
		"severity=warn&status=open": {"3", "1"},
		"host_id=" + other:          {"3", "2"},
		"check_id=" + check:         {"3"},
		"rule_id=" + ruleDisk:       {"4 Disk"},
		"group_id=" + group:         {"3", "6", "1"},
		"group_id=" + group + "&status=open&host_id=" + host: {"1"},
		"q=DISK": {"4 Disk"},
		"q=%25":  nil,
		"q=":     {"4 Disk", "3", "2", "6", "1"},
	} {
		if got := titles(w.incidents(t, query).Items); !slices.Equal(got, want) {
			t.Error(query, got, "want", want)
		}
	}
	for query, want := range map[string]string{
		"":                  "2 1 2",
		"group_id=" + group: "2 0 1",
		"host_id=" + host:   "1 0 1",
		"host_id=" + other:  "1 1 0",
		"group_id=" + group + "&host_id=" + other: "1 0 0",
	} {
		if got := w.counts(t, query); got != want {
			t.Error(query, got, "want", want)
		}
		list := func(status string) int {
			return len(w.incidents(t, query+"&status="+status).Items)
		}
		if got := fmt.Sprint(list("open"), list("ack"), list("resolved")); got != want {
			t.Error("the list disagrees with the summary", query, got, want)
		}
	}
	for _, query := range []string{"status=closed", "status=", "severity=warning", "host_id=1", "check_id=x", "rule_id=" + host, "group_id=x",
		"include_log=1", "limit=0", "limit=201", "cursor=!", "cursor=eA"} {
		if rec := w.get(t, "/api/v1/incidents", "/api/v1/incidents?"+query, w.viewer); rec.Code != 400 {
			t.Error(query, rec.Code, rec.Body)
		}
	}
	for _, query := range []string{"host_id=1", "group_id=x"} {
		if rec := w.get(t, "/api/v1/incidents/summary", "/api/v1/incidents/summary?"+query, w.viewer); rec.Code != 400 {
			t.Error(query, rec.Code, rec.Body)
		}
	}
}

func TestFR_INC_07_L3_06_PagesNeitherRepeatNorSkipWhileTheInboxChanges(t *testing.T) {
	w := newWatched(t)
	for n := range 40 {
		w.seed(t, n, map[string]any{"opened_at": 1000 + n/7})
	}
	var seen []string
	query := "limit=9"
	for round := 0; ; round++ {
		page := w.incidents(t, query)
		seen = append(seen, titles(page.Items)...)
		if page.NextCursor == nil {
			break
		}
		w.seed(t, 100+round, map[string]any{"opened_at": 2000 + round})
		w.exec(t, "UPDATE incidents SET status = 'resolved', resolved_at = 1, resolve_reason = 'manual' WHERE opened_at % 3 = 1")
		query = "limit=9&cursor=" + *page.NextCursor
	}
	var want []string
	for n := 39; n >= 0; n-- {
		want = append(want, fmt.Sprint(n))
	}
	if !slices.Equal(seen, want) {
		t.Error(seen)
	}
}

func TestFR_INC_05_FR_INC_06_L3_02_DetailHasTimelineSuppressedAndRunbook(t *testing.T) {
	w := newWatched(t)
	host := w.enroll(t, w.invite(t, ""), "app").HostID
	check := "chk_00000000000000000000000001"
	w.exec(t, "INSERT INTO checks (id, name, type, target, host_id) VALUES (?, 'web', 'icmp', 'example.test', ?)", check, host)
	channel := w.channel(t, "a", `[]`)
	id := w.seed(t, 1, map[string]any{"subject_type": "host", "host_id": host, "host_name": "app", "rule_id": ruleOffline, "rule_kind": "host_offline",
		"runbook_snapshot": "Read first\r\n- one `df -h`\r\n-not a step\n - nor this\n- <b>two</b>\n- ", "dedup_key": ruleOffline + "|host:" + host})
	w.exec(t, `INSERT INTO incident_events (id, incident_id, ts, type, text, hot, actor_label) VALUES ('iev_00000000000000000000000009', ?, 100, 'opened', 'o', 1, 'system')`, id)
	w.exec(t, `INSERT INTO incident_events (id, incident_id, ts, type, text, actor_label, meta_json) VALUES ('iev_00000000000000000000000002', ?, 200, 'held_back', 'h', 'system',
		json_object('rule_id', ?, 'rule_name', 'Uptime check failing', 'host_id', ?, 'check_id', ?))`, id, ruleCheck, host, check)
	w.exec(t, `INSERT INTO incident_events (id, incident_id, ts, type, text, actor_label, meta_json) VALUES ('iev_00000000000000000000000003', ?, 200, 'held_back', 'h2', 'system',
		json_object('rule_id', ?, 'rule_name', 'Disk almost full', 'host_id', ?, 'check_id', NULL))`, id, ruleDisk, host)
	w.exec(t, `INSERT INTO incident_events (id, incident_id, ts, type, text, channel_id) VALUES ('iev_00000000000000000000000001', ?, 300, 'notified', 'n', ?)`, id, channel)
	w.exec(t, `INSERT INTO silences (id, incident_id, starts_at, ends_at) VALUES ('sil_00000000000000000000000001', ?, 1, ?)`, id, w.clock.Now().Unix()+3600)
	got := w.detail(t, id)
	var timeline []string
	for _, e := range got.Timeline {
		timeline = append(timeline, e.Type+" "+e.Text)
	}
	if !slices.Equal(timeline, []string{"notified n", "held_back h2", "held_back h", "opened o"}) {
		t.Error("newest first", timeline)
	}
	if e := got.Timeline[0]; e.Channel == nil || e.Channel.ID != channel || e.Channel.Name != "channel a" || e.Actor != nil || e.ActorLabel != nil || e.Hot {
		t.Error(asText(e))
	}
	if e := got.Timeline[3]; !e.Hot || *e.ActorLabel != "system" || e.Channel != nil {
		t.Error(asText(e))
	}
	if !slices.Equal(got.RunbookSteps, []string{"one `df -h`", "<b>two</b>", ""}) || len(got.CheckedSteps) != 0 {
		t.Error(asText(got.RunbookSteps), got.CheckedSteps)
	}
	if got.Runbook != "Read first\r\n- one `df -h`\r\n-not a step\n - nor this\n- <b>two</b>\n- " {
		t.Errorf("the whole text, lines without a step mark too: %q", got.Runbook)
	}
	held := asText(got.Suppressed)
	want := `[{"rule_id":"` + ruleCheck + `","rule_name":"Uptime check failing","host":{"id":"` + host + `","name":"app"},"check":{"id":"` + check + `","name":"web"},"reason":"host_offline"},` +
		`{"rule_id":"` + ruleDisk + `","rule_name":"Disk almost full","host":{"id":"` + host + `","name":"app"},"check":null,"reason":"host_offline"}]`
	if held != want || got.Incident.SuppressedCount != 2 {
		t.Error(held, got.Incident.SuppressedCount)
	}
	if got.Incident.MutedUntil == nil || *got.Incident.Rule.ID != ruleOffline || got.Incident.Rule.Name != "Host offline" || got.Incident.Host.Name != "app" {
		t.Error(asText(got.Incident))
	}
	w.send(t, "DELETE", "/api/v1/alert-rules/{rule_id}", "/api/v1/alert-rules/"+ruleOffline, "", 204)
	own := w.seed(t, 2, map[string]any{"subject_type": "check", "check_id": check, "check_name": "web", "rule_kind": "check_failing", "dedup_key": ruleCheck + "|check:" + check})
	w.exec(t, "DELETE FROM checks")
	if i := w.detail(t, own).Incident; i.Check == nil || *i.Check != (ref{check, "web"}) || i.Host != nil {
		t.Error("a deleted check keeps its name", asText(i))
	}
	w.send(t, "DELETE", "/api/v1/hosts/{host_id}", "/api/v1/hosts/"+host, "", 204)
	w.exec(t, "DELETE FROM notification_channels")
	got = w.detail(t, id)
	if i := got.Incident; i.Rule.ID != nil || i.Rule.Name != "r" || i.Host == nil || i.Host.ID != host || i.Host.Name != "app" || i.Status != "resolved" {
		t.Error("deleted objects keep their names", asText(i))
	}
	if len(got.Suppressed) != 2 || got.Suppressed[0].Check != nil || got.Suppressed[0].Host.Name != "" && got.Suppressed[0].Host.ID != host {
		t.Error(asText(got.Suppressed))
	}
	if got.Timeline[1].Channel != nil {
		t.Error("a deleted channel", asText(got.Timeline[1]))
	}
}

func TestFR_INC_05_L3_02_TheTimelineHoldsTheNewest200EventsAndSaysWhenThereAreOlderOnes(t *testing.T) {
	w := newWatched(t)
	id := w.seed(t, 1, nil)
	w.seed(t, 2, nil)
	add := func(from, to int) {
		t.Helper()
		w.exec(t, `WITH RECURSIVE n(i) AS (VALUES (?) UNION ALL SELECT i + 1 FROM n WHERE i < ?)
			INSERT INTO incident_events (id, incident_id, ts, type, text) SELECT printf('iev_%026d', i), ?, i / 3, 'repeated', i FROM n`, from, to, id)
	}
	for _, c := range []struct {
		from, to, shown int
		truncated       bool
	}{{1, 200, 200, false}, {201, 201, 200, true}, {202, 450, 200, true}} {
		add(c.from, c.to)
		got := w.detail(t, id)
		var texts []string
		for _, e := range got.Timeline {
			texts = append(texts, e.Text)
		}
		var want []string
		for n := c.to; n > c.to-c.shown; n-- {
			want = append(want, fmt.Sprint(n))
		}
		if !slices.Equal(texts, want) || got.TimelineTruncated != c.truncated {
			t.Error(c.to, len(texts), texts[0], texts[len(texts)-1], got.TimelineTruncated)
		}
	}
}

func TestFR_INC_05_L3_02_TheOpeningAndTheLastAdminActionsStayOnALongTimeline(t *testing.T) {
	w := newWatched(t)
	id := w.seed(t, 1, nil)
	n := 0
	add := func(kind, text string) {
		t.Helper()
		n++
		w.exec(t, "INSERT INTO incident_events (id, incident_id, ts, type, text) VALUES (?, ?, ?, ?, ?)", fmt.Sprintf("iev_%026d", n), id, n, kind, text)
	}
	shown := func() (old []string, total int, truncated bool) {
		t.Helper()
		got := w.detail(t, id)
		for _, e := range got.Timeline {
			if e.Type != "repeated" {
				old = append(old, e.Text)
			}
		}
		return old, len(got.Timeline), got.TimelineTruncated
	}
	add("opened", "opened")
	for range 200 {
		add("repeated", "r")
	}
	if old, total, truncated := shown(); !slices.Equal(old, []string{"opened"}) || total != 201 || truncated {
		t.Error("nothing is left out", old, total, truncated)
	}
	add("acknowledged", "first ack")
	add("resolved", "resolve")
	add("reopened", "reopen")
	add("acknowledged", "second ack")
	add("runbook_checked", "step")
	for range 250 {
		add("repeated", "r")
	}
	old, total, truncated := shown()
	if !slices.Equal(old, []string{"second ack", "reopen", "resolve", "opened"}) || total != 204 || !truncated {
		t.Error(old, total, truncated)
	}
}

func TestFR_INC_07_L3_02_MutedUntilIsTheLastSilenceThatStillCoversTheIncident(t *testing.T) {
	w := newWatched(t)
	host := w.enroll(t, w.invite(t, ""), "app").HostID
	other := w.enroll(t, w.invite(t, ""), "other").HostID
	id := w.seed(t, 1, map[string]any{"subject_type": "host", "host_id": host, "rule_id": ruleDisk})
	now := w.clock.Now().Unix()
	silence := func(n int, rule, host, incident any, starts, ends int64, ended any) {
		t.Helper()
		w.exec(t, "INSERT INTO silences (id, rule_id, host_id, incident_id, starts_at, ends_at, ended_at) VALUES (?, ?, ?, ?, ?, ?, ?)",
			fmt.Sprintf("sil_%026d", n), rule, host, incident, starts, ends, ended)
	}
	muted := func() string {
		t.Helper()
		got := w.incidents(t, "").Items[0].MutedUntil
		if got == nil {
			return ""
		}
		return *got
	}
	at := func(seconds int64) string { return time.Unix(now+seconds, 0).UTC().Format(time.RFC3339) }
	silence(1, ruleCPU, nil, nil, 1, now+9000, nil)
	silence(2, nil, other, nil, 1, now+9000, nil)
	silence(3, ruleDisk, other, nil, 1, now+9000, nil)
	silence(5, ruleDisk, nil, nil, 1, now-1, nil)
	silence(6, ruleDisk, nil, nil, 1, now+9000, now-1)
	if got := muted(); got != "" {
		t.Error("none of these covers it", got)
	}
	silence(7, nil, host, nil, 1, now+100, nil)
	silence(8, ruleDisk, host, id, 1, now+200, nil)
	if got := muted(); got != at(200) {
		t.Error(got, at(200))
	}
	silence(9, ruleDisk, nil, nil, 1, now+300, nil)
	if got := muted(); got != at(300) {
		t.Error(got, at(300))
	}
	w.exec(t, "UPDATE incidents SET status = 'resolved', resolved_at = 1, resolve_reason = 'manual'")
	if got := muted(); got != "" {
		t.Error("a resolved incident is not muted", got)
	}
}

func TestFR_INC_06_1_2_3_4_L3_09_RunbookStepsAreCheckedPerIncident(t *testing.T) {
	w, host, id := newWatched(t, ruleDisk).diskHost(t)
	var runbook []string
	for n := range 200 {
		runbook = append(runbook, fmt.Sprintf("- step %d <script>x</script>", n))
	}
	w.exec(t, "UPDATE incidents SET runbook_snapshot = ?", strings.Join(runbook, "\n"))
	w.patchRule(t, ruleDisk, `{"runbook":"- only one"}`, 200)
	put := func(step, body string, as cred) *httptest.ResponseRecorder {
		t.Helper()
		w.clock.Advance(time.Second)
		return w.call(t, incidentPath+"/runbook/{step}", request{method: "PUT", url: "/api/v1/incidents/" + id + "/runbook/" + step, body: body, as: as})
	}
	checked := func(step string, on bool, want string) {
		t.Helper()
		rec := put(step, fmt.Sprintf(`{"checked":%t}`, on), w.admin)
		if rec.Code != 200 || rec.Body.String() != `{"checked_steps":`+want+`}` {
			t.Fatal(step, on, rec.Code, rec.Body)
		}
	}
	w.exec(t, "DELETE FROM incident_events")
	w.published()
	checked("199", true, "[199]")
	checked("0", true, "[0,199]")
	checked("0", true, "[0,199]")
	checked("7", false, "[0,199]")
	got := w.detail(t, id)
	if len(got.RunbookSteps) != 200 || got.RunbookSteps[199] != "step 199 <script>x</script>" || !slices.Equal(got.CheckedSteps, []int{0, 199}) {
		t.Error(len(got.RunbookSteps), got.CheckedSteps)
	}
	checked("199", false, "[0]")
	want := []string{"runbook_checked 0 admin Step 200 checked by admin", "runbook_checked 0 admin Step 1 checked by admin",
		"runbook_unchecked 0 admin Step 200 unchecked by admin"}
	if got := w.events(t); !slices.Equal(got, want) {
		t.Error(got)
	}
	if got := w.audits(t); len(got) != 3 || got[2] != `incident.runbook_step ada@example.test incident {"checked":false,"step":199}` {
		t.Error(got)
	}
	updated := `incident.changed {"incident_id":"` + id + `","change":"updated","status":"open","severity":"warn","host_id":"` + host + `","check_id":null}`
	if got := w.published(); !slices.Equal(got, []string{updated, updated, updated}) {
		t.Error(got)
	}
	w.exec(t, "UPDATE incidents SET status = 'ack', acked_at = 1")
	checked("0", false, "[]")
	checked("0", true, "[0]")
	acked := strings.Replace(updated, "open", "ack", 1)
	if got := w.published(); !slices.Equal(got, []string{acked, acked}) {
		t.Error(got)
	}
	for _, step := range []string{"200", "-1", "x", "99999999999999999999"} {
		if rec := put(step, `{"checked":true}`, w.admin); rec.Code != 422 || code(rec) != "invalid_step" {
			t.Error(step, rec.Code, rec.Body)
		}
	}
	for body, want := range map[string]int{`{}`: 422, `{"checked":null}`: 400, `{"checked":1}`: 400, `{"checked":true,"x":1}`: 400, ``: 400, `null`: 400} {
		if rec := put("1", body, w.admin); rec.Code != want {
			t.Error(body, rec.Code, rec.Body)
		}
	}
	if rec := put("1", `{"checked":true}`, w.viewer); rec.Code != 403 {
		t.Error(rec.Code, rec.Body)
	}
	if got := w.events(t); len(got) != 5 {
		t.Error("a refused step was written", got)
	}
	missing := w.call(t, incidentPath+"/runbook/{step}", request{method: "PUT", url: "/api/v1/incidents/inc_00000000000000000000000000/runbook/0", body: `{"checked":true}`, as: w.admin})
	if missing.Code != 404 {
		t.Error(missing.Code)
	}
}

func TestFR_INC_05_L3_02_TheChartShowsTheHoursAroundTheAlert(t *testing.T) {
	w, got0, id := newWatched(t, ruleDisk).diskHost(t)
	got := w.detail(t, id).Chart
	if got == nil || got.StepSeconds != 300 || len(got.Buckets) != 72 || len(got.Values) != 72 || *got.MetricLabel != "Disk used %" || *got.Threshold != 40 ||
		got.BreachedAt == nil {
		t.Fatal(asText(got))
	}
	measured := func(values []*float64) (out []float64) {
		for _, v := range values {
			if v != nil {
				out = append(out, *v)
			}
		}
		return out
	}
	if v := measured(got.Values); len(v) == 0 || v[len(v)-1] != 75 {
		t.Error(v)
	}
	w.exec(t, "UPDATE incidents SET metric_key = 'heartbeat', metric_label = 'Heartbeats per minute', threshold = NULL, note = 'Expected 4 per minute'")
	w.clock.Advance(30 * time.Minute)
	got = w.detail(t, id).Chart
	v := measured(got.Values)
	if len(v) < 6 || v[len(v)-1] != 0 || slices.Max(v) < 1 || slices.Max(v) > 4 || *got.Note != "Expected 4 per minute" || got.Values[0] != nil {
		t.Error("a silent host drops to zero", asText(v))
	}
	w.clock.Advance(time.Duration(300-w.clock.Now().Unix()%300) * time.Second)
	w.report(t, got0)
	if started := measured(w.detail(t, id).Chart.Values); slices.Max(started) > 4 {
		t.Error("a bucket that has just begun is not a full minute", asText(started))
	}
	if err := storemetrics.RollupMinutes(t.Context(), w.db.Metrics.Writer, w.clock.Now().Unix(), w.clock.Now().Add(-6*time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	w.clock.Advance(100 * time.Hour)
	if err := storemetrics.Samples.Prune(t.Context(), w.db.Metrics.Writer, got0, w.clock.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	w.admin, w.viewer = w.sessionFor(t, "ada@example.test", "admin"), w.sessionFor(t, "eve@example.test", "viewer")
	later := w.detail(t, id).Chart
	if later == nil || len(measured(later.Values)) < 6 || slices.Max(measured(later.Values)) > 4 || slices.Max(measured(later.Values)) == 0 ||
		later.StepSeconds != 5400 || later.To != "2027-01-05T06:00:00Z" {
		t.Error("the window reaches from the alert to now, from the minute rollups once the samples are gone", asText(later))
	}
	for _, key := range []string{"uptime", "tls_days_left", "backup_age", "check_latency_ms"} {
		w.exec(t, "UPDATE incidents SET metric_key = ?", key)
		if got := w.detail(t, id).Chart; got != nil {
			t.Error(key, asText(got))
		}
	}
	check := "chk_00000000000000000000000001"
	w.exec(t, "INSERT INTO checks (id, name, type, target) VALUES (?, 'web', 'icmp', 'example.test')", check)
	w.exec(t, "UPDATE incidents SET metric_key = 'check_latency_ms', check_id = ?, opened_at = ?", check, w.clock.Now().Unix())
	if err := w.db.Metrics.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
		_, err := tx.Exec("INSERT INTO check_results (check_id, ts, ok, latency_ms) VALUES (?1, ?2, 1, 10), (?1, ?2 + 1, 1, 30), (?1, ?2 + 2, 0, NULL), (?1, ?2 + 3, 0, 0), (?1, ?2 + 300, 0, 0), (?1, ?2 + 7200, 1, 99)",
			check, w.clock.Now().Unix()-600)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if got := w.detail(t, id).Chart; got == nil || !slices.Equal(measured(got.Values), []float64{20}) {
		t.Error(asText(got))
	}
}

func TestFR_INC_09_L3_10_LatchedRowsLeaveOnlyWhenTheLatchDoes(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, w *watched, host string){
		"rule off": func(t *testing.T, w *watched, _ string) { w.patchRule(t, ruleDisk, `{"enabled":false}`, 200) },
		"rule deleted": func(t *testing.T, w *watched, _ string) {
			w.send(t, "DELETE", "/api/v1/alert-rules/{rule_id}", "/api/v1/alert-rules/"+ruleDisk, "", 204)
		},
		"host paused": func(t *testing.T, w *watched, host string) { w.patch(t, host, `{"paused":true}`, 200) },
		"host deleted": func(t *testing.T, w *watched, host string) {
			w.send(t, "DELETE", "/api/v1/hosts/{host_id}", "/api/v1/hosts/"+host, "", 204)
		},
		"another metric": func(t *testing.T, w *watched, _ string) {
			w.patchRule(t, ruleDisk, `{"params":{"metric":"cpu","operator":"above","threshold":99,"clear_threshold":98}}`, 200)
		},
		"another scope": func(t *testing.T, w *watched, _ string) {
			other := w.enroll(t, w.invite(t, ""), "other").HostID
			w.patchRule(t, ruleDisk, `{"scope":{"type":"host","id":"`+other+`"}}`, 200)
		},
		"host in another group": func(t *testing.T, w *watched, host string) {
			w.exec(t, "UPDATE alert_rules SET scope_type = 'group', scope_id = ? WHERE id = ?", storeconfig.Ungrouped, ruleDisk)
			w.patch(t, host, `{"group_id":"`+w.group(t, "prod").ID+`"}`, 200)
		},
	} {
		t.Run(name, func(t *testing.T) {
			w, host, id := newWatched(t, ruleDisk).diskHost(t)
			w.done(t, id, "resolve", 200, "")
			purged := func() int {
				t.Helper()
				if err := storeconfig.PurgeIncidents(t.Context(), w.db.Hostwatch.Writer, w.clock.Now().Add(31*24*time.Hour).Unix(), 30); err != nil {
					t.Fatal(err)
				}
				return len(w.strings(t, "SELECT id FROM incidents"))
			}
			if purged() != 1 {
				t.Fatal("a latched incident was purged")
			}
			change(t, w, host)
			w.reporting = nil
			w.watch(t, 30*time.Second)
			if purged() != 0 {
				t.Error("the latch stayed", w.incidentRows(t))
			}
		})
	}
	w := newWatched(t, ruleCheck)
	check := "chk_00000000000000000000000001"
	for name, change := range map[string]string{"check paused": "UPDATE checks SET paused_at = 1", "check deleted": "DELETE FROM checks"} {
		w.exec(t, "DELETE FROM checks")
		w.exec(t, "INSERT INTO checks (id, name, type, target) VALUES (?, 'web', 'icmp', 'example.test')", check)
		w.seed(t, 1, map[string]any{"rule_id": ruleCheck, "rule_kind": "check_failing", "subject_type": "check", "check_id": check,
			"dedup_key": ruleCheck + "|check:" + check, "status": "resolved", "manual_latch": 1})
		w.exec(t, change)
		w.watch(t, 30*time.Second)
		if got := w.strings(t, "SELECT manual_latch FROM incidents"); !slices.Equal(got, []string{"0"}) {
			t.Error(name, got)
		}
		w.exec(t, "DELETE FROM incidents")
	}
}

func TestFR_INC_06_L3_09_ARunbookWrittenAsAParagraphIsReadWhole(t *testing.T) {
	w := newWatched(t)
	text := "Call the provider.\nRestart nothing before reading the log."
	got := w.detail(t, w.seed(t, 1, map[string]any{"runbook_snapshot": text}))
	if got.Runbook != text || len(got.RunbookSteps) != 0 {
		t.Errorf("%q %v", got.Runbook, got.RunbookSteps)
	}
}

func TestFR_INC_06_2_L3_09_EveryReaderSeesTheSameSteps(t *testing.T) {
	w, _, id := newWatched(t, ruleDisk).diskHost(t)
	w.exec(t, "UPDATE incidents SET runbook_snapshot = '- a\n- b'")
	w.addUser(t, "bob@example.test", "admin")
	bob := w.sessionFor(t, "bob@example.test", "admin")
	w.clock.Advance(time.Second)
	if rec := w.call(t, incidentPath+"/runbook/{step}", request{method: "PUT", url: "/api/v1/incidents/" + id + "/runbook/1", body: `{"checked":true}`, as: bob}); rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body)
	}
	for _, as := range []cred{w.admin, w.viewer, w.tokenFor(t, w.admin, "read")} {
		got := into[detailBody](t, w.get(t, incidentPath, "/api/v1/incidents/"+id, as), 200)
		if !slices.Equal(got.CheckedSteps, []int{1}) {
			t.Error(as.name, got.CheckedSteps)
		}
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(w.get(t, incidentPath, "/api/v1/incidents/"+id, w.viewer).Body.Bytes(), &raw); err != nil || len(raw) != 8 {
		t.Error(err, len(raw))
	}
}

func disk(used int64) func(*proto.PushRequest) {
	return func(r *proto.PushRequest) {
		r.Samples[0].Disks = []proto.Disk{{Mount: "/", TotalBytes: 100, UsedBytes: &used}}
	}
}

func (w *watched) restart(t *testing.T) {
	t.Helper()
	w.replaceEngine(w.clock)
}

func (w *watched) replaceEngine(timers clock.Timers) {
	log := slog.New(slog.DiscardHandler)
	w.engine = alert.New(w.db, w.clock, timers, w.publish, log)
	w.agents.Alerts = w.engine
	w.wire(log)
}

type ticked struct {
	*clock.Fake
	ticks chan struct{}
}

func (c ticked) After(d time.Duration) <-chan time.Time {
	out := c.Fake.After(d)
	c.ticks <- struct{}{}
	return out
}

func TestFR_INC_05_L10_1_TheChartOfADiskAlertDrawsThatDisk(t *testing.T) {
	w := newWatched(t, ruleDisk)
	w.exec(t, `UPDATE alert_rules SET params_json = '{"metric":"disk","op":"gt","threshold":10,"clear":5,"recover_for_seconds":0}', for_seconds = 0 WHERE id = ?`, ruleDisk)
	w.app(t)
	for note, want := range map[string]float64{"Mount: /": 75, "Mount: /var": 37.5} {
		ids := w.strings(t, "SELECT id FROM incidents WHERE note = '"+note+"'")
		if len(ids) != 1 {
			t.Fatal(note, ids)
		}
		chart := w.detail(t, ids[0]).Chart
		if chart == nil {
			t.Fatal(note, "no chart")
		}
		drawn := slices.DeleteFunc(slices.Clone(chart.Values), func(v *float64) bool { return v == nil })
		if len(drawn) == 0 || *drawn[len(drawn)-1] != want {
			t.Error(note, asText(drawn))
		}
	}
}

func TestFR_HOST_07_3_L10_1_ADiskAlertOfADeletedHostStillNamesThatHost(t *testing.T) {
	w, host, id := newWatched(t, ruleDisk).diskHost(t)
	w.reporting = nil
	w.send(t, "DELETE", "/api/v1/hosts/{host_id}", "/api/v1/hosts/"+host, "", 204)
	got := into[struct {
		Incident struct{ Host struct{ ID string } }
	}](t, w.get(t, "/api/v1/incidents/{incident_id}", "/api/v1/incidents/"+id, w.viewer), 200)
	if got.Incident.Host.ID != host {
		t.Error(asText(got))
	}
}

func TestFR_INC_05_L10_1_TheChartOfADiskOutlivesItsMinutePoints(t *testing.T) {
	w, _, id := newWatched(t, ruleDisk).diskHost(t)
	w.watch(t, 20*time.Minute)
	chart := w.detail(t, id).Chart
	if chart == nil || *chart.MetricLabel != "Disk used %" {
		t.Fatal("with minute points", asText(chart))
	}
	if err := w.db.Metrics.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
		if _, err := tx.Exec("DELETE FROM host_disks_1m"); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	chart = w.detail(t, id).Chart
	if chart == nil || *chart.MetricLabel != "Fullest disk used %" || !slices.ContainsFunc(chart.Values, func(v *float64) bool { return v != nil }) {
		t.Error("without minute points", asText(chart))
	}
}

func TestFR_ALERT_01_L10_1_TheRuleNamesTheDiskOfEveryFiringAlert(t *testing.T) {
	w := newWatched(t, ruleDisk)
	w.exec(t, `UPDATE alert_rules SET params_json = '{"metric":"disk","op":"gt","threshold":10,"clear":5,"recover_for_seconds":0}', for_seconds = 0 WHERE id = ?`, ruleDisk)
	w.app(t)
	var names []string
	for _, f := range w.rule(t, ruleDisk).Status.Firing {
		names = append(names, f.SubjectName)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"app /", "app /var"}) {
		t.Error(names)
	}
}
