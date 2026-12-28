package api

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

type silenceBodyOut struct {
	ID         string  `json:"id"`
	Rule       *ref    `json:"rule"`
	Host       *ref    `json:"host"`
	IncidentID *string `json:"incident_id"`
	StartsAt   string  `json:"starts_at"`
	EndsAt     string  `json:"ends_at"`
	Reason     *string `json:"reason"`
	CreatedBy  *struct {
		DisplayName string `json:"display_name"`
	} `json:"created_by"`
	CreatedAt string  `json:"created_at"`
	EndedAt   *string `json:"ended_at"`
	Active    bool    `json:"active"`
}

type silencePage struct {
	Items      []silenceBodyOut `json:"items"`
	NextCursor *string          `json:"next_cursor"`
}

const silencesPath = "/api/v1/silences"

func (w *watched) mute(t *testing.T, path, url, body string, status int) silenceBodyOut {
	t.Helper()
	rec := w.send(t, "POST", path, url, body, status)
	if status != 201 {
		return silenceBodyOut{}
	}
	return into[silenceBodyOut](t, rec, 201)
}

func (w *watched) silences(t *testing.T, query string) silencePage {
	t.Helper()
	return into[silencePage](t, w.get(t, silencesPath, silencesPath+query, w.viewer), 200)
}

func (w *watched) muteRule(t *testing.T, id, body string, status int) silenceBodyOut {
	t.Helper()
	return w.mute(t, "/api/v1/alert-rules/{rule_id}/mute", "/api/v1/alert-rules/"+id+"/mute", body, status)
}

func (w *watched) muteIncident(t *testing.T, id, body string, status int) silenceBodyOut {
	t.Helper()
	return w.mute(t, "/api/v1/incidents/{incident_id}/mute", "/api/v1/incidents/"+id+"/mute", body, status)
}

func (w *watched) held(t *testing.T) []string {
	t.Helper()
	return w.strings(t, "SELECT coalesce(held_since, '-') FROM incidents ORDER BY id")
}

func TestFR_ALERT_08_TheThreeWaysToMuteAnswerWithTheSilenceAndHoldWhatFires(t *testing.T) {
	w, host, incident := newWatched(t, ruleDisk).diskHost(t)
	w.exec(t, "UPDATE hub_settings SET timezone = 'Asia/Jakarta'")
	w.published()
	now := w.clock.Now().Add(time.Second).UTC()
	one := w.muteIncident(t, incident, `{"preset":"1h","reason":"looking"}`, 201)
	if one.IncidentID == nil || *one.IncidentID != incident || one.Rule != nil || one.Host != nil || !one.Active || one.EndedAt != nil ||
		one.StartsAt != now.Format(time.RFC3339) || one.EndsAt != now.Add(time.Hour).Format(time.RFC3339) || one.Reason == nil || *one.Reason != "looking" ||
		one.CreatedBy == nil || one.CreatedAt != one.StartsAt {
		t.Errorf("%+v", one)
	}
	if held := w.held(t); held[0] == "-" {
		t.Error("not held", held)
	}
	two := w.muteRule(t, ruleDisk, `{"preset":"tomorrow_0800"}`, 201)
	if two.Rule == nil || two.Rule.ID != ruleDisk || two.EndsAt != "2027-01-02T01:00:00Z" || two.Reason != nil {
		t.Errorf("%+v", two)
	}
	three := w.mute(t, silencesPath, silencesPath, `{"host_id":"`+host+`","duration_seconds":14400}`, 201)
	if three.Host == nil || three.Host.ID != host || three.EndsAt != w.clock.Now().Add(4*time.Hour).UTC().Format(time.RFC3339) {
		t.Errorf("%+v", three)
	}
	w.evaluate(t)
	if state := w.rule(t, ruleDisk).Status; state.State != "muted" || state.MutedUntil == nil || state.MutedUntil.Format(time.RFC3339) != two.EndsAt {
		t.Errorf("%+v", state)
	}
	if got := w.detail(t, incident).Incident.MutedUntil; got == nil || *got != two.EndsAt {
		t.Error(got)
	}
	events := strings.Join(w.published(), "\n")
	if !strings.Contains(events, `rule.state_changed {"rule_id":"`+ruleDisk+`","state":"muted"}`) {
		t.Error(events)
	}
	want := []string{"silence.create silence " + one.ID, "silence.create silence " + two.ID, "silence.create silence " + three.ID}
	got := w.strings(t, "SELECT action || ' ' || target_type || ' ' || target_id FROM audit_events WHERE action LIKE 'silence.%' ORDER BY rowid")
	if !slices.Equal(got, want) {
		t.Error(got)
	}
}

func TestFR_ALERT_08_ASilenceIsEndedOnceAndUnmuteEndsOnlyThoseOfTheRuleAlone(t *testing.T) {
	w, host, _ := newWatched(t, ruleDisk).diskHost(t)
	alone := w.muteRule(t, ruleDisk, `{"preset":"4h"}`, 201)
	narrowed := w.mute(t, silencesPath, silencesPath, `{"rule_id":"`+ruleDisk+`","host_id":"`+host+`","preset":"1h"}`, 201)
	other := w.mute(t, silencesPath, silencesPath, `{"host_id":"`+host+`","duration_seconds":60}`, 201)
	ids := func(p silencePage) (out []string) {
		for _, s := range p.Items {
			out = append(out, s.ID)
		}
		return out
	}
	if got := ids(w.silences(t, "")); !slices.Equal(got, []string{other.ID, narrowed.ID, alone.ID}) {
		t.Error(got)
	}
	if got := ids(w.silences(t, "?rule_id="+ruleDisk)); !slices.Equal(got, []string{narrowed.ID, alone.ID}) {
		t.Error(got)
	}
	if got := ids(w.silences(t, "?host_id="+host)); !slices.Equal(got, []string{other.ID, narrowed.ID}) {
		t.Error(got)
	}
	page := w.silences(t, "?limit=2")
	if page.NextCursor == nil || !slices.Equal(ids(w.silences(t, "?limit=2&cursor="+*page.NextCursor)), []string{alone.ID}) {
		t.Error(page)
	}
	for range 2 {
		w.send(t, "DELETE", "/api/v1/alert-rules/{rule_id}/mute", "/api/v1/alert-rules/"+ruleDisk+"/mute", "", 204)
	}
	if got := ids(w.silences(t, "")); !slices.Equal(got, []string{other.ID, narrowed.ID}) {
		t.Error("after unmute", got)
	}
	w.clock.Advance(time.Minute)
	if got := ids(w.silences(t, "")); !slices.Equal(got, []string{narrowed.ID}) {
		t.Error("after it ran out", got)
	}
	for _, id := range []string{narrowed.ID, narrowed.ID, other.ID} {
		w.send(t, "DELETE", silencesPath+"/{silence_id}", silencesPath+"/"+id, "", 204)
	}
	all := w.silences(t, "?active=false")
	if len(all.Items) != 3 || len(w.silences(t, "").Items) != 0 {
		t.Fatal(all)
	}
	for _, s := range all.Items {
		if s.Active || (s.EndedAt == nil) != (s.ID == other.ID) {
			t.Errorf("%+v", s)
		}
	}
	got := w.strings(t, "SELECT target_type FROM audit_events WHERE action = 'silence.end' ORDER BY rowid")
	if !slices.Equal(got, []string{"alert_rule", "silence"}) {
		t.Error(got)
	}
}

func TestFR_ALERT_08_FR_INC_02_AnIncidentReopenedUnderAMuteIsHeldAtOnce(t *testing.T) {
	w, _, incident := newWatched(t, ruleDisk).diskHost(t)
	mute := w.muteIncident(t, incident, `{"preset":"4h"}`, 201)
	w.done(t, incident, "resolve", 200, "")
	if held := w.held(t); held[0] != "-" {
		t.Error("resolved and held", held)
	}
	w.done(t, incident, "reopen", 200, "")
	if held := w.held(t); held[0] == "-" {
		t.Error("the mute can end before the dispatcher looks, and nobody is told that it is still firing")
	}
	w.done(t, incident, "resolve", 200, "")
	w.send(t, "DELETE", silencesPath+"/{silence_id}", silencesPath+"/"+mute.ID, "", 204)
	w.done(t, incident, "reopen", 200, "")
	if held := w.held(t); held[0] != "-" {
		t.Error("held with no mute", held)
	}
}

func TestFR_ALERT_08_ASilenceThatCannotBeMeantIsRefused(t *testing.T) {
	w, _, incident := newWatched(t, ruleDisk).diskHost(t)
	gone := "01JFSEED000000000000000099"
	for body, field := range map[string]string{
		`{"preset":"1h"}`:                "rule_id",
		`{"rule_id":"` + ruleDisk + `"}`: "preset",
		`{"rule_id":"` + ruleDisk + `","preset":"1h","duration_seconds":60}`:                       "preset",
		`{"rule_id":"` + ruleDisk + `","preset":"2h"}`:                                             "preset",
		`{"rule_id":"` + ruleDisk + `","duration_seconds":59}`:                                     "duration_seconds",
		`{"rule_id":"` + ruleDisk + `","duration_seconds":604801}`:                                 "duration_seconds",
		`{"rule_id":"` + ruleDisk + `","duration_seconds":60.5}`:                                   "duration_seconds",
		`{"rule_id":"` + ruleDisk + `","preset":"1h","reason":"a\u0000"}`:                          "reason",
		`{"rule_id":"` + ruleDisk + `","preset":"1h","reason":"` + strings.Repeat("é", 501) + `"}`: "reason",
		`{"rule_id":"rul_` + gone + `","preset":"1h"}`:                                             "rule_id",
		`{"host_id":"hst_` + gone + `","preset":"1h"}`:                                             "host_id",
		`{"incident_id":"inc_` + gone + `","preset":"1h"}`:                                         "incident_id",
		`{"rule_id":"","preset":"1h"}`:                                                             "rule_id",
	} {
		rec := w.send(t, "POST", silencesPath, silencesPath, body, 422)
		if !strings.Contains(rec.Body.String(), `"field":"`+field+`"`) {
			t.Error(body, rec.Body)
		}
	}
	for _, body := range []string{`null`, `{"rule_id":null,"preset":"1h"}`, `{"rule_id":"` + ruleDisk + `","preset":"1h","ends_at":"2030-01-01T00:00:00Z"}`} {
		w.send(t, "POST", silencesPath, silencesPath, body, 400)
	}
	w.muteRule(t, "rul_"+gone, `{"preset":"1h"}`, 404)
	w.muteIncident(t, "inc_"+gone, `{"preset":"1h"}`, 404)
	w.muteIncident(t, incident, `{"preset":"1h","rule_id":"`+ruleDisk+`"}`, 400)
	w.send(t, "DELETE", "/api/v1/alert-rules/{rule_id}/mute", "/api/v1/alert-rules/rul_"+gone+"/mute", "", 404)
	w.send(t, "DELETE", silencesPath+"/{silence_id}", silencesPath+"/sil_"+gone, "", 404)
	w.muteRule(t, ruleDisk, `{"duration_seconds":604800,"reason":""}`, 201)
	w.muteRule(t, ruleDisk, `{"duration_seconds":60,"reason":null}`, 201)
	for _, query := range []string{"?active=yes", "?rule_id=x", "?limit=0", "?cursor=!"} {
		if rec := w.get(t, silencesPath, silencesPath+query, w.viewer); rec.Code != 400 {
			t.Error(query, rec.Code)
		}
	}
	if rec := w.call(t, silencesPath, request{method: "POST", url: silencesPath, body: `{"rule_id":"` + ruleDisk + `","preset":"1h"}`, as: w.viewer}); rec.Code != 403 {
		t.Error(rec.Code, rec.Body)
	}
}

func TestFR_AUTH_07_ASessionRevokedWhileTheBodyIsSentMutesNothing(t *testing.T) {
	w, _, incident := newWatched(t, ruleDisk).diskHost(t)
	used, err := w.auth.Session(t.Context(), w.admin.cookie)
	if err != nil {
		t.Fatal(err)
	}
	for _, url := range []string{silencesPath, "/api/v1/alert-rules/" + ruleDisk + "/mute", "/api/v1/incidents/" + incident + "/mute", windowsPath} {
		w.exec(t, "UPDATE sessions SET revoked_at = NULL, revoked_reason = NULL")
		content := `{"preset":"1h"}`
		if url == silencesPath {
			content = `{"rule_id":"` + ruleDisk + `","preset":"1h"}`
		}
		if url == windowsPath {
			content = `{"name":"a","kind":"weekly","weekdays":["mon"],"start_time":"01:00","duration_minutes":1,` + everything + `}`
		}
		body := &whileReading{strings.NewReader(content), func() {
			w.exec(t, "UPDATE sessions SET revoked_at = 1, revoked_reason = 'admin' WHERE id = ?", used.Session.ID)
		}}
		req := httptest.NewRequest("POST", url, body)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", hubURL)
		req.Header.Set("X-CSRF-Token", w.admin.csrf)
		req.AddCookie(&http.Cookie{Name: "hw_session", Value: w.admin.cookie})
		w.clock.Advance(time.Second)
		rec := httptest.NewRecorder()
		w.handler.ServeHTTP(rec, req)
		if rec.Code != 401 || !slices.Equal(w.strings(t, "SELECT (SELECT count(*) FROM silences) + (SELECT count(*) FROM maintenance_windows)"), []string{"0"}) {
			t.Error(url, rec.Code, rec.Body)
		}
	}
}

func TestFR_ALERT_08_TheRuleStateOnTheStreamLeavesMutedWhenTheMuteRunsOut(t *testing.T) {
	w, _, _ := newWatched(t, ruleDisk).diskHost(t)
	w.muteRule(t, ruleDisk, `{"duration_seconds":60}`, 201)
	w.evaluate(t)
	w.published()
	w.watch(t, 2*time.Minute)
	want := `rule.state_changed {"rule_id":"` + ruleDisk + `","state":"firing"}`
	if events := w.published(); !slices.Contains(events, want) {
		t.Error(events)
	}
}

func TestFR_ALERT_08_AMuteReadsAsActiveWhenTheClockWentBackPastItsStart(t *testing.T) {
	w, _, incident := newWatched(t, ruleDisk).diskHost(t)
	made := w.muteRule(t, ruleDisk, `{"duration_seconds":14400}`, 201)
	w.exec(t, "UPDATE silences SET starts_at = starts_at + 3600, created_at = created_at + 3600")
	w.evaluate(t)
	if got := w.silences(t, ""); len(got.Items) != 1 || !got.Items[0].Active || got.Items[0].ID != made.ID {
		t.Errorf("%+v", got)
	}
	if state := w.rule(t, ruleDisk).Status; state.State != "muted" || state.MutedUntil == nil {
		t.Errorf("%+v", state)
	}
	if got := w.detail(t, incident).Incident.MutedUntil; got == nil {
		t.Error("the incident does not read muted")
	}
}
