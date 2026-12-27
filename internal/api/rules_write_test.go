package api

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/18cygnus/hostwatch/internal/alert"
	"github.com/18cygnus/hostwatch/internal/proto"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

func (w *ruleWorld) channel(t *testing.T, key, urgencies string) string {
	t.Helper()
	id := "chn_" + strings.Repeat("0", 26-len(key)) + strings.ToUpper(key)
	w.exec(t, `INSERT INTO notification_channels (id, name, type, config_enc, key_id, default_urgencies) VALUES (?, ?, 'ntfy', x'00', 'k', ?)`,
		id, "channel "+key, urgencies)
	return id
}

func (w *ruleWorld) createRule(t *testing.T, body string) ruleView {
	t.Helper()
	return into[ruleView](t, w.send(t, "POST", "/api/v1/alert-rules", "", body, 201), 201)
}

func (w *ruleWorld) patchRule(t *testing.T, id, body string, status int) ruleView {
	t.Helper()
	rec := w.send(t, "PATCH", "/api/v1/alert-rules/{rule_id}", "/api/v1/alert-rules/"+id, body, status)
	var out ruleView
	if status == 200 {
		out = into[ruleView](t, rec, 200)
	}
	return out
}

func (w *ruleWorld) refused(t *testing.T, method, id, body, want string) {
	t.Helper()
	path, url := "/api/v1/alert-rules", ""
	if id != "" {
		path, url = "/api/v1/alert-rules/{rule_id}", "/api/v1/alert-rules/"+id
	}
	before := w.ruleRows(t)
	w.clock.Advance(time.Second)
	rec := w.call(t, path, request{method: method, url: url, body: body, as: w.admin})
	var problem struct {
		Code   string
		Errors []struct{ Field, Code string }
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
		t.Fatal(method, body, rec.Code, rec.Body)
	}
	got := fmt.Sprint(rec.Code, " ", problem.Code)
	for _, e := range problem.Errors {
		got += " " + e.Field
	}
	if got != want {
		t.Errorf("%s %s: got %s, want %s (%s)", method, body, got, want, rec.Body)
	}
	if after := w.ruleRows(t); !slices.Equal(before, after) {
		t.Errorf("%s %s changed rows:\n%v\n%v", method, body, before, after)
	}
}

func (w *ruleWorld) ruleRows(t *testing.T) []string {
	t.Helper()
	return append(w.strings(t, `SELECT id || name || urgency || enabled || scope_type || coalesce(scope_id, '') || params_json || for_seconds ||
			remind_every_seconds || notify_on_clear || ignore_no_data || runbook || health || updated_at FROM alert_rules ORDER BY id`),
		w.strings(t, "SELECT rule_id || channel_id FROM alert_rule_channels ORDER BY 1")...)
}

func (w *ruleWorld) ruleAudit(t *testing.T) []string {
	t.Helper()
	out := w.strings(t, `SELECT action || ' ' || (actor_user_id IS NOT NULL) || ' ' || target_type || ' ' || meta_json FROM audit_events
		WHERE action GLOB 'alert_rule.*' ORDER BY rowid`)
	w.exec(t, "DELETE FROM audit_events")
	return out
}

func TestFR_ALERT_03_1_4_L1_02_LimitsAreCheckedOnCreateAndOnPatch(t *testing.T) {
	w := newRuleWorld(t)
	w.channel(t, "a", `["wake","today"]`)
	long := func(n int) string { return strings.Repeat("é", n) }
	for _, ok := range []string{
		`{"name":"x","kind":"host_offline","for_seconds":0,"remind_every_seconds":0}`,
		`{"name":"x","kind":"host_offline","remind_every_seconds":300}`,
		`{"name":"` + long(100) + `","kind":"host_offline","for_seconds":7200,"remind_every_seconds":604800,"runbook":"` + long(4000) + `"}`,
		`{"name":"x","kind":"metric_threshold","params":{"metric":"cpu","operator":"above","threshold":99,"clear_threshold":99}}`,
		`{"name":"x","kind":"check_failing","params":{"consecutive_failures":10,"recover_passes":10}}`,
		`{"name":"x","kind":"cert_expiry","params":{"days_below":90}}`,
	} {
		w.createRule(t, ok)
	}
	for body, want := range map[string]string{
		`{"name":"","kind":"host_offline"}`:                                                   "422 validation_failed name",
		`{"name":"` + long(101) + `","kind":"host_offline"}`:                                  "422 validation_failed name",
		`{"name":"a\u0000b","kind":"host_offline"}`:                                           "422 validation_failed name",
		`{"name":"x","kind":"host_offline","runbook":"` + long(4001) + `"}`:                   "422 validation_failed runbook",
		`{"name":"x","kind":"host_offline","runbook":"\u0000"}`:                               "422 validation_failed runbook",
		`{"name":"x","kind":"host_offline","for_seconds":-1}`:                                 "422 validation_failed for_seconds",
		`{"name":"x","kind":"host_offline","for_seconds":7201}`:                               "422 validation_failed for_seconds",
		`{"name":"x","kind":"host_offline","for_seconds":1e2}`:                                "422 validation_failed for_seconds",
		`{"name":"x","kind":"host_offline","for_seconds":""}`:                                 "422 validation_failed for_seconds",
		`{"name":"x","kind":"host_offline","for_seconds":null}`:                               "422 validation_failed for_seconds",
		`{"name":"x","kind":"host_offline","remind_every_seconds":604801}`:                    "422 validation_failed remind_every_seconds",
		`{"name":"x","kind":"host_offline","remind_every_seconds":-1}`:                        "422 validation_failed remind_every_seconds",
		`{"name":"x","kind":"host_offline","remind_every_seconds":299}`:                       "422 validation_failed remind_every_seconds",
		`{"name":"x","kind":"host_offline","urgency":"now"}`:                                  "422 validation_failed urgency",
		`{"name":"x","kind":"load"}`:                                                          "422 validation_failed kind",
		`{"name":"x","kind":"backup_stale"}`:                                                  "422 validation_failed kind",
		`{"kind":"host_offline"}`:                                                             "422 validation_failed name",
		`{"name":"x"}`:                                                                        "422 validation_failed kind",
		`{}`:                                                                                  "422 validation_failed kind name",
		`{"name":"x","kind":"metric_threshold"}`:                                              "422 invalid_params params.metric params.operator params.threshold",
		`{"name":"x","kind":"cert_expiry","params":{"days_below":91}}`:                        "422 invalid_params params.days_below",
		`{"name":"","kind":"cert_expiry","params":{"days_below":0}}`:                          "422 invalid_params name params.days_below",
		`{"name":"x","kind":"host_offline","channel_ids":["chn_00000000000000000000000000"]}`: "422 validation_failed channel_ids",
		`{"name":"x","kind":"host_offline","channel_ids":["chn_0000000000000000000000000A","chn_0000000000000000000000000A"]}`: "422 validation_failed channel_ids",
		`{"name":"x","kind":"host_offline","scope":{"type":"check","id":"chk_00000000000000000000000000"}}`:                    "422 scope_mismatch scope.type",
		`{"name":"x","kind":"host_offline","scope":{"type":"hub"}}`:                                                            "422 scope_mismatch scope.type",
		`{"name":"x","kind":"host_offline","scope":{"type":"planet"}}`:                                                         "422 scope_mismatch scope.type",
		`{"name":"x","kind":"host_offline","scope":{"type":"host"}}`:                                                           "422 validation_failed scope.id",
		`{"name":"x","kind":"host_offline","scope":{"type":"host","id":""}}`:                                                   "422 validation_failed scope.id",
		`{"name":"x","kind":"host_offline","scope":{"type":"all","id":"x"}}`:                                                   "422 validation_failed scope.id",
	} {
		w.refused(t, "POST", "", body, want)
	}
	var many []string
	for i := range 21 {
		many = append(many, w.channel(t, fmt.Sprintf("m%02d", i), "[]"))
	}
	w.refused(t, "POST", "", `{"name":"x","kind":"host_offline","channel_ids":`+asText(many)+`}`, "422 validation_failed channel_ids")
	if got := w.createRule(t, `{"name":"x","kind":"host_offline","channel_ids":`+asText(many[:20])+`}`); len(got.Channels) != 20 {
		t.Error(len(got.Channels))
	}
	for body, want := range map[string]string{
		`{"name":""}`:                           "422 validation_failed name",
		`{"for_seconds":7201}`:                  "422 validation_failed for_seconds",
		`{"params":{"threshold":101}}`:          "422 invalid_params params.threshold",
		`{"params":{"threshold":79}}`:           "422 invalid_params params.clear_threshold",
		`{"params":{"metric":"mem_available"}}`: "422 invalid_params params.operator",
		`{"scope":{"type":"hub"}}`:              "422 scope_mismatch scope.type",
		`{"urgency":"never"}`:                   "422 validation_failed urgency",
	} {
		w.refused(t, "PATCH", ruleDisk, body, want)
	}
}

func TestFR_ALERT_01_1_L1_03_ForeignAndBrokenInputNeverReachesTheDatabase(t *testing.T) {
	w := newRuleWorld(t)
	w.channel(t, "a", `["wake","today"]`)
	for body, want := range map[string]string{
		`{"params":{"days_below":5}}`:                         "422 invalid_params params.days_below",
		`{"params":{"nonsense":5}}`:                           "422 invalid_params params.nonsense",
		`{"params":{"threshold":null}}`:                       "422 invalid_params params.threshold",
		`{"params":{"threshold":1e400}}`:                      "422 invalid_params params.threshold",
		`{"params":{"threshold":99999999999999999999999999}}`: "422 invalid_params params.threshold",
		`{"params":{"threshold":NaN}}`:                        "400 bad_request",
		`{"params":{"threshold":Infinity}}`:                   "400 bad_request",
		`{"params":null}`:                                     "400 bad_request",
		`{"name":null}`:                                       "400 bad_request",
		`{"enabled":null}`:                                    "400 bad_request",
		`{"channel_ids":null}`:                                "400 bad_request",
		`{"scope":null}`:                                      "400 bad_request",
		`{"scope":{"type":"all","extra":1}}`:                  "400 bad_request",
		`{"kind":"host_offline"}`:                             "400 bad_request",
		`{"preset_key":"ram_low"}`:                            "400 bad_request",
		`{"safety":true}`:                                     "400 bad_request",
		`{"name":"a","name":"b"}`:                             "400 bad_request",
		`null`:                                                "400 bad_request",
		`[]`:                                                  "400 bad_request",
	} {
		w.refused(t, "PATCH", ruleDisk, body, want)
	}
	w.refused(t, "POST", "", `{"name":"x","kind":"host_offline","nonsense":1}`, "400 bad_request")
	w.refused(t, "POST", "", `null`, "400 bad_request")
	w.refused(t, "PATCH", "rul_00000000000000000000000000", `{"name":"x"}`, "404 not_found")
}

func TestFR_ALERT_01_PatchChangesOnlyWhatIsSent(t *testing.T) {
	w := newRuleWorld(t)
	before := w.rule(t, ruleDisk)
	got := w.patchRule(t, ruleDisk, `{"params":{"threshold":95}}`, 200)
	if p := asText(got.Params); p != `{"clear_threshold":80,"metric":"disk","operator":"above","recover_for_seconds":120,"threshold":95}` {
		t.Error(p)
	}
	if got.Name != before.Name || got.ForSeconds != 120 || got.Runbook != before.Runbook || !got.UpdatedAt.Equal(w.clock.Now()) || !got.CreatedAt.Equal(before.CreatedAt) {
		t.Error(asText(got))
	}
	if p := asText(w.patchRule(t, ruleDisk, `{"params":{"clear_threshold":null}}`, 200).Params); !strings.Contains(p, `"clear_threshold":null`) {
		t.Error(p)
	}
	got = w.patchRule(t, ruleDisk, `{"name":"Full","urgency":"log","enabled":false,"for_seconds":60,"remind_every_seconds":0,
		"notify_on_clear":false,"ignore_no_data":true,"runbook":"- look"}`, 200)
	if got.Name != "Full" || got.Urgency != "log" || got.Enabled || got.ForSeconds != 60 || got.RemindEverySeconds != 0 || got.NotifyOnClear ||
		!got.IgnoreNoData || got.Runbook != "- look" || got.Status.State != "off" {
		t.Error(asText(got))
	}
	if again := w.rule(t, ruleDisk); asText(again) != asText(got) {
		t.Error("a GET differs from the PATCH answer", asText(again))
	}
	if stored := w.strings(t, "SELECT params_json || ' ' || updated_by FROM alert_rules WHERE id = '"+ruleDisk+"'"); !strings.HasPrefix(stored[0],
		`{"metric":"disk","op":"gt","threshold":95,"clear":null,"recover_for_seconds":120} usr_`) {
		t.Error(stored)
	}
	fill := w.patchRule(t, ruleFill, `{"params":{"fills_within_hours":24}}`, 200)
	if asText(fill.Params) != `{"fills_within_hours":24,"only_above_pct":70}` {
		t.Error(asText(fill.Params))
	}
	if stored := w.strings(t, "SELECT params_json FROM alert_rules WHERE id = '"+ruleFill+"'"); stored[0] !=
		`{"horizon_seconds":86400,"min_used_pct":70,"lookback_seconds":21600,"clear_horizon_seconds":172800}` {
		t.Error(stored)
	}
}

func TestFR_ALERT_02_L1_05_CreateFromAPreset(t *testing.T) {
	w := newRuleWorld(t)
	channel := w.channel(t, "a", `["wake","today"]`)
	w.refused(t, "POST", "", `{"name":"RAM","kind":"metric_threshold","preset_key":"ram_low"}`, "422 validation_failed preset_key")
	w.send(t, "DELETE", "/api/v1/alert-rules/{rule_id}", "/api/v1/alert-rules/"+ruleRAM, "", 204)
	w.refused(t, "POST", "", `{"name":"RAM","kind":"metric_threshold","preset_key":"nope"}`, "422 unknown_preset")
	w.refused(t, "POST", "", `{"name":"x","kind":"metric_threshold","preset_key":"drive_failing"}`, "422 unknown_preset")
	w.refused(t, "POST", "", `{"name":"RAM","kind":"host_offline","preset_key":"ram_low"}`, "422 validation_failed kind")
	got := w.createRule(t, `{"name":"RAM","kind":"metric_threshold","preset_key":"ram_low","params":{"threshold":5}}`)
	if *got.PresetKey != "ram_low" || !got.Enabled || got.Urgency != "today" || got.ForSeconds != 300 || got.RemindEverySeconds != 14400 ||
		!got.NotifyOnClear || got.Safety || got.IsSystem || len(got.Channels) != 1 || got.Channels[0] != (storeconfig.RuleChannel{ID: channel, Name: "channel a", Type: "ntfy"}) ||
		asText(got.Params) != `{"clear_threshold":15,"metric":"mem_available","operator":"below","recover_for_seconds":120,"threshold":5}` {
		t.Error(asText(got))
	}
	w.send(t, "DELETE", "/api/v1/alert-rules/{rule_id}", "/api/v1/alert-rules/"+ruleFill, "", 204)
	fill := w.createRule(t, `{"name":"Fill","kind":"disk_forecast","preset_key":"disk_will_fill","urgency":"log","enabled":false}`)
	if !fill.Safety || fill.Urgency != "log" || fill.Enabled || fill.ForSeconds != 300 || len(fill.Channels) != 0 {
		t.Error(asText(fill))
	}
	w.send(t, "DELETE", "/api/v1/alert-rules/{rule_id}", "/api/v1/alert-rules/"+ruleOffline, "", 204)
	offline := w.createRule(t, `{"name":"Gone","kind":"host_offline","preset_key":"host_offline"}`)
	if !strings.HasPrefix(offline.Runbook, "- Open the provider console") || offline.ForSeconds != 180 || offline.RemindEverySeconds != 1800 {
		t.Error(asText(offline))
	}
	w.send(t, "DELETE", "/api/v1/alert-rules/{rule_id}", "/api/v1/alert-rules/"+offline.ID, "", 204)
	chosen := w.createRule(t, `{"name":"Gone","kind":"host_offline","preset_key":"host_offline","remind_every_seconds":0}`)
	if chosen.RemindEverySeconds != 0 {
		t.Error(asText(chosen))
	}
	own := w.createRule(t, `{"name":"own wake","kind":"host_offline","urgency":"wake"}`)
	plain := w.createRule(t, `{"name":"own","kind":"cert_expiry"}`)
	if own.RemindEverySeconds != 14400 || plain.RemindEverySeconds != 14400 || plain.PresetKey != nil || plain.Safety || plain.Runbook != "" || plain.Urgency != "today" || asText(plain.Params) != `{"days_below":14}` {
		t.Error(asText(plain))
	}
}

func TestFR_ALERT_03_2_3_FR_ALERT_11_L1_09_NoWriteTakesTheDestinationAway(t *testing.T) {
	w := newRuleWorld(t)
	const none = "422 no_destination"
	w.refused(t, "POST", "", `{"name":"x","kind":"host_offline"}`, none)
	w.refused(t, "POST", "", `{"name":"x","kind":"cert_expiry"}`, none)
	w.createRule(t, `{"name":"x","kind":"host_rebooted"}`)
	for _, body := range []string{`{"urgency":"today"}`, `{"urgency":"wake"}`, `{"enabled":false}`, `{"enabled":true}`, `{"name":"Down"}`} {
		if got := w.patchRule(t, ruleOffline, body, 200); len(got.Channels) != 0 {
			t.Error(body, "bound a channel")
		}
	}
	w.refused(t, "PATCH", ruleCPU, `{"urgency":"today"}`, none)
	w.refused(t, "PATCH", ruleOffline, `{"channel_ids":[]}`, none)
	w.patchRule(t, ruleCPU, `{"channel_ids":[]}`, 200)

	wake, today := w.channel(t, "w", `["wake"]`), w.channel(t, "t", `["today"]`)
	w.refused(t, "PATCH", ruleCPU, `{"urgency":"wake"}`, none)
	for name, want := range map[string]string{"wake": wake, "today": today} {
		got := w.createRule(t, `{"name":"`+name+`","kind":"host_offline","urgency":"`+name+`"}`)
		if len(got.Channels) != 1 || got.Channels[0].ID != want {
			t.Error(name, asText(got.Channels))
		}
	}
	if got := w.createRule(t, `{"name":"log","kind":"host_offline","urgency":"log"}`); len(got.Channels) != 0 {
		t.Error("a log rule was bound", asText(got.Channels))
	}
	w.refused(t, "POST", "", `{"name":"x","kind":"host_offline","channel_ids":[]}`, none)
	if got := w.createRule(t, `{"name":"both","kind":"host_offline","channel_ids":["`+today+`"]}`); len(got.Channels) != 1 || got.Channels[0].ID != today {
		t.Error(asText(got.Channels))
	}
	if got := w.patchRule(t, ruleOffline, `{"enabled":true,"name":"d"}`, 200); len(got.Channels) != 0 {
		t.Error("PATCH bound a channel on its own")
	}
	bound := w.patchRule(t, ruleCPU, `{"urgency":"wake","channel_ids":["`+wake+`","`+today+`"]}`, 200)
	if len(bound.Channels) != 2 {
		t.Fatal(asText(bound.Channels))
	}
	w.refused(t, "PATCH", ruleCPU, `{"channel_ids":[]}`, none)
	if got := w.patchRule(t, ruleCPU, `{"channel_ids":["`+wake+`"]}`, 200); len(got.Channels) != 1 || got.Channels[0].ID != wake {
		t.Error(asText(got.Channels))
	}
	w.patchRule(t, ruleCPU, `{"urgency":"log","channel_ids":[]}`, 200)
}

func TestFR_ALERT_02_3_FR_ALERT_13_TheSystemRuleOnlyChangesUrgencyAndChannels(t *testing.T) {
	w := newRuleWorld(t)
	channel := w.channel(t, "a", `[]`)
	for field, value := range map[string]string{"name": `"b"`, "enabled": "false", "params": `{"max_age_hours":48}`, "scope": `{"type":"hub"}`,
		"for_seconds": "0", "remind_every_seconds": "0", "notify_on_clear": "false", "ignore_no_data": "true", "runbook": `""`} {
		w.refused(t, "PATCH", ruleBackup, `{"urgency":"wake","`+field+`":`+value+`}`, "422 validation_failed "+field)
	}
	got := w.patchRule(t, ruleBackup, `{"urgency":"wake","channel_ids":["`+channel+`"]}`, 200)
	if got.Urgency != "wake" || len(got.Channels) != 1 || asText(got.Params) != `{"max_age_hours":36}` || !got.IsSystem {
		t.Error(asText(got))
	}
}

func (w *ruleWorld) fiftyIncidents(t *testing.T, ruleID string) {
	t.Helper()
	for i := range 50 {
		w.ruleIncident(t, fmt.Sprintf("k%02d", i), ruleID, []string{"open", "ack"}[i%2], w.clock.Now())
	}
}

func (w *ruleWorld) incidentStates(t *testing.T) []string {
	t.Helper()
	return w.strings(t, `SELECT state || ' ' || count(*) FROM (SELECT status || ' ' || coalesce(resolve_reason, '-') || ' ' ||
		(resolved_at IS NOT NULL) || (resolved_by IS NULL) || (next_repeat_at IS NULL) || (held_since IS NULL) AS state FROM incidents)
		GROUP BY state ORDER BY state`)
}

func TestFR_ALERT_16_1_3_L1_04_SwitchingARuleOffClosesItsIncidentsOrChangesNothing(t *testing.T) {
	w := newRuleWorld(t)
	w.fiftyIncidents(t, ruleOffline)
	other := w.ruleIncident(t, "z", ruleCPU, "open", w.clock.Now())
	done := w.ruleIncident(t, "y", ruleOffline, "resolved", w.clock.Now())
	open := []string{"ack - 0100 25", "open - 0100 26", "resolved recovered 1100 1"}
	if got := w.incidentStates(t); !slices.Equal(got, open) {
		t.Fatal(got)
	}
	w.exec(t, "CREATE TRIGGER no_audit BEFORE INSERT ON audit_events BEGIN SELECT RAISE(ABORT, 'no audit'); END")
	w.patchRule(t, ruleOffline, `{"enabled":false}`, 500)
	w.send(t, "DELETE", "/api/v1/alert-rules/{rule_id}", "/api/v1/alert-rules/"+ruleOffline, "", 500)
	w.exec(t, "DROP TRIGGER no_audit")
	if got := w.incidentStates(t); !slices.Equal(got, open) || !w.rule(t, ruleOffline).Enabled || len(w.published()) != 0 {
		t.Fatal("a failed switch left a trace", got)
	}
	if n := w.strings(t, "SELECT count(*) FROM incident_events"); n[0] != "0" {
		t.Fatal(n)
	}

	w.patchRule(t, ruleOffline, `{"name":"Host offline","enabled":true}`, 200)
	if got := w.incidentStates(t); !slices.Equal(got, open) {
		t.Fatal(got)
	}
	got := w.patchRule(t, ruleOffline, `{"enabled":false}`, 200)
	if got.Status.State != "off" || len(got.Status.Firing) != 0 {
		t.Error(asText(got.Status))
	}
	want := []string{"open - 0100 1", "resolved recovered 1100 1", "resolved rule_disabled 1111 50"}
	if got := w.incidentStates(t); !slices.Equal(got, want) {
		t.Fatal(got)
	}
	if events := w.strings(t, `SELECT line || ' ' || count(DISTINCT incident_id) FROM (SELECT type || ' ' || text || ' ' ||
		(actor_user_id IS NOT NULL) || ' ' || actor_label AS line, incident_id FROM incident_events) GROUP BY line`); !slices.Equal(events, []string{"resolved Closed because the rule was switched off 1 admin 50"}) {
		t.Error(events)
	}
	if status := w.strings(t, "SELECT status FROM incidents WHERE id IN ('"+other+"', '"+done+"') ORDER BY 1"); !slices.Equal(status, []string{"open", "resolved"}) {
		t.Error(status)
	}
	events := w.published()
	if len(events) != 51 || !strings.HasPrefix(events[50], `rule.state_changed {"rule_id":"`+ruleOffline+`","state":"off"}`) {
		t.Fatal(len(events), events)
	}
	if !strings.Contains(events[0], `"change":"resolved","status":"resolved","severity":"crit","host_id":null,"check_id":null`) {
		t.Error(events[0])
	}
}

func TestFR_ALERT_16_2_4_FR_ALERT_02_2_3_L1_05_DeletingARule(t *testing.T) {
	w := newRuleWorld(t)
	gone := w.ruleIncident(t, "a", ruleCPU, "open", w.clock.Now())
	kept := w.ruleIncident(t, "b", ruleBackup, "open", w.clock.Now())
	del := func(id string, status int) *httptest.ResponseRecorder {
		return w.send(t, "DELETE", "/api/v1/alert-rules/{rule_id}", "/api/v1/alert-rules/"+id, "", status)
	}
	if rec := del(ruleBackup, 409); code(rec) != "system_rule" {
		t.Error(rec.Body)
	}
	del(ruleCPU, 204)
	del(ruleCPU, 404)
	state := w.strings(t, "SELECT id || ' ' || status || ' ' || coalesce(resolve_reason, '-') || ' ' || coalesce(rule_id, '-') || ' ' || rule_name FROM incidents ORDER BY id")
	want := []string{gone + " resolved rule_deleted - CPU busy", kept + " open - " + ruleBackup + " Backup stale"}
	if !slices.Equal(state, want) {
		t.Error(state)
	}
	if events := w.published(); len(events) != 2 || !strings.HasPrefix(events[0], "incident.changed") || events[1] != `rule.state_changed {"rule_id":"`+ruleCPU+`","state":"off"}` {
		t.Error(events)
	}
	w.db.Close()
	db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: w.dbDir, Readers: 2})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	w.db = db
	if n := w.strings(t, "SELECT count(*) || ' ' || sum(preset_key = 'cpu_busy') FROM alert_rules"); n[0] != "8 0" {
		t.Error("after a restart", n)
	}
}

func TestFR_ALERT_16_L1_04_KilledWhileSwitchingARuleOff(t *testing.T) {
	const env, pointEnv = "HW_L1_KILL_DIR", "HW_L1_KILL_AT"
	if dir := os.Getenv(env); dir != "" {
		db, err := sqlitex.Open(context.Background(), sqlitex.Options{Dir: dir, Readers: 1})
		if err != nil {
			t.Fatal(err)
		}
		slow := "SELECT sum(a.ts + b.ts + c.ts + d.ts + e.ts + f.ts + g.ts + h.ts) FROM " +
			"incident_events a, incident_events b, incident_events c, incident_events d, incident_events e, incident_events f, incident_events g, incident_events h;"
		trigger := map[string]string{
			"halfway": "CREATE TRIGGER slow AFTER INSERT ON incident_events WHEN (SELECT count(*) FROM incident_events) = 25 BEGIN " + slow + " END",
			"written": "CREATE TRIGGER slow BEFORE INSERT ON audit_events BEGIN " + slow + " END",
		}[os.Getenv(pointEnv)]
		if err := db.Hostwatch.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
			_, err := tx.Exec(trigger)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		engine := alert.New(db, testkit.NewClock(), testkit.NewClock(), func(string, any) {}, slog.Default())
		handler := RuleHandlers(db, func(string, any) {}, engine, testkit.NewClock(), slog.Default())["updateAlertRule"]
		r := httptest.NewRequest(http.MethodPatch, "/", strings.NewReader(`{"enabled":false}`))
		r.SetPathValue("rule_id", ruleOffline)
		fmt.Println("patching")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		fmt.Println("answered", rec.Code, rec.Body)
		return
	}
	for _, point := range []string{"halfway", "written"} {
		w := newRuleWorld(t)
		w.fiftyIncidents(t, ruleOffline)
		w.db.Close()
		child := exec.Command(os.Args[0], "-test.run=^TestFR_ALERT_16_L1_04_KilledWhileSwitchingARuleOff$")
		child.Env = append(os.Environ(), env+"="+w.dbDir, pointEnv+"="+point)
		out, err := child.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := child.Start(); err != nil {
			t.Fatal(err)
		}
		lines := bufio.NewScanner(out)
		if !lines.Scan() || lines.Text() != "patching" {
			t.Fatal(point, lines.Text())
		}
		answered := make(chan string, 1)
		go func() {
			lines.Scan()
			answered <- lines.Text()
		}()
		select {
		case got := <-answered:
			t.Fatal(point, "the child did not stay inside the transaction:", got)
		case <-time.After(2 * time.Second):
		}
		child.Process.Kill()
		child.Wait()
		db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: w.dbDir, Readers: 2})
		if err != nil {
			t.Fatal(point, err)
		}
		w.db = db
		if got := w.incidentStates(t); !slices.Equal(got, []string{"ack - 0100 25", "open - 0100 25"}) {
			t.Error(point, "incidents", got)
		}
		if got := w.strings(t, "SELECT enabled || ' ' || (SELECT count(*) FROM incident_events) FROM alert_rules WHERE id = '"+ruleOffline+"'"); got[0] != "1 0" {
			t.Error(point, got)
		}
		db.Close()
	}
}

func TestFR_ALERT_15_1_2_3_L1_06_PreviewListsTheHostsOverTheLine(t *testing.T) {
	w := newRuleWorld(t)
	group := w.group(t, "db")
	token, grouped := w.invite(t, ""), w.invite(t, group.ID)
	enroll := func(secret, name string) string { return w.enroll(t, secret, name).HostID }
	hot, calm, paused, gone, stale, bare := enroll(grouped, "hot"), enroll(token, "calm"), enroll(token, "paused"), enroll(token, "gone"), enroll(token, "stale"), enroll(token, "bare")
	enroll(token, "new")
	sample := func(id string, cpu float64, available, used int64, disks bool) {
		t.Helper()
		if err := w.push(t, id, func(p *proto.PushRequest) {
			s := &p.Samples[0]
			total := int64(1000)
			s.CPUPct, s.MemTotalBytes, s.MemAvailableBytes = &cpu, &total, &available
			s.Disks = []proto.Disk{{Mount: "/", TotalBytes: 100, UsedBytes: &used}}
			if !disks {
				s.Disks = nil
			}
		}); err != nil {
			t.Fatal(err)
		}
	}
	sample(gone, 99, 10, 99, true)
	w.clock.Advance(5 * time.Minute)
	sample(stale, 99, 10, 99, true)
	w.clock.Advance(11 * time.Minute)
	if err := w.push(t, stale, func(p *proto.PushRequest) { p.Samples = nil }); err != nil {
		t.Fatal(err)
	}
	sample(hot, 91, 50, 95, true)
	sample(calm, 90, 100, 70, true)
	sample(paused, 99, 10, 99, true)
	sample(bare, 20, 900, 0, false)
	w.patch(t, paused, `{"paused":true}`, 200)

	preview := func(body string) string {
		t.Helper()
		w.clock.Advance(time.Second)
		rec := w.call(t, "/api/v1/alert-rules/preview", request{method: "POST", body: body, as: w.viewer})
		if rec.Code != 200 {
			t.Fatal(body, rec.Code, rec.Body)
		}
		var out struct {
			FiringNow []firingHost `json:"firing_now"`
			Empty     bool         `json:"no_hosts_in_scope"`
		}
		var keys map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if json.Unmarshal(rec.Body.Bytes(), &keys); len(keys) != 2 {
			t.Error("v0.1 answers firing_now and no_hosts_in_scope only", rec.Body)
		}
		got := fmt.Sprint(out.Empty)
		for _, f := range out.FiringNow {
			got += fmt.Sprint(" ", f.Host.Name, "=", f.Value)
		}
		return got
	}
	metric := func(name, op, threshold, scope string) string {
		return `{"kind":"metric_threshold","params":{"metric":"` + name + `","operator":"` + op + `","threshold":` + threshold + `}` + scope + `}`
	}
	page := into[listPage[struct {
		Name   string
		Paused bool
		Latest *struct {
			CPU  *float64 `json:"cpu_pct"`
			Disk *float64 `json:"disk_used_pct"`
		}
	}]](t, w.get(t, "/api/v1/hosts", "/api/v1/hosts?sort=name", w.viewer), 200)
	var byHand []string
	for _, h := range page.Items {
		if !h.Paused && h.Latest != nil && h.Latest.CPU != nil && *h.Latest.CPU > 50 {
			byHand = append(byHand, fmt.Sprint(h.Name, "=", *h.Latest.CPU))
		}
	}
	for body, want := range map[string]string{
		metric("cpu", "above", "50", ""):                                                                                           "false " + strings.Join(byHand, " "),
		metric("cpu", "above", "90", ""):                                                                                           "false hot=91",
		metric("disk", "above", "70", ""):                                                                                          "false hot=95",
		metric("disk", "above", "69", ""):                                                                                          "false calm=70 hot=95",
		metric("mem_available", "below", "10", ""):                                                                                 "false hot=5",
		metric("mem_available", "below", "11", ""):                                                                                 "false calm=10 hot=5",
		metric("cpu", "above", "50", `,"scope":{"type":"group","id":"`+group.ID+`"}`):                                              "false hot=91",
		metric("cpu", "above", "50", `,"scope":{"type":"host","id":"`+calm+`"}`):                                                   "false calm=90",
		metric("cpu", "above", "1", `,"scope":{"type":"host","id":"`+stale+`"}`):                                                   "false",
		metric("disk", "above", "1", `,"scope":{"type":"host","id":"`+bare+`"}`):                                                   "false",
		metric("cpu", "above", "1", `,"scope":{"type":"host","id":"`+gone+`"}`):                                                    "false",
		metric("cpu", "above", "1", `,"scope":{"type":"host","id":"`+paused+`"}`):                                                  "false",
		metric("cpu", "above", "1", `,"scope":{"type":"host","id":"hst_00000000000000000000000000"}`):                              "true",
		metric("cpu", "above", "1", `,"scope":{"type":"group","id":"grp_00000000000000000000000000"}`):                             "true",
		`{"kind":"host_offline","params":{}}`:                                                                                      "false",
		`{"kind":"host_rebooted","params":{}}`:                                                                                     "false",
		`{"kind":"disk_forecast","params":{}}`:                                                                                     "false",
		`{"kind":"check_failing","params":{},"scope":{"type":"check","id":"chk_00000000000000000000000000"}}`:                      "false",
		`{"kind":"cert_expiry","params":{}}`:                                                                                       "false",
		`{"kind":"backup_stale","params":{}}`:                                                                                      "false",
		`{"kind":"metric_threshold","params":{"metric":"cpu","operator":"above","threshold":90},"urgency":"wake","for_seconds":0}`: "false hot=91",
	} {
		if got := preview(body); got != want {
			t.Error(body, "got", got, "want", want)
		}
	}
	if len(byHand) != 2 {
		t.Fatal("the hand count is off", byHand)
	}
	for body, want := range map[string]int{
		`{"kind":"metric_threshold"}`: 422, `{"params":{}}`: 422, `{"kind":"load","params":{}}`: 422,
		`{"kind":"metric_threshold","params":{"metric":"cpu","operator":"above","threshold":101}}`: 422,
		`{"kind":"host_offline","params":{},"scope":{"type":"hub"}}`:                               422,
		`{"kind":"host_offline","params":{},"for_seconds":7201}`:                                   422,
		`{"kind":"host_offline","params":{},"urgency":"soon"}`:                                     422,
		`{"kind":"host_offline","params":{},"name":"x"}`:                                           400,
	} {
		w.clock.Advance(time.Second)
		if rec := w.call(t, "/api/v1/alert-rules/preview", request{method: "POST", body: body, as: w.admin}); rec.Code != want {
			t.Error(body, rec.Code, rec.Body)
		}
	}
	if len(w.published()) != 0 {
		t.Error("a preview published an event")
	}
}

func TestFR_ALERT_01_2_L1_07_ScopesMustExistAndSurviveDeletion(t *testing.T) {
	w := newRuleWorld(t)
	group := w.group(t, "db")
	host := w.enroll(t, w.invite(t, ""), "edge").HostID
	check := "chk_00000000000000000000000001"
	w.exec(t, "INSERT INTO checks (id, name, type, target) VALUES (?, 'c', 'tcp', 'example.test:443')", check)
	scoped := func(kind, scope, id string) string {
		return `{"name":"` + kind + scope + `","kind":"` + kind + `","urgency":"log","scope":{"type":"` + scope + `","id":"` + id + `"}}`
	}
	for scope, id := range map[string]string{"group": "grp_", "host": "hst_", "check": "chk_"} {
		w.refused(t, "POST", "", scoped("check_failing", scope, id+strings.Repeat("0", 26)), "422 validation_failed scope.id")
	}
	w.refused(t, "PATCH", ruleDisk, `{"scope":{"type":"host","id":"`+group.ID+`"}}`, "422 validation_failed scope.id")
	byGroup := w.createRule(t, scoped("host_offline", "group", group.ID))
	byHost := w.createRule(t, scoped("host_offline", "host", host))
	byCheck := w.createRule(t, scoped("check_failing", "check", check))
	for _, r := range []ruleView{byGroup, byHost, byCheck} {
		if r.Status.Health != "ok" || !r.Enabled {
			t.Fatal(asText(r))
		}
	}
	open := w.ruleIncident(t, "g", byGroup.ID, "open", w.clock.Now())
	other := w.ruleIncident(t, "c", byCheck.ID, "open", w.clock.Now())
	w.send(t, "DELETE", "/api/v1/groups/{group_id}", "/api/v1/groups/"+group.ID, "", 204)
	w.send(t, "DELETE", "/api/v1/hosts/{host_id}", "/api/v1/hosts/"+host, "", 204)
	w.exec(t, "DELETE FROM checks WHERE id = ?", check)
	state := w.strings(t, "SELECT id || ' ' || status || ' ' || coalesce(resolve_reason, '-') FROM incidents ORDER BY id")
	if !slices.Equal(state, []string{other + " open -", open + " resolved rule_disabled"}) {
		t.Error(state)
	}
	for rule, message := range map[string]string{byGroup.ID: "scope group deleted", byHost.ID: "scope host deleted", byCheck.ID: "scope check deleted"} {
		got := w.rule(t, rule)
		if got.Enabled || got.Status.State != "off" || got.Status.Health != "broken" || *got.Status.HealthMessage != message {
			t.Error(asText(got))
		}
		w.refused(t, "PATCH", rule, `{"enabled":true}`, "422 validation_failed scope.id")
		if renamed := w.patchRule(t, rule, `{"name":"still `+message+`"}`, 200); renamed.Status.Health != "broken" {
			t.Error(asText(renamed))
		}
	}
	w.clock.Advance(time.Second)
	rec := w.call(t, "/api/v1/alert-rules/preview", request{method: "POST", as: w.viewer,
		body: `{"kind":"host_offline","params":{},"scope":{"type":"host","id":"` + host + `"}}`})
	if !strings.Contains(rec.Body.String(), `"no_hosts_in_scope":true`) {
		t.Error(rec.Body)
	}
	fixed := w.patchRule(t, byHost.ID, `{"scope":{"type":"all"},"enabled":true}`, 200)
	if !fixed.Enabled || fixed.Status.Health != "ok" || fixed.Status.HealthMessage != nil || fixed.Scope.ID != nil {
		t.Error(asText(fixed))
	}
}

func TestFR_AUTH_08_L1_08_ConcurrentAdminsKeepBothChangesAndReadersCannotWrite(t *testing.T) {
	w := newRuleWorld(t)
	w.addUser(t, "bea@example.test", "admin")
	bea := w.logIn(t, "bea@example.test", password)
	for i := range 20 {
		var wg sync.WaitGroup
		for as, body := range map[cred]string{
			w.admin: fmt.Sprintf(`{"name":"n%d","params":{"threshold":%d}}`, i, 80+i),
			bea:     fmt.Sprintf(`{"runbook":"r%d","params":{"clear_threshold":%d}}`, i, 50+i),
		} {
			wg.Go(func() {
				if rec := w.do(request{method: "PATCH", url: "/api/v1/alert-rules/" + ruleDisk, body: body, as: as}); rec.Code != 200 {
					t.Error(rec.Code, rec.Body)
				}
			})
		}
		wg.Wait()
		got := w.rule(t, ruleDisk)
		want := fmt.Sprintf(`n%d r%d {"clear_threshold":%d,"metric":"disk","operator":"above","recover_for_seconds":120,"threshold":%d}`, i, i, 50+i, 80+i)
		if text := got.Name + " " + got.Runbook + " " + asText(got.Params); text != want {
			t.Fatal("a change was lost:", text, "want", want)
		}
	}
	before := w.ruleRows(t)
	for _, as := range []cred{w.viewer, w.tokenFor(t, w.admin, "read")} {
		for _, r := range []request{{method: "POST", url: "/api/v1/alert-rules", body: `{"name":"x","kind":"host_rebooted"}`},
			{method: "PATCH", url: "/api/v1/alert-rules/" + ruleDisk, body: `{"name":"x"}`},
			{method: "DELETE", url: "/api/v1/alert-rules/" + ruleDisk}} {
			r.as = as
			if rec := w.do(r); rec.Code != 403 {
				t.Error(r.method, rec.Code, rec.Body)
			}
		}
		if rec := w.do(request{method: "GET", url: "/api/v1/alert-rules", as: as}); rec.Code != 200 {
			t.Error(rec.Code)
		}
	}
	if !slices.Equal(before, w.ruleRows(t)) {
		t.Error("a reader changed a rule")
	}
}

func TestFR_AUTH_09_L1_10_EveryChangeLeavesOneAuditRowAndOneRuleEvent(t *testing.T) {
	w := newRuleWorld(t)
	channel := w.channel(t, "a", `[]`)
	w.ruleAudit(t)
	rule := w.createRule(t, `{"name":"mine","kind":"host_offline","channel_ids":["`+channel+`"]}`)
	id := `rule.state_changed {"rule_id":"` + rule.ID + `","state":`
	check := func(events []string, audit ...string) {
		t.Helper()
		if got := w.ruleAudit(t); !slices.Equal(got, audit) {
			t.Error("audit", got, "want", audit)
		}
		if got := w.published(); !slices.Equal(got, events) {
			t.Error("events", got, "want", events)
		}
	}
	check([]string{id + `"ok"}`}, `alert_rule.create 1 alert_rule {"fields":["channel_ids","name"],"kind":"host_offline"}`)
	w.patchRule(t, rule.ID, `{"name":"mine","for_seconds":180,"channel_ids":["`+channel+`"],"params":{},"scope":{"type":"all"}}`, 200)
	check(nil)
	w.patchRule(t, rule.ID, `{"name":"mine","urgency":"today","for_seconds":60}`, 200)
	check([]string{id + `"ok"}`}, `alert_rule.update 1 alert_rule {"fields":["for_seconds","urgency"],"incidents_closed":0}`)
	other := w.channel(t, "b", `[]`)
	w.patchRule(t, rule.ID, `{"channel_ids":["`+other+`","`+channel+`"]}`, 200)
	check([]string{id + `"ok"}`}, `alert_rule.update 1 alert_rule {"channel_ids":["`+other+`","`+channel+`"],"fields":["channel_ids"],"incidents_closed":0}`)
	w.patchRule(t, rule.ID, `{"channel_ids":["`+channel+`","`+other+`"]}`, 200)
	check(nil)
	w.patchRule(t, rule.ID, `{"enabled":false,"runbook":"x","notify_on_clear":false,"ignore_no_data":true,"remind_every_seconds":600}`, 200)
	check([]string{id + `"off"}`}, `alert_rule.update 1 alert_rule {"enabled":false,"fields":["enabled","ignore_no_data","notify_on_clear","remind_every_seconds","runbook"],"incidents_closed":0}`)
	w.patchRule(t, rule.ID, `{"enabled":true}`, 200)
	check([]string{id + `"ok"}`}, `alert_rule.update 1 alert_rule {"enabled":true,"fields":["enabled"],"incidents_closed":0}`)
	w.send(t, "DELETE", "/api/v1/alert-rules/{rule_id}", "/api/v1/alert-rules/"+rule.ID, "", 204)
	check([]string{id + `"off"}`}, `alert_rule.delete 1 alert_rule {"incidents_closed":0,"name":"mine"}`)

	w.ruleIncident(t, "a", ruleOffline, "open", w.clock.Now())
	w.patchRule(t, ruleOffline, `{"enabled":false}`, 200)
	events := w.published()
	for _, e := range events {
		name, body, _ := strings.Cut(e, " ")
		var value any
		if err := json.Unmarshal([]byte(body), &value); err != nil {
			t.Fatal(err)
		}
		schema := map[string]string{"incident.changed": "StreamIncidentChanged", "rule.state_changed": "StreamRuleStateChanged"}[name]
		if err := contract.Components.Schemas[schema].Value.VisitJSON(value, openapi3.VisitAsResponse()); err != nil {
			t.Error(e, err)
		}
		if extra := testkit.Unwritten(value, contract.Components.Schemas[schema].Value); len(extra) > 0 {
			t.Error(e, "fields the contract does not name", extra)
		}
	}
	if len(events) != 2 {
		t.Error(events)
	}
}

func TestFR_ALERT_01_03_A1_ABrokenRuleCanBeSwitchedRenamedAndRepaired(t *testing.T) {
	w := newRuleWorld(t)
	for id, data := range map[string]string{ruleCheck: `{"fail_count":"3"}`, ruleDisk: `{"metric":"disk","threshold":90}`, ruleCPU: `{}`} {
		w.exec(t, "UPDATE alert_rules SET params_json = ? WHERE id = ?", data, id)
	}
	stored := func(id string) string {
		return w.strings(t, "SELECT params_json || ' ' || health FROM alert_rules WHERE id = '"+id+"'")[0]
	}
	for _, body := range []string{`{"name":"Checks"}`, `{"enabled":false}`, `{"enabled":true}`} {
		if got := w.patchRule(t, ruleCheck, body, 200); asText(got.Params) != "{}" || got.Status.Health != "broken" {
			t.Error(body, asText(got))
		}
		if got := stored(ruleCheck); got != `{"fail_count":"3"} ok` {
			t.Error(body, "rewrote the row", got)
		}
	}
	got := w.patchRule(t, ruleCheck, `{"params":{"consecutive_failures":3}}`, 200)
	if asText(got.Params) != `{"consecutive_failures":3,"recover_passes":2}` || got.Status.Health != "ok" || got.Status.HealthMessage != nil {
		t.Error(asText(got))
	}
	if got := stored(ruleCheck); got != `{"fail_count":3,"recover_count":2} ok` {
		t.Error(got)
	}
	w.refused(t, "PATCH", ruleDisk, `{"params":{"threshold":95}}`, "422 invalid_params params.metric params.operator")
	w.refused(t, "PATCH", ruleCPU, `{"params":{}}`, "422 invalid_params params.metric params.operator params.threshold")
	repaired := w.patchRule(t, ruleDisk, `{"params":{"metric":"disk","operator":"above","threshold":95}}`, 200)
	if repaired.Status.Health != "ok" || !strings.Contains(asText(repaired.Params), `"threshold":95`) {
		t.Error(asText(repaired))
	}
	w.ruleAudit(t)
	w.send(t, "DELETE", "/api/v1/alert-rules/{rule_id}", "/api/v1/alert-rules/"+ruleCPU, "", 204)
}

func TestFR_ALERT_16_FR_HOST_07_P2_1_DeletingAHostClosesTheIncidentsOfTheRulesScopedToIt(t *testing.T) {
	w := newRuleWorld(t)
	w.channel(t, "a", `["wake"]`)
	token := w.invite(t, "")
	gone, kept := w.enroll(t, token, "gone").HostID, w.enroll(t, token, "kept").HostID
	scoped := func(kind, host string) string {
		return w.createRule(t, `{"name":"`+kind+host+`","kind":"`+kind+`","scope":{"type":"host","id":"`+host+`"}}`).ID
	}
	offline, checks, other := scoped("host_offline", gone), scoped("check_failing", gone), scoped("host_offline", kept)
	closed := []string{w.ruleIncident(t, "a", offline, "open", w.clock.Now()), w.ruleIncident(t, "b", checks, "ack", w.clock.Now())}
	w.exec(t, "UPDATE incidents SET host_id = ? WHERE id = ?", gone, closed[0])
	left := []string{w.ruleIncident(t, "c", other, "open", w.clock.Now()), w.ruleIncident(t, "d", ruleOffline, "open", w.clock.Now())}
	w.send(t, "DELETE", "/api/v1/hosts/{host_id}", "/api/v1/hosts/"+gone, "", 204)
	got := w.strings(t, "SELECT id || ' ' || status || ' ' || coalesce(resolve_reason, '-') FROM incidents ORDER BY id")
	want := []string{closed[0] + " resolved host_deleted", closed[1] + " resolved rule_disabled", left[0] + " open -", left[1] + " open -"}
	if !slices.Equal(got, want) {
		t.Error(got, "want", want)
	}
}

func TestFR_AUTH_09_FR_ALERT_16_P3_1_ATokenThatSwitchesARuleOffIsNamedAndTheHostOfEachIncidentIsSent(t *testing.T) {
	w := newRuleWorld(t)
	host := w.enroll(t, w.invite(t, ""), "edge").HostID
	incident := w.ruleIncident(t, "a", ruleOffline, "open", w.clock.Now())
	w.exec(t, "UPDATE incidents SET host_id = ? WHERE id = ?", host, incident)
	token := w.tokenFor(t, w.admin, "write")
	w.ruleAudit(t)
	w.clock.Advance(time.Second)
	rec := w.call(t, "/api/v1/alert-rules/{rule_id}", request{method: "PATCH", url: "/api/v1/alert-rules/" + ruleOffline, body: `{"enabled":false}`, as: token})
	if rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body)
	}
	if got := w.ruleAudit(t); !slices.Equal(got, []string{`alert_rule.update 1 alert_rule {"enabled":false,"fields":["enabled"],"incidents_closed":1}`}) {
		t.Error("audit", got)
	}
	want := `incident.changed {"incident_id":"` + incident + `","change":"resolved","status":"resolved","severity":"crit","host_id":"` + host + `","check_id":null}`
	if got := w.published(); len(got) != 2 || got[0] != want {
		t.Error(got, "want", want)
	}
	label := w.strings(t, "SELECT actor_label FROM incident_events")[0]
	if !strings.HasPrefix(label, "token:hwt_") {
		t.Error("the timeline does not name the token", label)
	}
}

func TestFR_ALERT_16_P3_2_SwitchingARuleOffForgetsItsManualLatches(t *testing.T) {
	w := newRuleWorld(t)
	latched := w.ruleIncident(t, "a", ruleOffline, "resolved", w.clock.Now())
	other := w.ruleIncident(t, "b", ruleCPU, "resolved", w.clock.Now())
	w.exec(t, "UPDATE incidents SET resolve_reason = 'manual', manual_latch = 1")
	latches := func() []string {
		return w.strings(t, "SELECT id || ' ' || manual_latch FROM incidents ORDER BY id")
	}
	w.patchRule(t, ruleOffline, `{"name":"Down"}`, 200)
	if got := latches(); !slices.Equal(got, []string{latched + " 1", other + " 1"}) {
		t.Fatal("a rename cleared a latch", got)
	}
	for _, body := range []string{`{"enabled":false}`, `{"enabled":true}`} {
		w.patchRule(t, ruleOffline, body, 200)
		if got := latches(); !slices.Equal(got, []string{latched + " 0", other + " 1"}) {
			t.Error(body, got)
		}
	}
}
