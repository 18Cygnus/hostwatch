package api

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/alert"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/readmodel"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const (
	ruleOffline = "rul_01JFSEED000000000000000001"
	ruleCheck   = "rul_01JFSEED000000000000000002"
	ruleFill    = "rul_01JFSEED000000000000000003"
	ruleDisk    = "rul_01JFSEED000000000000000004"
	ruleBackup  = "rul_01JFSEED000000000000000006"
	ruleCPU     = "rul_01JFSEED000000000000000007"
	ruleRAM     = "rul_01JFSEED000000000000000009"
)

type ruleWorld struct {
	*fleet
	mu     sync.Mutex
	events []string
}

func newRuleWorld(t *testing.T) *ruleWorld {
	t.Helper()
	w := &ruleWorld{fleet: newFleet(t)}
	log := slog.New(slog.NewTextHandler(lockedWriter{w.logs, make(chan struct{}, 1)}, nil))
	w.engine = alert.New(w.db, w.clock, w.clock, w.publish, log)
	w.wire(log)
	return w
}

func (w *ruleWorld) wire(log *slog.Logger) {
	handlers := AccountHandlers(w.auth, w.clock, log)
	maps.Copy(handlers, InventoryHandlers(w.db, w.agents, w.engine, w.clock, log))
	maps.Copy(handlers, RuleHandlers(w.db, w.publish, w.engine, w.clock, log))
	maps.Copy(handlers, IncidentHandlers(w.db, w.auth, w.engine, w.clock, log))
	maps.Copy(handlers, SilenceHandlers(w.db, w.auth, func() {}, w.clock, log))
	production := maps.Clone(classes)
	for name, class := range production {
		class.burst = 1 << 20
		classes[name] = class
	}
	w.handler = w.serve(log, handlers)
	maps.Copy(classes, production)
}

func (w *ruleWorld) publish(name string, data any) {
	body, err := json.Marshal(data)
	if err != nil {
		panic(err)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.events = append(w.events, name+" "+string(body))
}

func (w *ruleWorld) published() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := w.events
	w.events = nil
	return out
}

func (w *ruleWorld) rule(t *testing.T, id string) ruleView {
	t.Helper()
	return into[ruleView](t, w.get(t, "/api/v1/alert-rules/{rule_id}", "/api/v1/alert-rules/"+id, w.viewer), 200)
}

type ruleList struct {
	Items      []ruleView  `json:"items"`
	NextCursor *string     `json:"next_cursor"`
	Summary    ruleSummary `json:"summary"`
}

func (w *ruleWorld) list(t *testing.T, query string) ruleList {
	t.Helper()
	return into[ruleList](t, w.get(t, "/api/v1/alert-rules", "/api/v1/alert-rules?"+query, w.viewer), 200)
}

func ruleNames(views []ruleView) (out []string) {
	for _, r := range views {
		out = append(out, r.Name)
	}
	return out
}

func asText(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(data)
}

func TestFR_ALERT_02_1_L1_01_ANewHubListsTheRulesOfThePRDTable(t *testing.T) {
	w := newRuleWorld(t)
	got := []string{}
	list := w.list(t, "")
	for _, r := range list.Items {
		got = append(got, fmt.Sprint(r.Name, " | ", r.Kind, " ", r.Urgency, " ", r.Enabled, " for=", r.ForSeconds, " ",
			asText(r.Params), " ", r.Scope.Type, " channels=", len(r.Channels), " ", r.Status.State, " system=", r.IsSystem))
	}
	slices.Sort(got)
	want := []string{
		`Backup stale | backup_stale today true for=0 {"max_age_hours":36} hub channels=0 ok system=true`,
		`CPU busy | metric_threshold log true for=600 {"clear_threshold":75,"metric":"cpu","operator":"above","recover_for_seconds":120,"threshold":85} all channels=0 ok system=false`,
		`Disk almost full | metric_threshold today true for=120 {"clear_threshold":80,"metric":"disk","operator":"above","recover_for_seconds":120,"threshold":90} all channels=0 ok system=false`,
		`Disk will fill | disk_forecast wake true for=300 {"fills_within_hours":4,"only_above_pct":70} all channels=0 ok system=false`,
		`Host offline | host_offline wake true for=180 {} all channels=0 ok system=false`,
		`Host rebooted | host_rebooted log true for=0 {"uptime_below_seconds":180} all channels=0 ok system=false`,
		`RAM running out | metric_threshold today false for=300 {"clear_threshold":15,"metric":"mem_available","operator":"below","recover_for_seconds":120,"threshold":10} all channels=0 off system=false`,
		`TLS certificate expiring | cert_expiry today true for=0 {"days_below":14} all channels=0 ok system=false`,
		`Uptime check failing | check_failing wake true for=0 {"consecutive_failures":2,"recover_passes":2} all channels=0 ok system=false`,
	}
	if !slices.Equal(got, want) {
		t.Fatalf("rules:\n%s", strings.Join(got, "\n"))
	}
	if list.Summary != (ruleSummary{Total: 9, Off: 1}) {
		t.Error(list.Summary)
	}
	w.exec(t, "UPDATE backup_settings SET stale_after_hours = 48")
	if p := asText(w.rule(t, ruleBackup).Params); p != `{"max_age_hours":48}` {
		t.Error("the backup rule does not show the backup setting", p)
	}
}

func TestFR_ALERT_02_L1_05_PresetsAreTheSeededRulesAndTheUnavailableOnes(t *testing.T) {
	w := newRuleWorld(t)
	if err := w.db.Hostwatch.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
		return storeconfig.CompleteSetup(t.Context(), tx, hubURL, "Asia/Jakarta", w.clock.Now())
	}); err != nil {
		t.Fatal(err)
	}
	out := into[struct {
		Items []presetView `json:"items"`
	}](t, w.get(t, "/api/v1/alert-rules/presets", "", w.viewer), 200)
	var missing []string
	for _, p := range out.Items {
		if !p.Available {
			if p.UnavailableReason == nil || p.InstalledRuleID != nil || p.Rule != nil {
				t.Error(asText(p))
			}
			missing = append(missing, p.Name)
			continue
		}
		seeded := w.rule(t, *p.InstalledRuleID)
		got := asText([]any{p.Rule.Name, p.Rule.Kind, p.Rule.Urgency, p.DefaultEnabled, p.Rule.Scope, p.Rule.Params, p.Rule.ForSeconds,
			p.Rule.RemindEverySeconds, p.Rule.NotifyOnClear, p.Rule.IgnoreNoData, p.Rule.Runbook, p.Key})
		want := asText([]any{seeded.Name, seeded.Kind, seeded.Urgency, seeded.Enabled, seeded.Scope, seeded.Params, seeded.ForSeconds,
			seeded.RemindEverySeconds, seeded.NotifyOnClear, seeded.IgnoreNoData, seeded.Runbook, *seeded.PresetKey})
		if got != want || p.UnavailableReason != nil {
			t.Errorf("preset %s:\n got %s\nwant %s", p.Key, got, want)
		}
		stored := w.strings(t, "SELECT safety || ' ' || params_json FROM alert_rules WHERE preset_key = '"+p.Key+"'")
		for _, preset := range presetsByKey(p.Key) {
			if stored[0] != fmt.Sprint(map[bool]int{true: 1}[preset.Safety], " ", preset.Params) {
				t.Error(p.Key, "seeded", stored[0], "preset", preset.Safety, preset.Params)
			}
		}
	}
	if want := []string{"Drive or RAID failing", "Container restart loop", "Out-of-memory kill", "Backup missed twice", "Too hot"}; !slices.Equal(missing, want) {
		t.Error(missing)
	}
	if len(out.Items) != 14 {
		t.Error(len(out.Items))
	}
	w.exec(t, "DELETE FROM alert_rules WHERE preset_key = 'cpu_busy'")
	for _, p := range into[struct{ Items []presetView }](t, w.get(t, "/api/v1/alert-rules/presets", "", w.viewer), 200).Items {
		if p.Key == "cpu_busy" && p.InstalledRuleID != nil {
			t.Error("a deleted preset still counts as installed")
		}
	}
}

func TestFR_ALERT_01_ListFiltersSortsAndPages(t *testing.T) {
	w := newRuleWorld(t)
	w.ruleIncident(t, "a", ruleCPU, "open", w.clock.Now().Add(-time.Hour))
	all := ruleNames(w.list(t, "").Items)
	want := []string{"CPU busy", "Disk will fill", "Host offline", "Uptime check failing", "Backup stale", "Disk almost full",
		"RAM running out", "TLS certificate expiring", "Host rebooted"}
	if !slices.Equal(all, want) {
		t.Fatal(all)
	}
	var paged []string
	for query := "limit=4"; ; {
		page := w.list(t, query)
		paged = append(paged, ruleNames(page.Items)...)
		if page.Summary.Total != 9 {
			t.Fatal(page.Summary)
		}
		if page.NextCursor == nil {
			break
		}
		query = "limit=4&cursor=" + url.QueryEscape(*page.NextCursor)
	}
	if !slices.Equal(paged, want) {
		t.Fatal(paged)
	}
	for query, names := range map[string][]string{
		"state=off": {"RAM running out"}, "state=firing": {"CPU busy"}, "state=muted": nil, "state=pending": nil,
		"urgency=log": {"CPU busy", "Host rebooted"}, "q=DISK": {"Disk will fill", "Disk almost full"}, "q=disk&urgency=today": {"Disk almost full"},
	} {
		if got := ruleNames(w.list(t, query).Items); !slices.Equal(got, names) {
			t.Error(query, got)
		}
	}
	for _, query := range []string{"state=asleep", "urgency=soon", "limit=0", "cursor=***"} {
		if rec := w.get(t, "/api/v1/alert-rules", "/api/v1/alert-rules?"+query, w.viewer); rec.Code != 400 {
			t.Error(query, rec.Code, rec.Body)
		}
	}
}

func (w *ruleWorld) ruleIncident(t *testing.T, key, ruleID, status string, opened time.Time) string {
	t.Helper()
	id := "inc_" + strings.Repeat("0", 26-len(key)) + strings.ToUpper(key)
	var resolved, reason, acked any
	switch status {
	case "resolved":
		resolved, reason = opened.Add(time.Minute).Unix(), "recovered"
	case "ack":
		acked = opened.Unix()
	}
	w.exec(t, `INSERT INTO incidents (id, rule_id, rule_name, rule_kind, urgency, severity, dedup_key, subject_type, host_name, status,
			title, opened_at, resolved_at, resolve_reason, acked_at, observed_value, next_repeat_at, held_since)
		SELECT ?, id, name, kind, urgency, iif(urgency = 'wake', 'crit', 'warn'), ? , 'host', 'edge', ?, 't', ?, ?, ?, ?, 91.5, ?, ?
		FROM alert_rules WHERE id = ?`, id, key, status, opened.Unix(), resolved, reason, acked, opened.Unix(), opened.Unix(), ruleID)
	return id
}

func TestFR_ALERT_01_RuleStatusAndHistoryComeFromIncidentsAndSilences(t *testing.T) {
	w := newRuleWorld(t)
	now := w.clock.Now()
	hostID := w.enroll(t, w.invite(t, ""), "edge").HostID
	open := w.ruleIncident(t, "a", ruleOffline, "open", now.Add(-time.Hour))
	w.exec(t, `INSERT INTO notification_channels (id, name, type, config_enc, key_id) VALUES ('chn_00000000000000000000000001', 'phone', 'ntfy', x'00', 'k')`)
	w.exec(t, `INSERT INTO alert_rule_channels (rule_id, channel_id) VALUES (?, 'chn_00000000000000000000000001')`, ruleOffline)
	w.ruleIncident(t, "b", ruleOffline, "resolved", now.Add(-26*time.Hour))
	w.ruleIncident(t, "c", ruleOffline, "resolved", now.Add(-8*24*time.Hour))
	past := w.ruleIncident(t, "e", ruleOffline, "resolved", now.Add(-48*time.Hour))
	w.exec(t, `INSERT INTO incident_events (id, incident_id, type, text, meta_json) VALUES (?, ?, 'held_back', 'h', ?)`,
		"iev_00000000000000000000000003", past, `{"rule_id":"`+ruleDisk+`","rule_name":"Disk","host_id":"`+hostID+`"}`)
	w.ruleIncident(t, "g", ruleDisk, "open", now.Add(-9*24*time.Hour))
	if s := w.rule(t, ruleDisk).Status; s.State != "firing" || len(s.Firing) != 1 || len(s.FiredSlots7d) != 0 {
		t.Error("an incident open for longer than the strip", asText(s))
	}
	w.exec(t, `INSERT INTO incident_events (id, incident_id, type, text, meta_json) VALUES (?, ?, 'held_back', 'h', ?), (?, ?, 'held_back', 'h', ?)`,
		"iev_00000000000000000000000001", open, `{"rule_id":"`+ruleCPU+`","rule_name":"CPU busy","host_id":"`+hostID+`"}`,
		"iev_00000000000000000000000002", open, `{}`)

	offline := w.rule(t, ruleOffline)
	if got := asText(offline.Channels); got != `[{"id":"chn_00000000000000000000000001","name":"phone","type":"ntfy"}]` {
		t.Error(got)
	}
	s := offline.Status
	if s.State != "firing" || s.Health != "ok" || s.HealthMessage != nil || s.MutedUntil != nil {
		t.Fatal(asText(s))
	}
	if len(s.Firing) != 1 || s.Firing[0].IncidentID != open || s.Firing[0].SubjectName != "edge" || s.Firing[0].SubjectType != "host" ||
		!s.Firing[0].Since.Equal(now.Add(-time.Hour)) || *s.Firing[0].Value != 91.5 {
		t.Error(asText(s.Firing))
	}
	if !s.LastFiredAt.Equal(now.Add(-time.Hour)) || !slices.Equal(s.FiredSlots7d, []int{19, 23, 27}) {
		t.Error(s.LastFiredAt, s.FiredSlots7d)
	}
	if got := asText(s.Suppressed); got != `[{"rule_id":"`+ruleCPU+`","rule_name":"CPU busy","host":{"id":"`+hostID+`","name":"edge"},"check":null,"reason":"host_offline"}]` {
		t.Error(got)
	}
	if other := w.rule(t, ruleCPU).Status; other.State != "ok" || other.LastFiredAt != nil || len(other.FiredSlots7d)+len(other.Suppressed) != 0 {
		t.Error(asText(other))
	}

	history := into[struct {
		Episodes []readmodel.Episode `json:"episodes"`
		Slots    []int               `json:"fired_slots_7d"`
	}](t, w.get(t, "/api/v1/alert-rules/{rule_id}/history", "/api/v1/alert-rules/"+ruleOffline+"/history", w.viewer), 200)
	if len(history.Episodes) != 3 || history.Episodes[0].IncidentID != open || history.Episodes[0].EndedAt != nil ||
		history.Episodes[1].EndedAt == nil || !slices.Equal(history.Slots, []int{19, 23, 27}) {
		t.Error(asText(history))
	}

	w.ruleIncident(t, "f", ruleFill, "resolved", w.clock.Now().Add(3*time.Hour))
	if slots := w.rule(t, ruleFill).Status.FiredSlots7d; !slices.Equal(slots, []int{27}) {
		t.Error("an incident stamped ahead of the hub clock left the strip", slots)
	}
	until := w.clock.Now().Add(time.Hour).Unix()
	w.exec(t, `INSERT INTO silences (id, rule_id, starts_at, ends_at) VALUES ('sil_00000000000000000000000001', ?, ?, ?)`, ruleOffline, now.Unix(), until)
	w.exec(t, `INSERT INTO silences (id, rule_id, host_id, starts_at, ends_at) VALUES ('sil_00000000000000000000000002', ?, ?, ?, ?)`, ruleCPU, hostID, now.Unix(), until)
	w.exec(t, `INSERT INTO silences (id, rule_id, starts_at, ends_at, ended_at) VALUES ('sil_00000000000000000000000003', ?, ?, ?, ?)`, ruleCheck, now.Unix(), until, now.Unix())
	if s := w.rule(t, ruleOffline).Status; s.State != "muted" || s.MutedUntil.Unix() != until || len(s.Firing) != 1 {
		t.Error(asText(s))
	}
	for _, id := range []string{ruleCPU, ruleCheck} {
		if s := w.rule(t, id).Status; s.State != "ok" {
			t.Error(id, asText(s))
		}
	}
	w.clock.Advance(2 * time.Hour)
	if s := w.rule(t, ruleOffline).Status; s.State != "firing" || s.MutedUntil != nil {
		t.Error(asText(s))
	}

	w.ruleIncident(t, "d", ruleCPU, "open", w.clock.Now())
	if summary := w.list(t, "").Summary; summary != (ruleSummary{Total: 9, Firing: 3, Off: 1, LogOnlyFiring: 1}) {
		t.Error(summary)
	}
	for _, path := range []string{"/api/v1/alert-rules/{rule_id}", "/api/v1/alert-rules/{rule_id}/history"} {
		unknown := strings.Replace(path, "{rule_id}", "rul_00000000000000000000000000", 1)
		if rec := w.get(t, path, unknown, w.viewer); rec.Code != 404 || code(rec) != "not_found" {
			t.Error(path, rec.Code, rec.Body)
		}
	}
}

func presetsByKey(key string) []alert.Preset {
	p, ok := alert.PresetFor(key)
	if !ok {
		return nil
	}
	return []alert.Preset{p}
}

func TestFR_ALERT_01_A1_OneBrokenRuleIsShownAsBrokenAndTheListStillAnswers(t *testing.T) {
	w := newRuleWorld(t)
	w.exec(t, "UPDATE alert_rules SET params_json = ? WHERE id = ?", `{"fail_count":"3"}`, ruleCheck)
	w.exec(t, "UPDATE alert_rules SET params_json = ? WHERE id = ?", `{"metric":"disk","threshold":90}`, ruleDisk)
	list := w.list(t, "")
	if len(list.Items) != 9 {
		t.Fatal(len(list.Items))
	}
	for _, r := range list.Items {
		broken := r.ID == ruleCheck || r.ID == ruleDisk
		if (r.Status.Health == "broken") != broken || (asText(r.Params) == "{}") != (broken || r.ID == ruleOffline) {
			t.Error(r.Name, asText(r.Params), asText(r.Status))
		}
	}
	for _, id := range []string{ruleCheck, ruleDisk} {
		got := w.rule(t, id)
		if asText(got.Params) != "{}" || got.Status.Health != "broken" || *got.Status.HealthMessage != "invalid stored parameters" || got.Status.State != "ok" {
			t.Error(asText(got))
		}
	}
}

func TestFR_ALERT_01_08_A3_AcknowledgedCheckAndHubIncidentsCountAndASilenceEndsAtItsSecond(t *testing.T) {
	w := newRuleWorld(t)
	now := w.clock.Now()
	host := w.enroll(t, w.invite(t, ""), "edge").HostID
	check := "chk_00000000000000000000000001"
	w.exec(t, "INSERT INTO checks (id, name, type, target) VALUES (?, 'storefront', 'tcp', 'example.test:443')", check)
	acked := w.ruleIncident(t, "a", ruleOffline, "ack", now.Add(-time.Hour))
	w.exec(t, `INSERT INTO incident_events (id, incident_id, type, text, meta_json) VALUES ('iev_00000000000000000000000001', ?, 'held_back', 'h', ?)`,
		acked, `{"rule_id":"`+ruleCPU+`","rule_name":"CPU busy","host_id":"`+host+`"}`)
	onCheck := w.ruleIncident(t, "b", ruleCheck, "open", now.Add(-time.Hour))
	w.exec(t, "UPDATE incidents SET subject_type = 'check', check_id = ?, check_name = 'storefront', host_name = NULL WHERE id = ?", check, onCheck)
	onHub := w.ruleIncident(t, "c", ruleBackup, "open", now.Add(-time.Hour))
	w.exec(t, "UPDATE incidents SET subject_type = 'hub', host_name = NULL WHERE id = ?", onHub)

	got := w.rule(t, ruleOffline).Status
	if got.State != "firing" || len(got.Firing) != 1 || len(got.Suppressed) != 1 {
		t.Error("an acknowledged incident", asText(got))
	}
	for rule, want := range map[string]string{ruleCheck: "check " + check + " storefront", ruleBackup: "hub - Hub"} {
		firing := w.rule(t, rule).Status.Firing
		if len(firing) != 1 {
			t.Fatal(rule, asText(firing))
		}
		id := "-"
		if firing[0].SubjectID != nil {
			id = *firing[0].SubjectID
		}
		if text := firing[0].SubjectType + " " + id + " " + firing[0].SubjectName; text != want {
			t.Error(text, "want", want)
		}
	}
	w.clock.Advance(time.Minute)
	ends := w.clock.Now().Add(time.Second)
	w.exec(t, `INSERT INTO silences (id, rule_id, starts_at, ends_at) VALUES ('sil_00000000000000000000000001', ?, ?, ?)`, ruleDisk, now.Unix(), ends.Unix())
	if s := w.rule(t, ruleDisk).Status; s.State != "ok" || s.MutedUntil != nil || !w.clock.Now().Equal(ends) {
		t.Error("a silence still covers at its end", asText(s), w.clock.Now())
	}
}

func TestFR_ALERT_01_A6_HistoryHoldsWhatOpenedInTheStripOrIsStillOpen(t *testing.T) {
	w := newRuleWorld(t)
	now := w.clock.Now()
	before := w.ruleIncident(t, "a", ruleDisk, "resolved", now.Add(-8*24*time.Hour))
	w.exec(t, "UPDATE incidents SET resolved_at = ? WHERE id = ?", now.Add(-time.Hour).Unix(), before)
	inside := w.ruleIncident(t, "b", ruleDisk, "resolved", now.Add(-6*24*time.Hour))
	old := w.ruleIncident(t, "c", ruleDisk, "ack", now.Add(-30*24*time.Hour))
	history := into[struct {
		Episodes []readmodel.Episode `json:"episodes"`
	}](t, w.get(t, "/api/v1/alert-rules/{rule_id}/history", "/api/v1/alert-rules/"+ruleDisk+"/history", w.viewer), 200)
	var got []string
	for _, e := range history.Episodes {
		got = append(got, e.IncidentID)
	}
	if !slices.Equal(got, []string{inside, old}) {
		t.Error(got, "want", inside, old)
	}
}

func TestFR_ALERT_07_3_A5_EveryHeldBackSubjectIsListedWithItsCheck(t *testing.T) {
	w := newRuleWorld(t)
	host := w.enroll(t, w.invite(t, ""), "edge").HostID
	shop, api := "chk_00000000000000000000000001", "chk_00000000000000000000000002"
	w.exec(t, "INSERT INTO checks (id, name, type, target) VALUES (?, 'storefront', 'tcp', 'a.test:443'), (?, 'api', 'tcp', 'b.test:443')", shop, api)
	open := w.ruleIncident(t, "a", ruleOffline, "open", w.clock.Now())
	for i, meta := range []string{
		`"rule_id":"` + ruleCheck + `","rule_name":"Uptime check failing","check_id":"` + shop + `"`,
		`"rule_id":"` + ruleCheck + `","rule_name":"Uptime check failing","check_id":"` + api + `"`,
		`"rule_id":"` + ruleCPU + `","rule_name":"CPU busy","check_id":null`,
	} {
		w.exec(t, "INSERT INTO incident_events (id, incident_id, type, text, meta_json) VALUES (?, ?, 'held_back', 'h', ?)",
			fmt.Sprintf("iev_%026d", i), open, `{"host_id":"`+host+`",`+meta+`}`)
	}
	ref := func(rule, name, check string) string {
		return `{"rule_id":"` + rule + `","rule_name":"` + name + `","host":{"id":"` + host + `","name":"edge"},"check":` + check + `,"reason":"host_offline"}`
	}
	want := "[" + ref(ruleCPU, "CPU busy", "null") + "," +
		ref(ruleCheck, "Uptime check failing", `{"id":"`+api+`","name":"api"}`) + "," +
		ref(ruleCheck, "Uptime check failing", `{"id":"`+shop+`","name":"storefront"}`) + "]"
	if got := asText(w.rule(t, ruleOffline).Status.Suppressed); got != want {
		t.Error(got, "want", want)
	}
}
