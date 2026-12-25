package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/alert"
	uptime "github.com/18cygnus/hostwatch/internal/check"
	"github.com/18cygnus/hostwatch/internal/ids"
	"github.com/18cygnus/hostwatch/internal/netguard"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type checkWorld struct {
	*ruleWorld
	scheduler *uptime.Scheduler
	gives     func() uptime.Result
	probes    int
	probing   sync.Mutex
	heard     func(string)
}

func newCheckWorld(t *testing.T) *checkWorld {
	t.Helper()
	w := &checkWorld{ruleWorld: &ruleWorld{fleet: newFleet(t)}}
	w.gives = func() uptime.Result { return uptime.Result{OK: true, LatencyMS: intp(12), StatusCode: 200} }
	log := slog.New(slog.NewTextHandler(lockedWriter{w.logs, make(chan struct{}, 1)}, nil))
	w.engine = alert.New(w.db, w.clock, w.clock, w.publish, log)
	guard := netguard.New(func() bool {
		allowed, err := storeconfig.AllowPrivateTargets(context.Background(), w.db.Hostwatch.Reader)
		return allowed && err == nil
	})
	w.scheduler = uptime.NewScheduler(context.Background(), uptime.Options{DB: w.db, Clock: w.clock, Timers: w.clock, Publish: w.publish, Judge: w.engine, Log: log,
		Probe: func(context.Context, uptime.Spec) uptime.Result {
			w.probing.Lock()
			w.probes++
			gives := w.gives
			w.probing.Unlock()
			return gives()
		}})
	handlers := AccountHandlers(w.auth, w.clock, log)
	maps.Copy(handlers, InventoryHandlers(w.db, w.agents, w.engine, w.clock, log))
	maps.Copy(handlers, CheckHandlers(w.db, w.scheduler, guard, func(name string, data any) {
		w.publish(name, data)
		if w.heard != nil {
			w.heard(name)
		}
	}, w.engine, w.clock, log))
	production := maps.Clone(classes)
	for name, class := range production {
		class.burst = 1 << 20
		classes[name] = class
	}
	w.handler = w.serve(log, handlers)
	maps.Copy(classes, production)
	return w
}

func intp(n int) *int { return &n }

func (w *checkWorld) signIn(t *testing.T) {
	t.Helper()
	w.admin, w.viewer = w.sessionFor(t, "ada@example.test", "admin"), w.sessionFor(t, "eve@example.test", "viewer")
}

func (w *checkWorld) add(t *testing.T, name string, change ...func(*storeconfig.Check)) storeconfig.Check {
	t.Helper()
	c := storeconfig.NewCheck(w.clock.Now().Unix())
	c.ID, c.Name, c.Type, c.Target = ids.New(ids.Check, w.clock.Now()), name, "tcp", "203.0.113.5:22"
	for _, f := range change {
		f(&c)
	}
	if err := w.db.Hostwatch.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
		return storeconfig.SaveCheck(context.Background(), tx, c)
	}); err != nil {
		t.Fatal(err)
	}
	return c
}

func (w *checkWorld) check(t *testing.T, id string) (out struct {
	Check   checkView                  `json:"check"`
	History []dayState                 `json:"history_90d"`
	Recent  []storemetrics.CheckResult `json:"recent_results"`
}) {
	t.Helper()
	rec := w.get(t, "/api/v1/checks/{check_id}", "/api/v1/checks/"+id, w.viewer)
	if rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func (w *checkWorld) listed(t *testing.T, query string) listPage[checkView] {
	t.Helper()
	return into[listPage[checkView]](t, w.get(t, "/api/v1/checks", "/api/v1/checks"+query, w.viewer), 200)
}

func (w *checkWorld) names(t *testing.T, query string) (out []string) {
	t.Helper()
	for _, c := range w.listed(t, query).Items {
		out = append(out, c.Name)
	}
	return out
}

func (w *checkWorld) metrics(t *testing.T, query string, args ...any) {
	t.Helper()
	if err := w.db.Metrics.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
		_, err := tx.Exec(query, args...)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func (w *checkWorld) cycle(t *testing.T, id string, at time.Time, ok bool, latency int, maintenance bool) {
	t.Helper()
	code := any(nil)
	if !ok {
		code = "timeout"
	}
	w.metrics(t, "INSERT INTO check_results (check_id, ts, ok, latency_ms, error, in_maintenance) VALUES (?, ?, ?, nullif(?, 0), ?, ?)",
		id, at.Unix(), ok, latency, code, maintenance)
	w.metrics(t, "INSERT INTO check_state (check_id, state, state_since) VALUES (?, ?, ?) ON CONFLICT DO UPDATE SET state = excluded.state",
		id, map[bool]string{true: "ok", false: "crit"}[ok], at.Unix())
}

func (w *checkWorld) rollup(t *testing.T) {
	t.Helper()
	if err := storemetrics.RollupChecks(context.Background(), w.db.Metrics.Writer, w.clock.Now().Unix(),
		w.clock.Now().Add(-7*day).Unix()); err != nil {
		t.Fatal(err)
	}
}

func (w *checkWorld) checkIncident(t *testing.T, key, ruleID, checkID, status string) string {
	t.Helper()
	id := "inc_" + strings.Repeat("0", 26-len(key)) + strings.ToUpper(key)
	w.exec(t, `INSERT INTO incidents (id, rule_id, rule_name, rule_kind, urgency, severity, status, dedup_key, subject_type, check_id,
		check_name, title, lede, opened_at, resolved_at, resolve_reason) VALUES (?1, ?2, 'r', 'check_failing', 'wake', 'crit', ?3, ?2 || '|check:' || ?4,
		'check', ?4, 'n', 't', 'l', ?5, iif(?3 = 'resolved', ?5, NULL), iif(?3 = 'resolved', 'recovered', NULL))`,
		id, ruleID, status, checkID, w.clock.Now().Unix())
	return id
}

func TestFR_CHECK_07_ResultsPageAndFilter(t *testing.T) {
	w := newCheckWorld(t)
	c := w.add(t, "db")
	start := w.clock.Now().Truncate(time.Hour)
	w.clock.Advance(10 * time.Minute)
	for i := range 7 {
		w.cycle(t, c.ID, start.Add(time.Duration(i)*time.Minute), i%3 != 0, 10+i, false)
	}
	page := func(query string) (minutes []int, next *string) {
		t.Helper()
		rec := w.get(t, "/api/v1/checks/{check_id}/results", "/api/v1/checks/"+c.ID+"/results"+query, w.viewer)
		out := into[listPage[storemetrics.CheckResult]](t, rec, 200)
		for _, r := range out.Items {
			minutes = append(minutes, int(r.TS.Sub(start)/time.Minute))
		}
		return minutes, out.NextCursor
	}
	first, next := page("?limit=3")
	second, more := page("?limit=3&cursor=" + *next)
	third, end := page("?limit=3&cursor=" + *more)
	if !slices.Equal(slices.Concat(first, second, third), []int{6, 5, 4, 3, 2, 1, 0}) || end != nil {
		t.Fatal(first, second, third, end)
	}
	rfc := func(m int) string { return start.Add(time.Duration(m) * time.Minute).UTC().Format(time.RFC3339) }
	if got, _ := page("?from=" + rfc(2) + "&to=" + rfc(5)); !slices.Equal(got, []int{4, 3, 2}) {
		t.Fatal(got)
	}
	if got, _ := page("?ok=false"); !slices.Equal(got, []int{6, 3, 0}) {
		t.Fatal(got)
	}
	if got, more := page("?ok=true&limit=4"); !slices.Equal(got, []int{5, 4, 2, 1}) || more != nil {
		t.Fatal(got, more)
	}
	for _, query := range []string{"?limit=0", "?limit=201", "?cursor=%21", "?cursor=eA", "?from=yesterday", "?ok=maybe"} {
		if rec := w.do(request{method: "GET", url: "/api/v1/checks/" + c.ID + "/results" + query, as: w.viewer}); rec.Code != 400 {
			t.Error(query, rec.Code, rec.Body)
		}
	}
}

func TestFR_CHECK_08_1_2_C2_06_UptimeAddsRolledHoursAndTheRawTailWithoutMaintenance(t *testing.T) {
	w := newCheckWorld(t)
	w.clock.Advance(100 * day)
	w.signIn(t)
	c, idle, paused := w.add(t, "a"), w.add(t, "b"), w.add(t, "c")
	now := w.clock.Now().Truncate(time.Hour).Add(30 * time.Minute)
	w.clock.Advance(now.Sub(w.clock.Now()))
	for i := range 100 {
		w.cycle(t, c.ID, now.Add(-3*time.Hour+time.Duration(i)*time.Minute), i >= 3, 20, false)
	}
	for i := range 10 {
		w.cycle(t, c.ID, now.Add(-90*time.Minute+time.Duration(i)*time.Second*7+time.Second), false, 0, true)
		w.cycle(t, c.ID, now.Add(-90*time.Minute+time.Duration(i)*time.Second*7+2*time.Second), true, 20, true)
	}
	w.metrics(t, "INSERT INTO check_rollups_1h (check_id, ts, runs, ok_runs, fail_runs, slow_runs, latency_avg_ms) VALUES (?, ?, 100, 50, 50, 0, 60), (?, ?, 100, 0, 100, 0, 90)",
		c.ID, now.Add(-3*day).Truncate(time.Hour).Unix(), c.ID, now.Add(-40*day).Truncate(time.Hour).Unix())
	w.metrics(t, "INSERT INTO metrics_meta (key, value) VALUES ('check_rollup_1h.watermark', ?)", now.Add(-4*time.Hour).Truncate(time.Hour).Unix())
	w.cycle(t, paused.ID, now.Add(-time.Minute), false, 0, false)
	w.exec(t, "UPDATE checks SET paused_at = 1 WHERE id = ?", paused.ID)
	check := func(when string) {
		t.Helper()
		got := w.check(t, c.ID).Check.Uptime
		if *got.Pct24h != 97 || *got.Pct7d != 73.5 || *got.Pct90d != 49 {
			t.Fatal(when, *got.Pct24h, *got.Pct7d, *got.Pct90d)
		}
	}
	check("before the rollup")
	w.rollup(t)
	check("with the closed hours rolled up")
	w.metrics(t, "DELETE FROM check_results WHERE check_id = ? AND ts < ?", c.ID, now.Truncate(time.Hour).Unix())
	check("with the rolled results pruned")

	w.checkIncident(t, "a", ruleCheck, c.ID, "resolved")
	w.checkIncident(t, "b", ruleCheck, paused.ID, "resolved")
	summary := func(query string) checkSummaryView {
		t.Helper()
		return into[checkSummaryView](t, w.get(t, "/api/v1/checks/summary", "/api/v1/checks/summary"+query, w.viewer), 200)
	}
	week := summary("")
	if week.Range != "7d" || week.Checks != 3 || *week.UptimePct != 73.5 || *week.ResponseMS != 20 || week.FailingNow != 0 || week.Incidents != 2 {
		t.Fatal(week.Checks, *week.UptimePct, *week.ResponseMS, week.FailingNow, week.Incidents)
	}
	if got := summary("?range=90d"); *got.UptimePct != 49 || *got.ResponseMS != 20 {
		t.Fatal(*got.UptimePct, *got.ResponseMS)
	}
	w.cycle(t, idle.ID, now.Add(-time.Minute), false, 0, false)
	if got := summary("?range=24h"); *got.UptimePct != 48.5 || got.FailingNow != 1 {
		t.Fatal("the mean of the checks, the paused one left out", *got.UptimePct, got.FailingNow)
	}
	if got := summary("?group_id=" + w.group(t, "empty").ID); got.Checks != 0 || got.UptimePct != nil || got.ResponseMS != nil || got.Incidents != 0 {
		t.Fatalf("%+v", got)
	}
}

func TestFR_CHECK_08_3_TheNinetyDayBarStartsWithTheCheck(t *testing.T) {
	w := newCheckWorld(t)
	w.exec(t, "UPDATE hub_settings SET timezone = 'Asia/Jakarta'")
	c := w.add(t, "a")
	if got := w.check(t, c.ID).History; len(got) != 1 || got[0].State != "no_data" {
		t.Fatal(got)
	}
	w.clock.Advance(4 * day)
	w.signIn(t)
	midnight := time.Date(2027, 1, 2, 17, 0, 0, 0, time.UTC)
	for i := range 40 {
		w.cycle(t, c.ID, midnight.Add(-time.Hour+time.Duration(i)*time.Second), i > 0, 5, false)
		w.cycle(t, c.ID, midnight.Add(time.Duration(i)*time.Second), i > 1, 5, false)
		w.cycle(t, c.ID, midnight.Add(day+time.Duration(i)*time.Second), true, 5, false)
		w.cycle(t, c.ID, midnight.Add(2*day+time.Duration(i)*time.Second), false, 0, true)
	}
	want := []dayState{{"2027-01-01", "no_data"}, {"2027-01-02", "partial"}, {"2027-01-03", "down"}, {"2027-01-04", "ok"}, {"2027-01-05", "no_data"}}
	if got := w.check(t, c.ID).History; !slices.Equal(got, want) {
		t.Fatal(got)
	}
	w.rollup(t)
	if got := w.check(t, c.ID).History; !slices.Equal(got, want) {
		t.Fatal("after the rollup", got)
	}
	w.clock.Advance(200 * day)
	w.signIn(t)
	if got := w.check(t, c.ID).History; len(got) != 90 || got[89].Day != w.clock.Now().In(time.FixedZone("", 7*3600)).Format(time.DateOnly) {
		t.Fatal(len(got))
	}
}

func TestFR_CHECK_06_SeriesAndSparklines(t *testing.T) {
	w := newCheckWorld(t)
	lan := w.group(t, "lan").ID
	c, other := w.add(t, "a"), w.add(t, "b", func(c *storeconfig.Check) { c.GroupID = lan })
	w.clock.Advance(2 * day)
	w.signIn(t)
	now := w.clock.Now().Truncate(5 * time.Minute)
	w.clock.Advance(now.Add(2 * time.Minute).Sub(w.clock.Now()))
	w.cycle(t, c.ID, now.Add(-10*time.Minute), false, 70, false)
	w.cycle(t, c.ID, now, true, 10, false)
	w.cycle(t, c.ID, now.Add(time.Minute), true, 30, false)
	series := func(query string) checkSeriesView {
		t.Helper()
		rec := w.get(t, "/api/v1/checks/{check_id}/series", "/api/v1/checks/"+c.ID+"/series"+query, w.viewer)
		return into[checkSeriesView](t, rec, 200)
	}
	six := series("")
	if six.Range != "6h" || six.StepSeconds != 300 || len(six.Buckets) != 72 || !six.Buckets[71].Equal(now) || six.Probes[0].Probe != "hub" ||
		*six.Probes[0].Avg[71] != 20 || *six.Probes[0].Max[71] != 30 || six.Probes[0].Avg[69] != nil || len(six.Probes[0].Avg) != 72 {
		t.Fatalf("%+v", six)
	}
	if six.DownSince != nil {
		t.Fatal("state is crit only while the last cycle failed", six.DownSince)
	}
	w.metrics(t, "UPDATE check_state SET state = 'crit'")
	if got := series("?range=24h"); got.StepSeconds != 900 || len(got.Buckets) != 96 || got.DownSince == nil {
		t.Fatalf("%+v", got)
	}
	sparks := func(query string) checkSparklines {
		t.Helper()
		return into[checkSparklines](t, w.get(t, "/api/v1/checks/sparklines", "/api/v1/checks/sparklines"+query, w.viewer), 200)
	}
	all := sparks("")
	if all.Points != 40 || all.StepSeconds != 2160 || len(all.Checks) != 2 || len(all.Checks[c.ID]) != 40 || *all.Checks[c.ID][39] != 20 ||
		all.Checks[other.ID][39] != nil || all.To.Sub(all.From) != 24*time.Hour {
		t.Fatalf("%+v", all)
	}
	if got := sparks("?points=10&group_id=" + lan); got.Points != 10 || len(got.Checks) != 1 || len(got.Checks[other.ID]) != 10 {
		t.Fatalf("%+v", got)
	}
	for _, url := range []string{"/api/v1/checks/" + c.ID + "/series?range=7d", "/api/v1/checks/sparklines?points=9",
		"/api/v1/checks/sparklines?points=121", "/api/v1/checks/sparklines?group_id=x", "/api/v1/checks/summary?range=1h",
		"/api/v1/checks/summary?group_id=x"} {
		if rec := w.do(request{method: "GET", url: url, as: w.viewer}); rec.Code != http.StatusBadRequest {
			t.Error(url, rec.Code, rec.Body)
		}
	}
}

func TestFR_CHECK_10_ListFiltersAndPages(t *testing.T) {
	w := newCheckWorld(t)
	host := w.enroll(t, w.invite(t, ""), "web").HostID
	group := w.group(t, "lan")
	down := w.add(t, "beta")
	w.add(t, "Alpha", func(c *storeconfig.Check) { c.Type, c.Target, c.HostID = "http", "https://203.0.113.80/shop", host })
	w.add(t, "gamma", func(c *storeconfig.Check) {
		c.Type, c.Target, c.GroupID, c.PausedAt = "icmp", "203.0.113.9", group.ID, new(int64)
	})
	w.cycle(t, down.ID, w.clock.Now(), false, 0, false)
	for query, want := range map[string][]string{
		"":                      {"Alpha", "beta", "gamma"},
		"?state=all":            {"Alpha", "beta", "gamma"},
		"?state=failing":        {"beta"},
		"?state=paused":         {"gamma"},
		"?type=icmp":            {"gamma"},
		"?host_id=" + host:      {"Alpha"},
		"?group_id=" + group.ID: {"gamma"},
		"?q=SHOP":               {"Alpha"},
		"?q=ET":                 {"beta"},
		"?q=nothing":            nil,
	} {
		if got := w.names(t, query); !slices.Equal(got, want) {
			t.Error(query, got)
		}
	}
	first := w.listed(t, "?limit=2")
	if rest := w.names(t, "?limit=2&cursor="+*first.NextCursor); len(first.Items) != 2 || !slices.Equal(rest, []string{"gamma"}) {
		t.Fatal(first.Items, rest)
	}
	for _, query := range []string{"?state=down", "?type=ping", "?group_id=x", "?host_id=x", "?limit=0"} {
		if rec := w.do(request{method: "GET", url: "/api/v1/checks" + query, as: w.viewer}); rec.Code != 400 {
			t.Error(query, rec.Code)
		}
	}
}

func TestFR_CHECK_07_08_AHubClockThatWasAheadHidesNoNewerResult(t *testing.T) {
	w := newCheckWorld(t)
	w.clock.Advance(day)
	w.signIn(t)
	c := w.add(t, "a")
	now := w.clock.Now()
	for i := range 3 {
		ahead := now.Add(3*time.Hour + time.Duration(i)*time.Second)
		w.cycle(t, c.ID, ahead, false, 0, false)
		w.metrics(t, "UPDATE check_results SET slow = 1 WHERE ts = ?", ahead.Unix())
	}
	w.metrics(t, "INSERT INTO metrics_meta (key, value) VALUES ('check_rollup_1h.watermark', ?)", now.Add(2*time.Hour).Truncate(time.Hour).Unix())
	w.cycle(t, c.ID, now, true, 4, false)
	after := w.check(t, c.ID)
	if after.Check.LastResult == nil || !after.Check.LastResult.TS.Equal(now) || len(after.Recent) != 1 || *after.Check.Uptime.Pct24h != 100 {
		t.Fatalf("%+v %+v", after.Check.LastResult, after.Check.Uptime)
	}
	rec := w.get(t, "/api/v1/checks/{check_id}/results", "/api/v1/checks/"+c.ID+"/results", w.viewer)
	if items := into[listPage[storemetrics.CheckResult]](t, rec, 200).Items; len(items) != 1 {
		t.Fatal(items)
	}
}

func TestFR_CHECK_08_C2_06_TheWindowStartsOnAWholeHourAndCountsOnlyItsIncidents(t *testing.T) {
	w := newCheckWorld(t)
	w.clock.Advance(10 * day)
	w.signIn(t)
	c := w.add(t, "a")
	now := w.clock.Now().Truncate(time.Hour).Add(30 * time.Minute)
	w.clock.Advance(now.Sub(w.clock.Now()))
	w.cycle(t, c.ID, now.Add(-day-20*time.Minute), false, 0, false)
	w.cycle(t, c.ID, now.Add(-day-40*time.Minute), false, 0, false)
	w.cycle(t, c.ID, now.Add(-time.Minute), true, 5, false)
	if got := *w.check(t, c.ID).Check.Uptime.Pct24h; got != 50 {
		t.Fatal("24h counts from the whole hour before", got)
	}
	old := w.checkIncident(t, "a", ruleCheck, c.ID, "resolved")
	w.exec(t, "UPDATE incidents SET opened_at = ? WHERE id = ?", now.Add(-8*day).Unix(), old)
	w.checkIncident(t, "b", ruleCheck, c.ID, "resolved")
	got := into[checkSummaryView](t, w.get(t, "/api/v1/checks/summary", "/api/v1/checks/summary", w.viewer), 200)
	if got.Incidents != 1 {
		t.Fatal(got.Incidents)
	}
}

func TestFR_CHECK_06_C2_05_AHubWithoutARouteIsShownAsAConfigurationError(t *testing.T) {
	w := newCheckWorld(t)
	c := w.add(t, "a")
	w.cycle(t, c.ID, w.clock.Now(), true, 5, false)
	w.metrics(t, "UPDATE check_state SET last_error = 'hub_offline'")
	got := w.check(t, c.ID).Check
	if got.ConfigError == nil || *got.ConfigError != "hub_offline" || got.Status != "ok" {
		t.Fatal(got.ConfigError, got.Status)
	}
	if listed := w.listed(t, "").Items[0]; listed.ConfigError == nil || *listed.ConfigError != "hub_offline" {
		t.Fatal(listed.ConfigError)
	}
	w.metrics(t, "UPDATE check_state SET last_error = 'timeout'")
	if got := w.check(t, c.ID).Check; got.ConfigError != nil {
		t.Fatal("a failed target is not a configuration error", *got.ConfigError)
	}
}

func TestFR_CHECK_08_09_C2_06_RunNowIsNotCountedInUptimeOrTheBar(t *testing.T) {
	w := newCheckWorld(t)
	w.clock.Advance(day)
	w.signIn(t)
	c := w.add(t, "a")
	now := w.clock.Now().Truncate(time.Hour).Add(30 * time.Minute)
	w.clock.Advance(now.Sub(w.clock.Now()))
	for i := range 100 {
		w.cycle(t, c.ID, now.Add(-time.Duration(i)*time.Second*10), true, 5, false)
	}
	for i := range 6 {
		w.metrics(t, "INSERT INTO check_results (check_id, ts, ok, latency_ms, error, trigger) VALUES (?, ?, 0, 900, 'timeout', 'manual')",
			c.ID, now.Add(-time.Duration(i)*time.Second*10-time.Second).Unix())
	}
	got := w.check(t, c.ID)
	if *got.Check.Uptime.Pct24h != 100 || *got.Check.Uptime.Pct90d != 100 || got.History[len(got.History)-1].State != "ok" {
		t.Fatal(*got.Check.Uptime.Pct24h, *got.Check.Uptime.Pct90d, got.History)
	}
	if got.Recent[0].Trigger != "scheduled" || len(got.Recent) != 20 || got.Recent[1].Trigger != "manual" {
		t.Fatal("manual results stay in the recent ones", got.Recent[:2])
	}
	summary := into[checkSummaryView](t, w.get(t, "/api/v1/checks/summary", "/api/v1/checks/summary", w.viewer), 200)
	if *summary.UptimePct != 100 || *summary.ResponseMS != 5 {
		t.Fatal(*summary.UptimePct, *summary.ResponseMS)
	}
}
