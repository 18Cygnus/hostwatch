package api

import (
	"slices"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/proto"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type liveFields struct {
	Status          string   `json:"status"`
	Mount           *string  `json:"mount"`
	CurrentValue    *float64 `json:"current_value"`
	CurrentAt       *string  `json:"current_at"`
	ClearThreshold  *float64 `json:"clear_threshold"`
	ClearForSeconds *int     `json:"clear_for_seconds"`
	ClearCount      *int     `json:"clear_count"`
}

func (w *watched) live(t *testing.T, id string) liveFields {
	t.Helper()
	one := into[struct {
		Incident liveFields `json:"incident"`
	}](t, w.get(t, incidentPath, "/api/v1/incidents/"+id, w.viewer), 200).Incident
	listed := into[struct {
		Items []struct {
			ID string `json:"id"`
			liveFields
		} `json:"items"`
	}](t, w.get(t, "/api/v1/incidents", "/api/v1/incidents?include_log=true", w.viewer), 200)
	for _, i := range listed.Items {
		if i.ID == id && asText(i.liveFields) != asText(one) {
			t.Error("the list and the detail differ", asText(i.liveFields), asText(one))
		}
	}
	return one
}

func (w *watched) since(ago time.Duration) string {
	return w.clock.Now().Add(-ago).UTC().Format(time.RFC3339)
}

func (w *watched) only(t *testing.T, rule string) string {
	t.Helper()
	ids := w.strings(t, "SELECT id FROM incidents WHERE rule_id = '"+rule+"'")
	if len(ids) != 1 {
		t.Fatal("want one incident of", rule, ids)
	}
	return ids[0]
}

func (w *watched) reads(t *testing.T, host string, d time.Duration, change func(*proto.PushRequest)) {
	t.Helper()
	for range d / (15 * time.Second) {
		w.clock.Advance(15 * time.Second)
		if err := w.push(t, host, change); err != nil {
			t.Fatal(err)
		}
		w.evaluate(t)
	}
}

func TestFR_INC_05_ARY97_1_ADiskIncidentSaysWhatItsDiskReadsNowAndWhereItClears(t *testing.T) {
	w := newWatched(t, ruleDisk)
	w.exec(t, "UPDATE alert_rules SET for_seconds = 0 WHERE id = ?", ruleDisk)
	host := w.app(t)
	w.reads(t, host, time.Minute, disk(91))
	id := w.only(t, ruleDisk)
	w.reads(t, host, 2*time.Minute, disk(85))
	got := w.live(t, id)
	want := liveFields{Status: "open", Mount: new("/"), CurrentValue: new(85.0), CurrentAt: got.CurrentAt, ClearThreshold: new(80.0), ClearForSeconds: new(120)}
	if asText(got) != asText(want) || got.CurrentAt == nil || *got.CurrentAt < w.since(time.Minute) || *got.CurrentAt > w.since(0) {
		t.Error(asText(got), "want", asText(want))
	}
	last := *got.CurrentAt
	w.clock.Advance(3 * time.Hour)
	w.admin, w.viewer = w.sessionFor(t, "ada@example.test", "admin"), w.sessionFor(t, "eve@example.test", "viewer")
	if silent := w.live(t, id); silent.CurrentAt == nil || *silent.CurrentAt != last || *silent.CurrentValue != 85 {
		t.Error("the last reading stays, with its own time", asText(silent))
	}
	w.done(t, id, "acknowledge", 200, "")
	if acked := w.live(t, id); acked.Status != "ack" || acked.CurrentValue == nil || acked.ClearThreshold == nil {
		t.Error("acknowledged is still live", asText(acked))
	}
	w.reads(t, host, 5*time.Minute, disk(70))
	if done := w.live(t, id); asText(done) != asText(liveFields{Status: "resolved", Mount: new("/"), ClearThreshold: new(80.0), ClearForSeconds: new(120)}) {
		t.Error("a resolved incident has no reading, and still says where it cleared", asText(done))
	}
}

func TestFR_INC_05_ARY97_1_TheClearLevelFollowsTheRuleAsItIsNow(t *testing.T) {
	w := newWatched(t, ruleDisk)
	w.exec(t, "UPDATE alert_rules SET for_seconds = 0 WHERE id = ?", ruleDisk)
	host := w.app(t)
	w.reads(t, host, time.Minute, disk(91))
	id := w.only(t, ruleDisk)
	for params, want := range map[string][2]float64{
		`{"metric":"disk","op":"gt","threshold":90,"clear":null,"recover_for_seconds":0}`: {90, 0},
		`{"metric":"disk","op":"gt","threshold":88,"clear":70}`:                           {70, 120},
	} {
		w.exec(t, "UPDATE alert_rules SET params_json = ? WHERE id = ?", params, ruleDisk)
		if got := w.live(t, id); got.ClearThreshold == nil || *got.ClearThreshold != want[0] || got.ClearForSeconds == nil || float64(*got.ClearForSeconds) != want[1] {
			t.Error(params, asText(got))
		}
	}
	w.exec(t, "UPDATE incidents SET rule_id = NULL")
	if got := w.live(t, id); got.ClearThreshold != nil || got.ClearForSeconds != nil || got.CurrentValue == nil {
		t.Error("without a rule there is no clear level", asText(got))
	}
}

func TestFR_INC_05_ARY97_6_CPUAndMemoryReadFromTheNewestSample(t *testing.T) {
	for _, c := range []struct {
		rule, params string
		now, clear   float64
		sample       func(*proto.PushRequest)
	}{
		{ruleCPU, `{"metric":"cpu","op":"gt","threshold":10,"clear":5,"recover_for_seconds":120}`, 42, 5,
			func(r *proto.PushRequest) { r.Samples[0].CPUPct = new(42.0) }},
		{ruleCPU, `{"metric":"mem_available","op":"lt","threshold":30,"clear":35,"recover_for_seconds":120}`, 20, 35,
			func(r *proto.PushRequest) { r.Samples[0].MemAvailableBytes = new(int64(200)) }},
	} {
		w := newWatched(t, c.rule)
		w.exec(t, "UPDATE alert_rules SET for_seconds = 0, params_json = ? WHERE id = ?", c.params, c.rule)
		host := w.app(t)
		w.reads(t, host, time.Minute, c.sample)
		got := w.live(t, w.only(t, c.rule))
		if got.Mount != nil || got.CurrentValue == nil || *got.CurrentValue != c.now || *got.ClearThreshold != c.clear || *got.CurrentAt < w.since(time.Minute) || *got.CurrentAt > w.since(0) {
			t.Error(c.params, asText(got))
		}
	}
}

func TestFR_INC_05_ARY97_6_ASilentHostSaysWhenItWasLastHeard(t *testing.T) {
	w := newWatched(t, ruleOffline)
	w.app(t)
	heard := w.since(0)
	w.reporting = nil
	w.watch(t, 10*time.Minute)
	got := w.live(t, w.only(t, ruleOffline))
	if got.CurrentAt == nil || *got.CurrentAt != heard || got.CurrentValue != nil || got.ClearCount == nil || *got.ClearCount != 2 || got.ClearThreshold != nil {
		t.Error(asText(got), "heard", heard)
	}
}

func TestFR_INC_05_ARY97_6_ACheckAndACertificateReadFromTheLastResult(t *testing.T) {
	w := newWatched(t)
	check := "chk_00000000000000000000000001"
	w.exec(t, "INSERT INTO checks (id, name, type, target) VALUES (?, 'web', 'http', 'https://example.test')", check)
	now := w.clock.Now().Unix()
	state := func(failures int, passed, latency, days any) {
		t.Helper()
		if err := w.db.Metrics.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
			_, err := tx.Exec(`INSERT OR REPLACE INTO check_state (check_id, state, state_since, consecutive_failures, last_result_at, last_ok_at, last_latency_ms, tls_days_left)
				VALUES (?, 'ok', 1, ?, ?, ?, ?, ?)`, check, failures, now-30, passed, latency, days)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	failing := w.seed(t, 1, map[string]any{"rule_id": ruleCheck, "rule_kind": "check_failing", "subject_type": "check", "check_id": check, "metric_key": "check_latency_ms"})
	cert := w.seed(t, 2, map[string]any{"rule_id": "rul_01JFSEED000000000000000005", "rule_kind": "cert_expiry", "subject_type": "check", "check_id": check, "metric_key": "tls_days_left"})
	if got := w.live(t, failing); got.CurrentAt != nil || got.CurrentValue != nil || *got.ClearCount != 2 {
		t.Error("a check that never ran", asText(got))
	}
	at := time.Unix(now-30, 0).UTC().Format(time.RFC3339)
	state(3, now-90, 900, 5)
	if got := w.live(t, failing); got.CurrentValue != nil || got.CurrentAt == nil || *got.CurrentAt != at {
		t.Error("a failing check has no response time", asText(got))
	}
	if got := w.live(t, cert); got.CurrentValue == nil || *got.CurrentValue != 5 || *got.CurrentAt != at || got.ClearThreshold == nil || *got.ClearThreshold != 14 || got.ClearCount != nil {
		t.Error("certificate", asText(got))
	}
	state(3, now-30, 230, 5)
	if got := w.live(t, failing); got.CurrentValue == nil || *got.CurrentValue != 230 {
		t.Error("Run now passed, and does not count towards the recovery", asText(got))
	}
	state(0, now-30, 230, 5)
	if got := w.live(t, failing); got.CurrentValue == nil || *got.CurrentValue != 230 || got.ClearThreshold != nil || got.ClearForSeconds != nil {
		t.Error("a passing check", asText(got))
	}
	w.exec(t, `UPDATE alert_rules SET params_json = '{"fail_count":2,"recover_count":5}' WHERE id = ?`, ruleCheck)
	w.exec(t, `UPDATE alert_rules SET params_json = '{"days_left":30}' WHERE id = 'rul_01JFSEED000000000000000005'`)
	if got := w.live(t, failing); *got.ClearCount != 5 {
		t.Error(asText(got))
	}
	if got := w.live(t, cert); *got.ClearThreshold != 30 {
		t.Error(asText(got))
	}
	silent := w.seed(t, 3, map[string]any{"rule_id": ruleOffline, "rule_kind": "host_offline"})
	w.exec(t, "UPDATE alert_rules SET params_json = '{}'")
	if a, b, c := w.live(t, failing), w.live(t, cert), w.live(t, silent); *a.ClearCount != 2 || *b.ClearThreshold != 14 || *c.ClearCount != 2 {
		t.Error("what a stored rule leaves out has its default", asText(a), asText(b), asText(c))
	}
}

func TestFR_INC_05_ARY97_1_ADiskIncidentReadsItsOwnDiskAmongOthers(t *testing.T) {
	w := newWatched(t, ruleDisk)
	w.exec(t, "UPDATE alert_rules SET for_seconds = 0 WHERE id = ?", ruleDisk)
	host := w.app(t)
	both := func(r *proto.PushRequest) {
		root, other := int64(10), int64(91)
		r.Samples[0].Disks = []proto.Disk{{Mount: "/", TotalBytes: 100, UsedBytes: &root}, {Mount: "/var", TotalBytes: 100, UsedBytes: &other}}
	}
	w.reads(t, host, 2*time.Minute, both)
	if got := w.live(t, w.only(t, ruleDisk)); *got.Mount != "/var" || got.CurrentValue == nil || *got.CurrentValue != 91 {
		t.Error(asText(got))
	}
}

func drawn(values []*float64) (out []float64) {
	for _, v := range values {
		if v != nil {
			out = append(out, *v)
		}
	}
	return out
}

func TestFR_INC_05_ARY97_3_TheChartOfAnOpenIncidentReachesNowWithTheSameNumberOfPoints(t *testing.T) {
	w := newWatched(t, ruleDisk)
	w.exec(t, "UPDATE alert_rules SET for_seconds = 0 WHERE id = ?", ruleDisk)
	host := w.app(t)
	w.reads(t, host, time.Minute, disk(91))
	id := w.only(t, ruleDisk)
	opened := w.clock.Now()
	chart := func(step int) (from, to time.Time, values []float64) {
		t.Helper()
		w.admin, w.viewer = w.sessionFor(t, "ada@example.test", "admin"), w.sessionFor(t, "eve@example.test", "viewer")
		c := w.detail(t, id).Chart
		if c == nil || len(c.Values) != 72 || len(c.Buckets) != 72 || c.StepSeconds != step {
			t.Fatal("step", step, asText(c))
		}
		from, _ = time.Parse(time.RFC3339, c.From)
		to, _ = time.Parse(time.RFC3339, c.To)
		if c.Buckets[0] != c.From || to.Sub(from) != time.Duration(72*step)*time.Second {
			t.Error(asText(c))
		}
		return from, to, drawn(c.Values)
	}
	now := func(to time.Time, step int) {
		t.Helper()
		if now := w.clock.Now(); !to.After(now) || to.Sub(now) > time.Duration(step)*time.Second {
			t.Error("the chart ends at", to, "and it is", now)
		}
	}
	w.reads(t, host, 2*time.Hour, disk(85))
	from, to, values := chart(300)
	now(to, 300)
	if values[len(values)-1] != 85 || from.After(opened.Add(-time.Hour)) || !slices.Contains(values, 85.0) {
		t.Error(from, values)
	}
	w.clock.Advance(20 * time.Hour)
	w.reads(t, host, time.Minute, disk(84))
	from, to, values = chart(1200)
	now(to, 1200)
	if from.After(opened.Add(-time.Hour)) || values[len(values)-1] != 84 || values[len(values)-2] == 84 {
		t.Error("the whole incident is on the chart", from, opened, values)
	}
	w.reads(t, host, 5*time.Minute, disk(70))
	w.expect(t, "cleared", "metric_threshold resolved recovered 0")
	resolved := w.clock.Now()
	w.clock.Advance(48 * time.Hour)
	_, to, _ = chart(1200)
	if to.Sub(resolved) < 30*time.Minute || to.Sub(resolved) > 2*time.Hour {
		t.Error("a resolved incident ends a little after it recovered", to, resolved)
	}
}

func TestFR_INC_05_ARY97_3_ALongChartOfASilentHostCountsPerMinute(t *testing.T) {
	w := newWatched(t, ruleOffline)
	host := w.app(t)
	w.reporting = nil
	w.watch(t, 10*time.Minute)
	id := w.only(t, ruleOffline)
	w.clock.Advance(12 * time.Hour)
	w.reporting = []string{host}
	w.watch(t, 40*time.Minute)
	w.exec(t, "UPDATE incidents SET status = 'open', resolved_at = NULL, resolve_reason = NULL")
	w.admin, w.viewer = w.sessionFor(t, "ada@example.test", "admin"), w.sessionFor(t, "eve@example.test", "viewer")
	c := w.detail(t, id).Chart
	if c == nil || c.StepSeconds != 900 {
		t.Fatal(asText(c))
	}
	if values := drawn(c.Values); slices.Max(values) > 4.5 || values[len(values)-2] != 4 || !slices.Contains(values, 0.0) {
		t.Error("four heartbeats a minute, whatever the step", values)
	}
}

func TestFR_INC_05_ARY97_3_AChartOlderThanItsSamplesReadsTheRollups(t *testing.T) {
	for _, c := range []struct {
		ahead       time.Duration
		step        int
		empty, kept string
	}{{4 * 24 * time.Hour, 5100, "host_rollups_1h", "host_rollups_1m"}, {20 * 24 * time.Hour, 25200, "host_rollups_1m", "host_rollups_1h"}} {
		w := newWatched(t, ruleCPU)
		w.exec(t, `UPDATE alert_rules SET for_seconds = 0, params_json = '{"metric":"cpu","op":"gt","threshold":10,"clear":5,"recover_for_seconds":120}' WHERE id = ?`, ruleCPU)
		host := w.app(t)
		id := w.only(t, ruleCPU)
		w.clock.Advance(3 * time.Hour)
		writer, floor := w.db.Metrics.Writer, w.clock.Now().Add(-24*time.Hour).Unix()
		if err := storemetrics.RollupMinutes(t.Context(), writer, w.clock.Now().Unix(), floor); err != nil {
			t.Fatal(err)
		}
		if err := storemetrics.RollupHours(t.Context(), writer, w.clock.Now().Unix(), floor); err != nil {
			t.Fatal(err)
		}
		w.clock.Advance(c.ahead)
		if err := storemetrics.Samples.Prune(t.Context(), writer, host, w.clock.Now().Unix()); err != nil {
			t.Fatal(err)
		}
		if err := writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
			_, err := tx.Exec("DELETE FROM " + c.empty)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		w.admin, w.viewer = w.sessionFor(t, "ada@example.test", "admin"), w.sessionFor(t, "eve@example.test", "viewer")
		chart := w.detail(t, id).Chart
		if chart == nil || chart.StepSeconds != c.step || !slices.Contains(drawn(chart.Values), 12.5) {
			t.Error(c.kept, asText(chart))
		}
	}
}

func TestFR_INC_05_ARY97_3_AClockThatJumpedOrAVeryOldIncidentStillDrawsAChartOrNone(t *testing.T) {
	w := newWatched(t, ruleDisk)
	w.exec(t, "UPDATE alert_rules SET for_seconds = 0 WHERE id = ?", ruleDisk)
	host := w.app(t)
	w.reads(t, host, time.Minute, disk(91))
	id := w.only(t, ruleDisk)
	now := w.clock.Now().Unix()
	for name, c := range map[string]struct{ opened, resolved any }{
		"opened in the future":        {now + 86400, nil},
		"resolved before it opened":   {now, now - 86400},
		"opened at the start of time": {1, nil},
	} {
		w.exec(t, "UPDATE incidents SET opened_at = ?, resolved_at = ?", c.opened, c.resolved)
		if chart := w.detail(t, id).Chart; chart != nil && (len(chart.Values) != 72 || chart.StepSeconds < 300) {
			t.Error(name, asText(chart))
		}
	}
}

func TestFR_INC_05_ARY97_3_ADiskIncidentOlderThanItsPointsDrawsTheTimeThatIsKept(t *testing.T) {
	w := newWatched(t, ruleDisk)
	w.exec(t, "UPDATE alert_rules SET for_seconds = 0 WHERE id = ?", ruleDisk)
	host := w.app(t)
	w.reads(t, host, time.Minute, disk(91))
	id := w.only(t, ruleDisk)
	w.reads(t, host, time.Hour, disk(85))
	w.exec(t, "UPDATE incidents SET opened_at = opened_at - 60 * 86400")
	if c := w.detail(t, id).Chart; c == nil || c.StepSeconds != 300 || len(drawn(c.Values)) < 12 {
		t.Error("sixty days with one hour of points", asText(c))
	}
	now := w.clock.Now().Unix()
	w.exec(t, "UPDATE incidents SET status = 'resolved', opened_at = ?, resolved_at = ?, resolve_reason = 'manual'", now-40*86400, now-30*86400)
	if c := w.detail(t, id).Chart; c != nil && c.From > time.Unix(now-40*86400, 0).UTC().Format(time.RFC3339) {
		t.Error("an incident that ended before the oldest point is drawn around itself", c.From, asText(c))
	}
	if err := w.db.Metrics.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
		_, err := tx.Exec("INSERT INTO host_rollups_1h (host_id, ts, n, disk_used_pct_max) VALUES (?, ?, 1, 50)", host, (now-40*86400)/3600*3600)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if c := w.detail(t, id).Chart; c == nil || c.From > time.Unix(now-40*86400, 0).UTC().Format(time.RFC3339) {
		t.Error("from the rollups", asText(c))
	}
}

func TestFR_INC_05_ARY97_1_ADiskPointFromAheadOfTheHubIsNotWhatIsReadNow(t *testing.T) {
	w := newWatched(t, ruleDisk)
	w.exec(t, "UPDATE alert_rules SET for_seconds = 0 WHERE id = ?", ruleDisk)
	host := w.app(t)
	w.reads(t, host, time.Minute, disk(91))
	id := w.only(t, ruleDisk)
	if err := w.db.Metrics.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
		return storemetrics.InsertDisks(t.Context(), tx, host, w.clock.Now().Add(time.Hour).Unix(), []proto.Disk{{Mount: "/", TotalBytes: 100, UsedBytes: new(int64(10)), FreeBytes: new(int64(90))}})
	}); err != nil {
		t.Fatal(err)
	}
	if got := w.live(t, id); got.CurrentValue == nil || *got.CurrentValue != 91 {
		t.Error(asText(got))
	}
}
