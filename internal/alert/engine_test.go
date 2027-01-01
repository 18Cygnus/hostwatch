package alert

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/readmodel"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func (w *world) want(query string, rows ...string) {
	w.t.Helper()
	if got := w.column(query); !slices.Equal(got, rows) {
		w.t.Errorf("%s:\ngot  %q\nwant %q", query, got, rows)
	}
}

func (w *world) metricColumn(query string, args ...any) (out []string) {
	w.t.Helper()
	if err := w.db.Metrics.Reader.Do(context.Background(), func(tx *sqlitex.Tx) error {
		rows, err := tx.Query(query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				return err
			}
			out = append(out, s)
		}
		return rows.Err()
	}); err != nil {
		w.t.Fatal(query, err)
	}
	return out
}

const incidentsByTitle = `SELECT title || ' | ' || severity || ' | ' || status FROM incidents ORDER BY title`

func TestFR_INC_01_L2_TitlesCarryTheNameAndTheNumber(t *testing.T) {
	w := newWorld(t)
	w.only("disk_almost_full", "cpu_busy", "ram_low", "check_failing", "tls_expiring", "host_rebooted", "backup_stale")
	c := w.check("storefront", "")
	c.runs, c.failing = true, true
	h := w.host("db-1")
	h.up, h.disk, h.cpu, h.mem = true, 91.25, 97, 8
	w.wait(12 * time.Minute)
	w.exec("UPDATE checks SET type = 'http', target = 'https://example.test'")
	w.metric("UPDATE check_state SET tls_days_left = 3")
	w.exec("UPDATE backup_settings SET last_success_at = 1")
	h.booted, h.due = w.clock.Elapsed()-44*time.Second, w.clock.Elapsed()
	w.wait(time.Minute)
	w.want(incidentsByTitle,
		"Backups are stale | warn | open",
		"db-1 CPU at 97% | warn | open",
		"db-1 disk /var at 91.3% | warn | open",
		"db-1 has 8% memory available | warn | open",
		"db-1 rebooted | warn | open",
		"storefront certificate expires soon | warn | open",
		"storefront is failing | crit | open")
	w.want(`SELECT coalesce(metric_key, '-') || ' ' || coalesce(threshold, '-') || ' ' || coalesce(observed_value, '-') || ' ' ||
		coalesce(note, '-') || ' ' || coalesce(host_name, '-') || ' ' || coalesce(check_name, '-') || ' ' || (check_id IS NOT NULL)
		FROM incidents ORDER BY title`,
		"backup_age 36.0 - - - - 0",
		"cpu 85.0 97.0 - db-1 - 0",
		"disk 90.0 91.25 Mount: /var db-1 - 0",
		"mem_available 10.0 8.0 - db-1 - 0",
		"uptime 180.0 45.0 - db-1 - 0",
		"tls_days_left 14.0 3.0 - - storefront 1",
		"check_latency_ms - - - - storefront 1")
	w.want(`SELECT lede FROM incidents ORDER BY title`,
		"There has been no successful backup for more than 36 hours.",
		"CPU on db-1 is above 85%.",
		"/var on db-1 is above 90% used.",
		"Available memory on db-1 is below 10%.",
		"db-1 restarted and had been up for 45s.",
		"The TLS certificate of storefront has fewer than 14 days left.",
		"example.test: it failed, 3 checks in a row.")
	w.want(`SELECT metric_label FROM incidents ORDER BY title`,
		"Hours since the last backup",
		"CPU %",
		"Disk used %",
		"Available memory %",
		"Uptime (seconds)",
		"Days left on the certificate",
		"Response time (ms)")
	w.want(`SELECT type || ' ' || hot || ' ' || actor_label FROM incident_events GROUP BY 1`, "opened 1 system")
}

func TestFR_INC_01_L2_ALongCheckNameKeepsTheTitleWithinItsLimit(t *testing.T) {
	w := newWorld(t)
	w.only("check_failing")
	w.host("a")
	c := w.check(strings.Repeat("é", 100), "")
	c.runs, c.failing = true, true
	w.wait(5 * time.Minute)
	w.want("SELECT length(title) FROM incidents", "111")
	w.exec("DELETE FROM incidents")
	long := w.check(strings.Repeat("x", 100)+strings.Repeat("y", 0), "")
	w.exec("UPDATE checks SET name = ? WHERE id = ?", strings.Repeat("z", 100), long.id)
	long.runs, long.failing = true, true
	w.wait(5 * time.Minute)
	w.want("SELECT max(length(title)) <= 120 FROM incidents", "1")
}

func TestFR_ALERT_07_L2_04_ThirtyHostsDieAndReturn(t *testing.T) {
	oneGoroutine(t)
	w := newWorld(t)
	for i := range 30 {
		name := fmt.Sprintf("h%02d", i)
		h := w.host(name)
		h.up = true
		c := w.check("chk-"+name, name)
		c.runs = true
	}
	w.wait(10 * time.Minute)
	for _, h := range w.hosts {
		h.up, h.cpu, h.disk = false, 99, 99
	}
	for _, c := range w.checks {
		c.failing = true
	}
	w.wait(20 * time.Minute)
	w.want("SELECT rule_kind || ' ' || count(*) || ' ' || status FROM incidents GROUP BY rule_kind, status", "host_offline 30 open")
	w.want("SELECT count(*) || ' ' || count(DISTINCT incident_id) FROM incident_events WHERE type = 'held_back'", "30 30")
	quiet := w.db.Hostwatch.Writer.Commits()
	w.wait(5 * time.Minute)
	if after := w.db.Hostwatch.Writer.Commits(); after != quiet {
		t.Error("a hub with nothing new to say wrote", after-quiet, "transactions")
	}
	for _, h := range w.hosts {
		h.up, h.cpu, h.disk, h.due = true, 10, 20, w.clock.Elapsed()
	}
	for _, c := range w.checks {
		c.failing = false
	}
	w.wait(10 * time.Minute)
	w.want("SELECT rule_kind || ' ' || count(*) || ' ' || status || ' ' || resolve_reason FROM incidents GROUP BY rule_kind, status, resolve_reason",
		"host_offline 30 resolved recovered")
}

func TestFR_ALERT_04_L2_08_AValueReceivedMoreThanTenMinutesAgoIsNoData(t *testing.T) {
	w := newWorld(t)
	w.only("disk_almost_full")
	h := w.host("a")
	h.up, h.disk = true, 99
	w.wait(5 * time.Minute)
	w.want("SELECT status FROM incidents", "open")
	w.exec("DELETE FROM incidents")
	h.up = false
	rejected := func(minutes int) {
		for range minutes * 4 {
			w.clock.Advance(15 * time.Second)
			w.engine.Poke(h.id, nil)
			w.evaluate(true)
		}
	}
	rejected(9)
	w.want("SELECT status FROM incidents", "open")
	rejected(2)
	if _, noData := w.engine.Condition(w.rule("disk_almost_full")); !noData {
		t.Error("an old value is still judged")
	}
}

func TestFR_ALERT_04_L2_09_ANewThresholdAppliesAtTheNextEvaluationWithoutASecondIncident(t *testing.T) {
	w := newWorld(t)
	w.only("cpu_busy")
	h := w.host("a")
	h.up, h.cpu = true, 90
	w.wait(12 * time.Minute)
	w.want("SELECT status FROM incidents", "open")
	w.exec(`UPDATE alert_rules SET params_json = '{"metric":"cpu","op":"gt","threshold":95,"clear":93,"recover_for_seconds":120}' WHERE id = ?`, w.rule("cpu_busy"))
	w.wait(3 * time.Minute)
	w.want("SELECT status || ' ' || coalesce(resolve_reason, '-') FROM incidents", "resolved recovered")
}

func escalation(w *world) (first, second string) {
	w.only("disk_almost_full")
	first = w.newRule("host_offline", "today", `{"recover_samples":2}`, 180)
	second = w.newRule("host_offline", "wake", `{"recover_samples":2}`, 600)
	return first, second
}

func TestFR_ALERT_13_K3_01_AChangeInHostwatchDBIsJudgedAtTheNextEvaluation(t *testing.T) {
	w := newWorld(t)
	w.only("backup_stale")
	added := w.newRule("metric_threshold", "today", `{"metric":"cpu","op":"gt","threshold":90,"recover_for_seconds":0}`, 0)
	for _, line := range []string{"up h1", "cpu h1 80", "backup 10h", "wait 2m"} {
		w.step(line, true)
	}
	count := func(rule string) string {
		return w.column("SELECT count(*) FROM incidents WHERE rule_id = ?", rule)[0]
	}
	if count(added) != "0" || count(w.rule("backup_stale")) != "0" {
		t.Fatal("alerts before any change", w.summary())
	}
	w.exec("UPDATE alert_rules SET params_json = json_set(params_json, '$.threshold', 70) WHERE id = ?", added)
	w.exec("UPDATE backup_settings SET stale_after_hours = 2")
	w.wait(15 * time.Second)
	if count(added) != "1" || count(w.rule("backup_stale")) != "1" {
		t.Fatal("the changes are not used", w.summary())
	}
}

type counted struct {
	context.Context
	left atomic.Int64
	do   func()
}

func (c *counted) Done() <-chan struct{} {
	if c.left.Add(-1) == 0 {
		c.do()
	}
	return c.Context.Done()
}

func TestFR_ALERT_13_K3_01_AChangeCommittedWhileTheRulesAreReadIsJudgedNext(t *testing.T) {
	w := newWorld(t)
	w.only()
	change := func(seconds int) { w.exec("UPDATE alert_rules SET for_seconds = ?", seconds) }
	for step := 1; step <= 24; step++ {
		change(0)
		ctx := &counted{Context: t.Context(), do: func() { change(step) }}
		ctx.left.Store(int64(step))
		if err := w.engine.Evaluate(ctx, false); err != nil {
			t.Fatal(err)
		}
		w.evaluate(false)
		committed := w.column("SELECT for_seconds FROM alert_rules LIMIT 1")[0]
		if got := strconv.Itoa(w.engine.rules[0].ForSeconds); ctx.left.Load() > 0 || got != committed {
			t.Fatalf("change at step %d: judged with %s s, committed %s s", step, got, committed)
		}
	}
}

func TestNFR_02_K3_01_RulesAreNotReadAgainWhileHostwatchDBIsUnchanged(t *testing.T) {
	w := newWorld(t)
	w.only()
	allocations := func() float64 {
		w.evaluate(true)
		return testing.AllocsPerRun(20, func() { w.evaluate(false) })
	}
	before := allocations()
	for range 200 {
		id := w.newRule("metric_threshold", "today", `{"metric":"cpu","op":"gt","threshold":90,"recover_for_seconds":0}`, 0)
		w.exec("UPDATE alert_rules SET enabled = 0 WHERE id = ?", id)
	}
	if more := allocations() - before; more > 1000 {
		t.Errorf("200 rules that are off add %.0f allocations to every evaluation of an unchanged hub", more)
	}
}

func TestFR_ALERT_07_L2_TwoOfflineRulesDoNotHoldEachOtherAndTheOldestTakesWhatItHolds(t *testing.T) {
	w := newWorld(t)
	first, second := escalation(w)
	w.exec("UPDATE alert_rules SET enabled = 1, urgency = 'today' WHERE id = ?", w.rule("check_failing"))
	h := w.host("a")
	h.up = true
	check := w.check("web", "a")
	check.runs = true
	w.wait(5 * time.Minute)
	h.up, h.disk, check.failing = false, 99, true
	w.wait(20 * time.Minute)
	w.want(fmt.Sprintf(`SELECT (rule_id = '%s') || ' ' || (rule_id = '%s') || ' ' || urgency || ' ' || status || ' ' ||
		(SELECT count(*) FROM incident_events WHERE incident_id = i.id AND type = 'held_back') FROM incidents i ORDER BY opened_at`, first, second),
		"1 0 today open 1", "0 1 wake open 0")
	w.want("SELECT count(*) FROM incidents", "2")
	h.up, h.due, check.failing = true, w.clock.Elapsed(), false
	w.wait(3 * time.Minute)
	w.want("SELECT status || ' ' || count(*) FROM incidents WHERE rule_kind = 'host_offline' GROUP BY status", "resolved 2")
	w.want("SELECT count(*) FROM incidents WHERE rule_kind = 'metric_threshold' AND status = 'open'", "1")
}

func TestFR_ALERT_16_K3_01_AnAlertOfTheOldMetricIsOutOfScopeAndNotRecovered(t *testing.T) {
	w := newWorld(t)
	w.only()
	rule := w.newRule("metric_threshold", "today", `{"metric":"cpu","op":"gt","threshold":90,"recover_for_seconds":0}`, 0)
	h := w.host("a")
	h.up, h.cpu = true, 99
	w.wait(5 * time.Minute)
	w.want("SELECT status FROM incidents", "open")
	w.exec(`UPDATE alert_rules SET params_json = '{"metric":"mem_available","op":"lt","threshold":10,"recover_for_seconds":0}' WHERE id = ?`, rule)
	w.wait(time.Minute)
	w.want("SELECT status || ' ' || resolve_reason FROM incidents", "resolved out_of_scope")
}

func TestFR_ALERT_07_K3_01_ALaterOfflineRuleOfTheSameUrgencyOpensItsOwnAlert(t *testing.T) {
	w := newWorld(t)
	w.only()
	w.newRule("host_offline", "wake", `{"recover_samples":2}`, 180)
	w.newRule("host_offline", "wake", `{"recover_samples":2}`, 600)
	h := w.host("a")
	h.up = true
	w.wait(5 * time.Minute)
	h.up = false
	w.wait(20 * time.Minute)
	w.want("SELECT status FROM incidents", "open", "open")
}

func TestFR_ALERT_16_L2_LeavingTheScopeBetweenTwoTicksStartsTheWindowAgain(t *testing.T) {
	w := newWorld(t)
	w.only("disk_almost_full")
	h := w.host("a")
	h.up, h.disk = true, 99
	w.wait(105 * time.Second)
	home := w.column("SELECT group_id FROM hosts WHERE id = ?", h.id)[0]
	w.exec("UPDATE alert_rules SET scope_type = 'group', scope_id = ? WHERE id = ?", home, w.rule("disk_almost_full"))
	w.step("move a away", true)
	w.push(h)
	w.exec("UPDATE hosts SET group_id = ? WHERE id = ?", home, h.id)
	w.wait(105 * time.Second)
	w.want("SELECT status FROM incidents")
	w.wait(45 * time.Second)
	w.want("SELECT status FROM incidents", "open")
}

func TestFR_ALERT_16_L2_AReportFromBeforeAResetDoesNotBringAHostBack(t *testing.T) {
	w := newWorld(t)
	w.only("host_offline")
	h := w.host("a")
	h.up = true
	w.wait(5 * time.Minute)
	h.up = false
	w.wait(4 * time.Minute)
	h.up, h.due = true, w.clock.Elapsed()
	w.wait(time.Minute)
	h.up = false
	w.enable("host_offline", false)
	w.enable("host_offline", true)
	w.reopen("host_offline", "a")
	w.evaluate(true)
	w.push(h)
	w.want("SELECT status FROM incidents", "open")
	w.clock.Advance(15 * time.Second)
	w.push(h)
	w.want("SELECT status || ' ' || resolve_reason FROM incidents", "resolved recovered")
}

func TestFR_ALERT_07_L2_OnlyAHolderOfAtLeastTheSameUrgencyHolds(t *testing.T) {
	for urgency, want := range map[string][]string{"log": {"host_offline open", "metric_threshold open"}, "today": {"host_offline open"}} {
		w := newWorld(t)
		w.only("host_offline", "cpu_busy")
		w.exec("UPDATE alert_rules SET urgency = ? WHERE id = ?", urgency, w.rule("host_offline"))
		w.exec("UPDATE alert_rules SET urgency = 'today', for_seconds = 600 WHERE id = ?", w.rule("cpu_busy"))
		w.exec(`UPDATE alert_rules SET kind = 'check_failing', params_json = '{"fail_count":2,"recover_count":2}', for_seconds = 600 WHERE id = ?`, w.rule("cpu_busy"))
		if urgency == "log" {
			want = []string{"check_failing open", "host_offline open"}
		}
		w.host("a").up = true
		c := w.check("web", "a")
		c.runs = true
		w.wait(5 * time.Minute)
		w.host("a").up, c.failing = false, true
		w.wait(20 * time.Minute)
		w.want("SELECT rule_kind || ' ' || status FROM incidents ORDER BY 1", want...)
	}
}

func TestFR_ALERT_07_L2_ACheckWaitsOnlyForAnOfflineRuleThatWouldHoldItInTime(t *testing.T) {
	for name, c := range map[string]struct {
		urgency string
		seconds int
		opens   bool
	}{"same urgency at 300 seconds": {"wake", 300, false}, "slower than 300 seconds": {"wake", 301, true},
		"lower urgency": {"today", 180, true}} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.only("host_offline", "check_failing")
			w.exec("UPDATE alert_rules SET urgency = ?, for_seconds = ? WHERE id = ?", c.urgency, c.seconds, w.rule("host_offline"))
			h := w.host("a")
			h.up = true
			check := w.check("web", "a")
			check.runs = true
			w.wait(5 * time.Minute)
			h.up, check.failing = false, true
			w.wait(2 * time.Minute)
			w.want("SELECT count(*) FROM incidents", map[bool]string{true: "1", false: "0"}[c.opens])
		})
	}
}

func TestFR_METRIC_09_L2_AfterARestoreAHostThatNeverReportedSinceIsJudged(t *testing.T) {
	for name, c := range map[string]struct {
		created, restored time.Duration
		want              string
	}{"created before the restore": {-time.Hour, 0, "1"}, "created after the restore": {time.Hour, 0, "0"}, "never restored": {-time.Hour, -1, "0"}} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.only("host_offline")
			if c.restored == 0 {
				w.exec("UPDATE hub_settings SET restored_at = ?", w.clock.Now().Unix())
			}
			h := w.host("a")
			w.exec("UPDATE hosts SET created_at = ? WHERE id = ?", w.clock.Now().Add(c.created).Unix(), h.id)
			w.restart()
			wait := 10*time.Minute + 165*time.Second
			if c.restored != 0 {
				wait = time.Hour
			}
			w.wait(wait)
			w.want("SELECT count(*) FROM incidents", "0")
			w.wait(30 * time.Second)
			w.want("SELECT count(*) FROM incidents", c.want)
		})
	}
}

func TestFR_METRIC_09_L2_TheGraceFollowsTheLongestIntervalAndNeverGoesUnderAMinute(t *testing.T) {
	for name, c := range map[string]struct {
		factor int
		every  time.Duration
		grace  time.Duration
	}{"four long intervals": {4, time.Minute, 4 * time.Minute}, "no grace factor": {0, 15 * time.Second, time.Minute}} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.only("host_offline")
			w.exec("UPDATE hub_settings SET startup_grace_intervals = ?", c.factor)
			h := w.host("a")
			h.every, h.up = c.every, true
			w.wait(10 * time.Minute)
			h.up = false
			w.restart()
			threshold := max(3*time.Minute, 3*c.every)
			w.wait(c.grace + threshold - 15*time.Second)
			w.want("SELECT count(*) FROM incidents", "0")
			w.wait(30 * time.Second)
			w.want("SELECT count(*) FROM incidents", "1")
		})
	}
}

func TestFR_ALERT_05_3_L2_AnOfflineRuleThatIgnoresMissingDataNeverFires(t *testing.T) {
	w := newWorld(t)
	w.only("host_offline", "check_failing")
	w.exec("UPDATE alert_rules SET ignore_no_data = 1 WHERE id = ?", w.rule("host_offline"))
	h := w.host("a")
	h.up = true
	c := w.check("web", "a")
	c.runs = true
	w.wait(5 * time.Minute)
	h.up, c.failing = false, true
	w.wait(10 * time.Minute)
	w.want("SELECT rule_kind || ' ' || status FROM incidents", "check_failing open")
	w.exec("UPDATE alert_rules SET ignore_no_data = 0 WHERE id = ?", w.rule("host_offline"))
	w.wait(30 * time.Second)
	w.want("SELECT rule_kind FROM incidents ORDER BY 1", "check_failing", "host_offline")
	w.exec("UPDATE alert_rules SET ignore_no_data = 1 WHERE id = ?", w.rule("host_offline"))
	w.wait(30 * time.Second)
	w.want("SELECT resolve_reason FROM incidents WHERE rule_kind = 'host_offline'", "out_of_scope")
}

func TestFR_ALERT_07_L2_AFinishedCheckIsJudgedAtOnceAndIsNotAHostReport(t *testing.T) {
	w := newWorld(t)
	w.only("host_offline", "check_failing")
	h := w.host("a")
	h.up = true
	bound, alone := w.check("web", "a"), w.check("public", "")
	w.storeCheck(bound)
	w.storeCheck(alone)
	w.wait(5 * time.Minute)
	finished := func(c *simCheck, host string) {
		c.failing = true
		w.probe(c)
		w.probe(c)
		w.engine.Checked(host)
		w.evaluate(false)
	}
	finished(alone, "")
	w.want("SELECT check_name FROM incidents", "public")
	h.up = false
	for range 24 {
		w.clock.Advance(15 * time.Second)
		finished(bound, h.id)
		w.evaluate(true)
	}
	w.want("SELECT rule_kind || ' ' || coalesce(check_name, '-') FROM incidents ORDER BY 1", "check_failing public", "host_offline -")
}

func TestFR_METRIC_09_L2_AFrozenHubStartsAgainThoughItsWallClockStoodStill(t *testing.T) {
	w := newWorld(t)
	w.only("host_offline")
	h := w.host("a")
	h.up = true
	w.wait(5 * time.Minute)
	w.clock.Advance(4 * time.Minute)
	w.clock.Jump(-4 * time.Minute)
	w.evaluate(true)
	w.want("SELECT count(*) FROM incidents", "0")
}

func TestFR_ALERT_04_L2_PushesDoNotStandInForTicks(t *testing.T) {
	w := newWorld(t)
	w.only("disk_almost_full")
	h := w.host("a")
	h.disk = 99
	w.evaluate(true)
	for range 20 {
		w.clock.Advance(15 * time.Second)
		w.push(h)
	}
	w.want("SELECT count(*) FROM incidents", "0")
}

func TestFR_ALERT_16_L2_AResetCancelsTheEvaluationThatIsRunning(t *testing.T) {
	w := newWorld(t)
	w.only("disk_almost_full")
	w.exec("UPDATE alert_rules SET for_seconds = 0")
	w.judgedAfter(func() { w.engine.Reset(w.rule("disk_almost_full")) })
	w.want("SELECT count(*) FROM incidents", "0")
	w.evaluate(true)
	w.want("SELECT count(*) FROM incidents", "1")
}

func TestFR_ALERT_04_L2_AHostThatLeftTheScopeForOneTickStartsAgain(t *testing.T) {
	w := newWorld(t)
	w.only("disk_almost_full")
	w.exec("INSERT INTO groups (id, name) VALUES ('grp_00000000000000000000000001', 'db')")
	w.exec("UPDATE alert_rules SET scope_type = 'group', scope_id = 'grp_00000000000000000000000001' WHERE id = ?", w.rule("disk_almost_full"))
	h := w.host("a")
	w.exec("UPDATE hosts SET group_id = 'grp_00000000000000000000000001'")
	h.up, h.disk = true, 99
	w.wait(90 * time.Second)
	w.exec("UPDATE hosts SET group_id = 'grp_01JFSEED000000000000000101'")
	w.wait(15 * time.Second)
	w.exec("UPDATE hosts SET group_id = 'grp_00000000000000000000000001'")
	w.wait(90 * time.Second)
	w.want("SELECT count(*) FROM incidents", "0")
	w.wait(45 * time.Second)
	w.want("SELECT count(*) FROM incidents", "1")
}

func TestFR_ALERT_07_L2_ALatchedHolderKeepsItsChecksOutOfPending(t *testing.T) {
	w := newWorld(t)
	w.only("host_offline", "check_failing")
	h := w.host("a")
	h.up = true
	c := w.check("web", "a")
	c.runs = true
	w.wait(5 * time.Minute)
	h.up, c.failing = false, true
	w.wait(5 * time.Minute)
	w.resolve("host_offline", "a")
	w.wait(3 * time.Minute)
	if pending, _ := w.engine.Condition(w.rule("check_failing")); pending {
		t.Error("a check held by a closed incident counts as pending")
	}
	w.want("SELECT rule_kind || ' ' || status FROM incidents", "host_offline resolved")
}

func (w *world) judgedAfter(change func()) {
	w.t.Helper()
	h := w.host("a")
	h.disk = 99
	w.exec("UPDATE alert_rules SET enabled = 0")
	w.push(h)
	w.changedUnderWay("disk_almost_full", change)
}

func (w *world) changedUnderWay(preset string, change func()) {
	w.t.Helper()
	w.exec("UPDATE alert_rules SET enabled = 1 WHERE id = ?", w.rule(preset))
	p := &pass{ctx: context.Background(), now: w.clock.Elapsed(), wall: w.clock.Now(), all: true, covered: map[string]string{}}
	if err := w.engine.read(p); err != nil {
		w.t.Fatal(err)
	}
	change()
	for _, r := range p.rules {
		w.engine.judgeRule(p, r)
	}
}

func TestFR_ALERT_16_L2_05_TheOpeningTransactionLooksAgain(t *testing.T) {
	for name, change := range map[string]string{
		"the rule was switched off": "UPDATE alert_rules SET enabled = 0",
		"the host was paused":       "UPDATE hosts SET paused_at = 1",
		"the disk was switched off": "INSERT INTO disk_alerts_off (host_id, mount, off_at) VALUES ('hst_00000000000000000000000001', '/var', 1)",
		"the pair was latched": `INSERT INTO incidents (id, rule_name, rule_kind, urgency, severity, dedup_key, subject_type, status,
			title, resolved_at, resolve_reason, manual_latch)
			SELECT 'inc_00000000000000000000000001', 'r', kind, urgency, 'warn', id || '|host:hst_00000000000000000000000001|mount:/var', 'host',
			'resolved', 't', 1, 'manual', 1 FROM alert_rules WHERE preset_key = 'disk_almost_full'`,
		"a holder appeared": `INSERT INTO incidents (id, rule_name, rule_kind, urgency, severity, dedup_key, subject_type, host_id, title)
			VALUES ('inc_00000000000000000000000001', 'r', 'host_offline', 'wake', 'crit', 'x', 'host', 'hst_00000000000000000000000001', 't')`,
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.only("disk_almost_full")
			w.exec("UPDATE alert_rules SET for_seconds = 0")
			w.judgedAfter(func() { w.exec(change) })
			w.want("SELECT count(*) FROM incidents WHERE rule_kind = 'metric_threshold' AND status = 'open'", "0")
		})
	}
}

func TestFR_ALERT_16_L2_05_ACheckPausedOrDeletedUnderAnEvaluationOpensNothing(t *testing.T) {
	for change, want := range map[string]string{"SELECT 1": "1", "UPDATE checks SET paused_at = 1": "0", "DELETE FROM checks": "0"} {
		w := newWorld(t)
		w.only()
		w.check("web", "")
		w.step("https web", true)
		w.probe(w.checks["web"])
		w.step("cert web 3", true)
		w.changedUnderWay("tls_expiring", func() { w.exec(change) })
		w.want("SELECT count(*) FROM incidents", want)
	}
}

func TestFR_ALERT_04_L2_TheOfflineThresholdNeverGoesUnderAMinute(t *testing.T) {
	w := newWorld(t)
	w.only("host_offline")
	w.exec("UPDATE alert_rules SET for_seconds = 0")
	h := w.host("a")
	h.up = true
	w.wait(5 * time.Minute)
	h.up = false
	w.wait(45 * time.Second)
	w.want("SELECT count(*) FROM incidents", "0")
	w.wait(30 * time.Second)
	w.want("SELECT count(*) FROM incidents", "1")
}

func TestFR_ALERT_16_L2_AnIncidentOfTheOldMetricIsOutOfScopeAndNotRecovered(t *testing.T) {
	w := newWorld(t)
	w.only("disk_almost_full")
	h := w.host("a")
	h.up, h.disk = true, 99
	w.wait(5 * time.Minute)
	w.exec(`UPDATE alert_rules SET params_json = '{"metric":"cpu","op":"gt","threshold":85,"clear":75,"recover_for_seconds":0}' WHERE enabled`)
	w.wait(30 * time.Second)
	w.want("SELECT status || ' ' || resolve_reason FROM incidents", "resolved out_of_scope")
	w.want("SELECT text FROM incident_events WHERE type = 'resolved'", "Closed because the rule no longer covers it")
}

func TestFR_ALERT_16_U8d_AServerStillInTheGroupIsNotNamedAsTheReason(t *testing.T) {
	w := newWorld(t)
	w.only("disk_almost_full")
	group := w.group("Production")
	w.exec("UPDATE alert_rules SET scope_type = 'group', scope_id = ? WHERE enabled", group)
	h := w.host("a")
	h.up, h.disk = true, 99
	w.exec("UPDATE hosts SET group_id = ?", group)
	w.wait(5 * time.Minute)
	w.exec(`UPDATE alert_rules SET params_json = '{"metric":"cpu","op":"gt","threshold":85,"clear":75,"recover_for_seconds":0}' WHERE enabled`)
	w.wait(30 * time.Second)
	w.want("SELECT text FROM incident_events WHERE type = 'resolved'", "Closed because the rule no longer covers it")
}

func TestFR_ALERT_16_U8d_AnIncidentClosedByAMoveNamesTheGroupTheRuleWatches(t *testing.T) {
	w := newWorld(t)
	w.only("host_offline", "check_failing")
	old, next := w.group("Production"), w.group("Edge")
	w.exec("UPDATE alert_rules SET scope_type = 'group', scope_id = ? WHERE enabled", old)
	h := w.host("web-1")
	h.up = true
	c := w.check("Web health", "web-1")
	c.runs = true
	w.exec("UPDATE hosts SET group_id = ?", old)
	w.exec("UPDATE checks SET group_id = ?", old)
	w.wait(5 * time.Minute)
	c.failing = true
	w.wait(5 * time.Minute)
	h.up = false
	w.wait(10 * time.Minute)
	w.want("SELECT rule_kind || ' ' || status FROM incidents ORDER BY rule_kind", "check_failing open", "host_offline open")
	w.exec("UPDATE hosts SET group_id = ?", next)
	w.exec("UPDATE checks SET group_id = ?", next)
	w.wait(30 * time.Second)
	w.want(`SELECT e.text FROM incident_events e JOIN incidents i ON i.id = e.incident_id WHERE e.type = 'resolved' ORDER BY i.rule_kind`,
		"Closed because the rule watches only group Production, and the check Web health is in group Edge",
		"Closed because the rule watches only group Production, and web-1 is in group Edge")
}

func TestFR_ALERT_04_L2_ARebootIsReportedOnceEvenWhenItResolvesWhileTheUptimeIsStillLow(t *testing.T) {
	w := newWorld(t)
	w.only("host_rebooted")
	w.exec(`UPDATE alert_rules SET params_json = '{"uptime_below_seconds":3600,"auto_resolve_seconds":60}' WHERE enabled`)
	h := w.host("a")
	h.up = true
	w.wait(2 * time.Minute)
	h.booted = w.clock.Elapsed()
	w.wait(20 * time.Minute)
	w.want("SELECT status FROM incidents", "resolved")
}

func TestFR_ALERT_13_3_L2_AHubThatNeverMadeABackupIsStaleOnlyOnceItIsOldEnough(t *testing.T) {
	for age, want := range map[time.Duration]string{2 * time.Hour: "0", 37 * time.Hour: "1"} {
		w := newWorld(t)
		w.only("backup_stale")
		w.exec("UPDATE hub_settings SET created_at = ?", w.clock.Now().Add(-age).Unix())
		w.exec("UPDATE backup_settings SET last_success_at = NULL")
		w.wait(time.Minute)
		w.want("SELECT count(*) FROM incidents", want)
		w.exec("UPDATE backup_settings SET enabled = 0")
		w.wait(30 * time.Second)
		w.want("SELECT count(*) FROM incidents WHERE status = 'open'", "0")
	}
}

func TestFR_ALERT_13_3_C4_ASuccessDatedInTheFutureCountsAsNone(t *testing.T) {
	for name, c := range map[string]struct {
		ahead, age time.Duration
		want       string
	}{
		"an old hub, a success years ahead":      {4 * 365 * 24 * time.Hour, 37 * time.Hour, "1"},
		"a young hub, a success years ahead":     {4 * 365 * 24 * time.Hour, 2 * time.Hour, "0"},
		"an old hub, a success a little ahead":   {30 * time.Minute, 37 * time.Hour, "0"},
		"an old hub, a success over an hour off": {2 * time.Hour, 37 * time.Hour, "1"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.only("backup_stale")
			w.exec("UPDATE hub_settings SET created_at = ?", w.clock.Now().Add(-c.age).Unix())
			w.exec("UPDATE backup_settings SET last_success_at = ?", w.clock.Now().Add(c.ahead).Unix())
			w.wait(time.Minute)
			w.want("SELECT count(*) FROM incidents", c.want)
		})
	}
}

func TestFR_HOST_06_1_L2_APausedHostIsNeitherPendingNorMissingData(t *testing.T) {
	w := newWorld(t)
	w.only("disk_almost_full")
	h := w.host("a")
	w.exec("UPDATE hosts SET paused_at = 1")
	w.wait(30 * time.Second)
	h.up, h.disk = true, 99
	w.wait(30 * time.Second)
	if pending, noData := w.engine.Condition(w.rule("disk_almost_full")); pending || noData {
		t.Error("pending", pending, "no data", noData)
	}
}

func TestFR_ALERT_05_L2_HealthSaysNoData(t *testing.T) {
	w := newWorld(t)
	w.only("disk_will_fill", "disk_almost_full", "cpu_busy", "host_offline", "tls_expiring", "check_failing", "host_rebooted")
	w.exec("UPDATE alert_rules SET ignore_no_data = 1 WHERE id = ?", w.rule("cpu_busy"))
	w.host("a")
	refused := w.check("web", "")
	w.metric("INSERT INTO check_state (check_id, state_since, last_error) VALUES (?, 0, 'icmp_not_permitted')", refused.id)
	w.wait(30 * time.Second)
	for preset, noData := range map[string]bool{"disk_will_fill": true, "disk_almost_full": true, "cpu_busy": false,
		"host_offline": false, "tls_expiring": false, "check_failing": true, "host_rebooted": true} {
		if _, got := w.engine.Condition(w.rule(preset)); got != noData {
			t.Error(preset, "no data", got)
		}
	}
	w.want("SELECT count(*) FROM incidents", "0")
}

func TestFR_ALERT_04_L2_TheStreamAndTheEventLogFollowTheIncidents(t *testing.T) {
	w := newWorld(t)
	w.only("host_offline", "disk_almost_full")
	h := w.host("a")
	h.up = true
	w.wait(5 * time.Minute)
	h.disk = 95
	w.wait(30 * time.Second)
	offline, disk := w.rule("host_offline"), w.rule("disk_almost_full")
	if got := w.published(); !slices.Equal(got, []string{`rule.state_changed {"rule_id":"` + disk + `","state":"pending"}`}) {
		t.Error("pending", got)
	}
	w.wait(3 * time.Minute)
	incident := w.column("SELECT id FROM incidents")[0]
	want := []string{`incident.changed {"incident_id":"` + incident + `","change":"opened","status":"open","severity":"warn","host_id":"` + h.id + `","check_id":null}`,
		`rule.state_changed {"rule_id":"` + disk + `","state":"firing"}`}
	if got := w.published(); !slices.Equal(got, want) {
		t.Error("opened", got)
	}
	h.up = false
	w.wait(4 * time.Minute)
	host := w.column("SELECT id FROM incidents WHERE rule_kind = 'host_offline'")[0]
	got := w.published()
	if len(got) != 3 || got[0] != `rule.state_changed {"rule_id":"`+disk+`","state":"firing"}` ||
		!strings.Contains(got[1], `"change":"opened","status":"open","severity":"crit"`) ||
		got[2] != `rule.state_changed {"rule_id":"`+offline+`","state":"firing"}` {
		t.Error("host offline", got)
	}
	h.up, h.due, h.disk = true, w.clock.Elapsed(), 20
	w.wait(5 * time.Minute)
	wantEvents := []string{
		"incident_opened warn a disk /var at 95% " + incident,
		"host_offline crit a stopped reporting " + host,
		"host_online ok Resolved: a stopped reporting " + host,
		"incident_resolved ok Resolved: a disk /var at 95% " + incident,
	}
	slices.Sort(wantEvents)
	rows := w.metricColumn("SELECT kind || ' ' || level || ' ' || text || ' ' || incident_id FROM hub_events WHERE host_id = ?", h.id)
	slices.Sort(rows)
	if !slices.Equal(rows, wantEvents) {
		t.Errorf("events %q\nwant %q", rows, wantEvents)
	}
	w.want("SELECT text FROM incident_events WHERE type = 'recovered' ORDER BY text", "Recovered after 4m 30s", "Recovered. The alert was open for 7m 45s")
}

func TestFR_ALERT_04_L2_10_ARuleWithOneBrokenPairKeepsJudgingTheOthers(t *testing.T) {
	oneGoroutine(t)
	w := newWorld(t)
	w.only("disk_almost_full")
	for i := range 30 {
		h := w.host(fmt.Sprintf("h%02d", i))
		h.up = true
	}
	broken := w.host("h07")
	w.exec(fmt.Sprintf("CREATE TRIGGER poison BEFORE INSERT ON incidents WHEN new.host_id = '%s' BEGIN SELECT RAISE(ABORT, 'poison'); END", broken.id))
	for _, h := range w.hosts {
		h.disk = 99
	}
	w.wait(10 * time.Minute)
	w.want("SELECT count(*) || ' ' || count(DISTINCT host_id) FROM incidents", "29 29")
	w.exec("DROP TRIGGER poison")
	w.wait(100 * time.Second)
	w.want("SELECT count(*) FROM incidents", "29")
	w.wait(45 * time.Second)
	w.want("SELECT count(*) FROM incidents", "30")
}

func TestFR_ALERT_14_L2_AnOutageOfTheDatabaseDoesNotCountAsAContinuousCondition(t *testing.T) {
	w := newWorld(t)
	w.only("disk_almost_full")
	h := w.host("a")
	h.up = true
	w.wait(time.Minute)
	h.disk = 99
	w.wait(time.Minute)
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	for range 20 {
		w.clock.Advance(15 * time.Second)
		w.engine.Poke(h.id, w.sample(h))
		if err := w.engine.Evaluate(cancelled, true); err == nil {
			t.Fatal("the evaluation did not fail")
		}
	}
	w.wait(100 * time.Second)
	w.want("SELECT count(*) FROM incidents", "0")
	w.wait(45 * time.Second)
	w.want("SELECT count(*) FROM incidents", "1")
}

func (w *world) invariants(tx *sqlitex.Tx) (broken []string, err error) {
	rows, err := tx.Query(`SELECT i.dedup_key || ' ' || coalesce(r.enabled, 'deleted') FROM incidents i LEFT JOIN alert_rules r ON r.id = i.rule_id
		LEFT JOIN hosts h ON h.id = i.host_id LEFT JOIN checks c ON c.id = i.check_id
		WHERE i.status IN ('open', 'ack') AND (r.enabled IS NOT 1 OR i.subject_type = 'host' AND (h.id IS NULL OR h.paused_at IS NOT NULL)
			OR i.subject_type = 'check' AND (c.id IS NULL OR c.paused_at IS NOT NULL))
		UNION ALL SELECT dedup_key || ' twice' FROM incidents WHERE status IN ('open', 'ack') GROUP BY dedup_key HAVING count(*) > 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		broken = append(broken, s)
	}
	return broken, rows.Err()
}

func TestFR_ALERT_16_L2_06_NothingStaysActiveForWhatAnAdminStoppedWhileTheEngineRuns(t *testing.T) {
	w := newWorld(t)
	w.only("disk_almost_full", "check_failing")
	w.exec("UPDATE alert_rules SET for_seconds = 0")
	for i := range 4 {
		name := fmt.Sprintf("h%d", i)
		h := w.host(name)
		h.disk = 99
		w.sample(h)
		w.check("c"+name, name)
		w.checks["c"+name].fails = 5
		w.storeCheck(w.checks["c"+name])
	}
	ctx := context.Background()
	stop := make(chan struct{})
	evaluated := make(chan time.Duration, 1)
	var engine sync.WaitGroup
	engine.Go(func() {
		for {
			for _, h := range sorted(w.hosts) {
				w.engine.Poke(h.id, w.reading(h))
			}
			since := clock.Stopwatch()
			if err := w.engine.Evaluate(ctx, true); err != nil {
				t.Error(err)
			}
			select {
			case evaluated <- since():
			default:
			}
			select {
			case <-stop:
				return
			default:
			}
		}
	})
	midway := func() {
		<-evaluated
		<-evaluated
		time.Sleep(rand.N(<-evaluated + 1))
	}
	rules := []string{w.rule("disk_almost_full"), w.rule("check_failing")}
	rounds, opened := 1000, 0
	if raceBuild {
		rounds = 300
	}
	for range rounds {
		rule, host := rules[rand.N(2)], w.host(fmt.Sprintf("h%d", rand.N(4)))
		actions := []func(*sqlitex.Tx) error{
			func(tx *sqlitex.Tx) error {
				if _, err := storeconfig.CloseRuleIncidents(ctx, tx, rule, w.closing("rule_disabled", "resolved")); err != nil {
					return err
				}
				w.engine.Reset(rule)
				_, err := tx.Exec("UPDATE alert_rules SET enabled = 0 WHERE id = ?", rule)
				return err
			},
			func(tx *sqlitex.Tx) error {
				if _, err := storeconfig.CloseHostIncidents(ctx, tx, host.id, w.closing("host_paused", "resolved")); err != nil {
					return err
				}
				w.engine.Reset(host.id)
				_, err := tx.Exec("UPDATE hosts SET paused_at = 1 WHERE id = ?", host.id)
				return err
			},
		}
		var broken []string
		if err := w.db.Hostwatch.Writer.Do(ctx, func(tx *sqlitex.Tx) (err error) {
			if broken, err = w.invariants(tx); err != nil || len(broken) > 0 {
				return err
			}
			var active int
			if err := tx.QueryRow("SELECT count(*) FROM incidents WHERE status = 'open'").Scan(&active); err != nil {
				return err
			}
			opened += active
			if err := actions[rand.N(2)](tx); err != nil {
				return err
			}
			broken, err = w.invariants(tx)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if len(broken) > 0 {
			t.Fatal(broken)
		}
		time.Sleep(rand.N(3 * time.Millisecond))
		if err := w.db.Hostwatch.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
			w.engine.Reset(rule)
			w.engine.Resume(host.id)
			if _, err := tx.Exec("UPDATE alert_rules SET enabled = 1 WHERE id = ?", rule); err != nil {
				return err
			}
			_, err := tx.Exec("UPDATE hosts SET paused_at = NULL WHERE id = ?", host.id)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		midway()
	}
	close(stop)
	engine.Wait()
	if opened < rounds/2 {
		t.Error("the engine opened too little for the race to mean anything", opened)
	}
}

type armed struct {
	*clock.Fake
	mu   sync.Mutex
	last <-chan time.Time
}

func (a *armed) After(d time.Duration) <-chan time.Time {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.last = a.Fake.After(d)
	return a.last
}

func (a *armed) pending() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.last)
}

func waitingInItsSelect() bool {
	stacks := make([]byte, 1<<20)
	for _, goroutine := range strings.Split(string(stacks[:runtime.Stack(stacks, true)]), "\n\n") {
		state, frames, _ := strings.Cut(goroutine, "\n")
		if strings.HasPrefix(frames, "github.com/18cygnus/hostwatch/internal/alert.(*Engine).Run(") {
			return strings.Contains(state, "[select")
		}
	}
	return false
}

func TestFR_ALERT_04_L2_TheLoopTicksEveryFifteenSecondsWhileHostsKeepPoking(t *testing.T) {
	w := newWorld(t)
	w.only("backup_stale")
	timers := &armed{Fake: w.clock}
	w.engine = New(w.db, w.clock, timers, w.publish, slog.New(slog.DiscardHandler))
	ctx, cancel := context.WithCancel(context.Background())
	var loop sync.WaitGroup
	loop.Go(func() { w.engine.Run(ctx) })
	defer func() {
		cancel()
		loop.Wait()
	}()
	settle := func() {
		for end := time.Now().Add(time.Minute); len(w.engine.wake) > 0 || timers.pending() > 0 || !waitingInItsSelect(); time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("the loop does not come to rest")
			}
		}
	}
	settle()
	w.exec("UPDATE backup_settings SET last_success_at = 1")
	for range 5 {
		w.engine.Poke("hst_nobody", nil)
		settle()
		w.clock.Advance(5 * time.Second)
		settle()
	}
	w.want("SELECT rule_kind FROM incidents", "backup_stale")
}

func looped(t *testing.T, w *world, publish func(string, any)) (settle func()) {
	t.Helper()
	timers := &armed{Fake: w.clock}
	w.engine = New(w.db, w.clock, timers, publish, slog.New(slog.DiscardHandler))
	ctx, cancel := context.WithCancel(context.Background())
	var loop sync.WaitGroup
	loop.Go(func() { w.engine.Run(ctx) })
	t.Cleanup(func() {
		cancel()
		loop.Wait()
	})
	settle = func() {
		t.Helper()
		for end := time.Now().Add(20 * time.Second); len(w.engine.wake) > 0 || timers.pending() > 0 || !waitingInItsSelect(); time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("the loop does not come to rest")
			}
		}
	}
	settle()
	return settle
}

func twoHot(t *testing.T, publish func(*world, string)) (w *world, settle func()) {
	t.Helper()
	w = newWorld(t)
	w.only()
	w.newRule("metric_threshold", "today", `{"metric":"cpu","op":"gt","threshold":90,"recover_for_seconds":0}`, 60)
	first, second := w.host("a"), w.host("b")
	first.cpu, second.cpu = 99, 99
	settle = looped(t, w, func(name string, _ any) { publish(w, name) })
	report := func(h *simHost) {
		w.engine.Poke(h.id, w.sample(h))
		settle()
	}
	report(first)
	w.clock.Advance(5 * time.Millisecond)
	report(second)
	w.clock.Advance(15*time.Second - 5*time.Millisecond)
	settle()
	for range 3 {
		report(first)
		report(second)
		w.clock.Advance(15 * time.Second)
		settle()
	}
	return w, settle
}

func TestFR_ALERT_04_K3_03_ASecondServerDueDuringAnEvaluationOpensAfterAPauseAsLongAsIt(t *testing.T) {
	var slow sync.Once
	w, settle := twoHot(t, func(w *world, name string) {
		if name == "incident.changed" {
			slow.Do(func() { w.clock.Advance(10 * time.Millisecond) })
		}
	})
	w.want("SELECT host_name FROM incidents", "a")
	w.clock.Advance(10 * time.Millisecond)
	settle()
	w.want("SELECT host_name FROM incidents ORDER BY host_name", "a", "b")
}

func TestFR_ALERT_04_K3_03_AnAlertThatCannotBeWrittenIsNotTriedWithoutPause(t *testing.T) {
	var once sync.Once
	w, _ := twoHot(t, func(w *world, name string) {
		once.Do(func() {
			w.exec("CREATE TRIGGER refused BEFORE INSERT ON incidents BEGIN SELECT RAISE(ABORT, 'no'); END")
		})
	})
	w.want("SELECT host_name FROM incidents")
}

func TestFR_ALERT_04_L2_AClockThatWasAheadLeavesNoOldValueToJudge(t *testing.T) {
	w := newWorld(t)
	w.only("disk_almost_full")
	h := w.host("a")
	h.up = true
	w.wait(5 * time.Minute)
	w.clock.Jump(9 * time.Minute)
	w.wait(2 * time.Minute)
	w.clock.Jump(-9 * time.Minute)
	h.disk = 99
	w.wait(3 * time.Minute)
	w.want("SELECT status FROM incidents", "open")
}

func TestFR_ALERT_04_L2_E10_OneFailedEvaluationDoesNotStartThePairAgain(t *testing.T) {
	w := newWorld(t)
	w.only("check_failing")
	c := w.check("public", "")
	w.storeCheck(c)
	w.evaluate(true)
	c.failing = true
	w.probe(c)
	w.probe(c)
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	w.clock.Advance(15*time.Second + 3*time.Millisecond)
	if err := w.engine.Evaluate(cancelled, true); err == nil {
		t.Fatal("the evaluation did not fail")
	}
	w.clock.Advance(15*time.Second + 3*time.Millisecond)
	w.evaluate(true)
	w.want("SELECT status FROM incidents", "open")
}

func TestFR_ALERT_05_L2_19_OnlyAnHTTPSCheckHasACertificate(t *testing.T) {
	w := newWorld(t)
	w.only("tls_expiring")
	ping, web := w.check("ping", ""), w.check("web", "")
	w.exec("UPDATE checks SET type = 'http', target = 'https://example.test' WHERE id = ?", web.id)
	w.storeCheck(ping)
	w.wait(time.Minute)
	if _, noData := w.engine.Condition(w.rule("tls_expiring")); !noData {
		t.Error("an HTTPS check without a certificate yet has no data")
	}
	w.exec("DELETE FROM checks WHERE id = ?", web.id)
	w.wait(30 * time.Second)
	if _, noData := w.engine.Condition(w.rule("tls_expiring")); noData {
		t.Error("a ping check counts for the certificate rule")
	}
	web = w.check("web2", "")
	w.exec("UPDATE checks SET type = 'http', target = 'https://example.test' WHERE id = ?", web.id)
	w.storeCheck(web)
	w.metric("UPDATE check_state SET tls_days_left = 3 WHERE check_id = ?", web.id)
	w.wait(30 * time.Second)
	w.want("SELECT status FROM incidents", "open")
	w.exec("UPDATE checks SET target = 'http://example.test' WHERE id = ?", web.id)
	w.wait(30 * time.Second)
	w.want("SELECT resolve_reason FROM incidents", "out_of_scope")
}

func TestFR_ALERT_16_L2_AnEvaluationThatStartsBeforeTheChangeCommitsOpensNothingForIt(t *testing.T) {
	for name, change := range map[string]string{
		"the scope changed":  `UPDATE alert_rules SET scope_type = 'host', scope_id = 'hst_00000000000000000000000002'`,
		"the metric changed": `UPDATE alert_rules SET params_json = '{"metric":"cpu","op":"gt","threshold":90,"clear":80,"recover_for_seconds":0}'`,
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.only("disk_almost_full")
			w.exec("UPDATE alert_rules SET for_seconds = 0")
			a, b := w.host("a"), w.host("b")
			a.up, b.up = true, true
			w.wait(100 * time.Second)
			rule, done := w.rule("disk_almost_full"), make(chan error, 1)
			a.disk = 99
			w.engine.Poke(a.id, w.sample(a))
			if err := w.db.Hostwatch.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
				if _, err := tx.Exec(change+" WHERE id = ?", rule); err != nil {
					return err
				}
				w.engine.Reset(rule)
				go func() { done <- w.engine.Evaluate(context.Background(), true) }()
				time.Sleep(200 * time.Millisecond)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			w.want("SELECT status FROM incidents")
		})
	}
}

func TestFR_ALERT_04_L2_OnlyARecoveredHostIsSaidToBeOnline(t *testing.T) {
	w := newWorld(t)
	w.only("host_offline")
	h := w.host("a")
	h.up = true
	w.wait(5 * time.Minute)
	h.up = false
	w.wait(5 * time.Minute)
	w.enable("host_offline", false)
	if got := w.metricColumn("SELECT kind FROM hub_events WHERE kind LIKE 'host_o%' ORDER BY id"); !slices.Equal(got, []string{"host_offline"}) {
		t.Error("a host that is still dead", got)
	}
}

func certificate(t *testing.T, name string, days int) *world {
	w := newWorld(t)
	w.only("tls_expiring")
	c := w.check(name, "")
	w.exec("UPDATE checks SET type = 'http', target = 'https://example.test'")
	w.storeCheck(c)
	w.metric("UPDATE check_state SET tls_days_left = ?", days)
	w.wait(30 * time.Second)
	return w
}

func TestFR_INC_01_L2_AnExpiredCertificateIsSaidToBeExpired(t *testing.T) {
	certificate(t, "shop", -3).want("SELECT title || ' | ' || lede FROM incidents",
		"shop certificate has expired | The TLS certificate of shop has expired.")
}

func TestFR_INC_01_L2_ALongNameIsCutSoTheTitleKeepsItsNumber(t *testing.T) {
	for days, suffix := range map[int]string{3: " certificate expires soon", -3: " certificate has expired"} {
		certificate(t, strings.Repeat("é", 100), days).want("SELECT title FROM incidents",
			strings.Repeat("é", 120-len(suffix))+suffix)
	}
}

func TestFR_INC_01_L2_TheLedeCountsEveryFailureInARow(t *testing.T) {
	w := newWorld(t)
	w.only("check_failing")
	c := w.check("web", "")
	c.fails = 50
	w.storeCheck(c)
	w.evaluate(true)
	c.failing = true
	w.probe(c)
	w.probe(c)
	w.wait(30 * time.Second)
	w.want("SELECT lede FROM incidents", "example.test: it failed, 52 checks in a row.")
}

func TestFR_INC_01_L2_TheOfflineLedeClaimsNoMoreThanTheHubKnows(t *testing.T) {
	w := newWorld(t)
	w.only("host_offline")
	h := w.host("a")
	h.up = true
	w.wait(5 * time.Minute)
	h.up = false
	w.wait(5 * time.Minute)
	w.want("SELECT title || ' | ' || lede || ' | ' || note FROM incidents",
		"a stopped reporting | No data from a for 3m, so its metrics are unknown. | Expected 4 per minute")
}

func TestFR_ALERT_04_L2_TheStreamDoesNotWaitForTheEventLog(t *testing.T) {
	w := newWorld(t)
	held, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go w.db.Metrics.Writer.Do(context.Background(), func(*sqlitex.Tx) error {
		close(held)
		<-release
		return nil
	})
	<-held
	go func() {
		w.engine.Closed(context.Background(), []storeconfig.IncidentRef{{ID: "a", Title: "a"}, {ID: "b", Title: "b"}})
		close(done)
	}()
	var said []string
	for end := time.Now().Add(5 * time.Second); len(said) < 2 && time.Now().Before(end); time.Sleep(time.Millisecond) {
		said = append(said, w.published()...)
	}
	close(release)
	<-done
	if len(said) != 2 {
		t.Error("the stream waited for the event log", said)
	}
	if got := w.metricColumn("SELECT text FROM hub_events ORDER BY id"); !slices.Equal(got, []string{"Resolved: a", "Resolved: b"}) {
		t.Error(got)
	}
}

func TestFR_INC_06_L2_AnIncidentKeepsTheRunbookOfItsRuleAsItWas(t *testing.T) {
	w := newWorld(t)
	w.only("host_offline")
	h := w.host("a")
	h.up = true
	w.wait(5 * time.Minute)
	h.up = false
	w.wait(5 * time.Minute)
	w.exec("UPDATE alert_rules SET runbook = 'changed'")
	w.want("SELECT runbook_snapshot FROM incidents", Presets[0].Runbook)
}

func TestFR_METRIC_09_L2_HubStatusShowsTheGraceOfAStartAndOfAHubThatSlept(t *testing.T) {
	w := newWorld(t)
	until := func() any {
		t.Helper()
		var out map[string]any
		if err := w.db.Hostwatch.Reader.Do(context.Background(), func(tx *sqlitex.Tx) error {
			status, err := readmodel.HubStatus(context.Background(), tx, readmodel.StatusInput{Now: w.clock.Now().Unix()})
			if err != nil {
				return err
			}
			return json.Unmarshal(status, &out)
		}); err != nil {
			t.Fatal(err)
		}
		return out["startup_grace_until"]
	}
	w.host("a")
	for _, jump := range []time.Duration{0, time.Hour} {
		w.clock.Jump(jump)
		w.evaluate(true)
		want := w.clock.Now().Add(time.Minute).UTC().Format(time.RFC3339)
		if got := until(); got != want {
			t.Error("after a jump of", jump, got, want)
		}
		w.clock.Advance(2 * time.Minute)
		if got := until(); got != nil {
			t.Error("the grace is over", got)
		}
		w.wait(15 * time.Second)
	}
}

func TestFR_ALERT_04_L2_AValueFromBeforeAStartAgainIsNotJudged(t *testing.T) {
	w := newWorld(t)
	w.only("disk_almost_full")
	w.exec("UPDATE alert_rules SET for_seconds = 0, enabled = 0")
	h := w.host("a")
	h.disk = 99
	w.push(h)
	w.clock.Jump(time.Hour)
	w.evaluate(true)
	w.exec("UPDATE alert_rules SET enabled = 1 WHERE preset_key = 'disk_almost_full'")
	w.engine.Poke(h.id, nil)
	w.evaluate(false)
	w.want("SELECT status FROM incidents")
}

func TestFR_ALERT_04_L2_ARejectedPushDoesNotDropTheValueNotYetJudged(t *testing.T) {
	w := newWorld(t)
	w.only("disk_almost_full")
	w.exec("UPDATE alert_rules SET for_seconds = 0")
	h := w.host("a")
	h.disk = 99
	w.engine.Poke(h.id, w.sample(h))
	w.engine.Poke(h.id, nil)
	w.evaluate(false)
	w.want("SELECT status FROM incidents", "open")
}

func TestFR_ALERT_07_L2_AHolderClosedBeforeTheWriteIsNotAnnounced(t *testing.T) {
	w := newWorld(t)
	w.only("disk_almost_full")
	w.exec("UPDATE alert_rules SET for_seconds = 0")
	w.host("a")
	w.exec(`INSERT INTO incidents (id, rule_name, rule_kind, urgency, severity, dedup_key, subject_type, host_id, title)
		VALUES ('inc_00000000000000000000000001', 'r', 'host_offline', 'wake', 'crit', 'x', 'host', 'hst_00000000000000000000000001', 't')`)
	w.judgedAfter(func() {
		w.published()
		w.exec("UPDATE incidents SET status = 'resolved', resolve_reason = 'manual', resolved_at = 1")
	})
	if got := w.published(); len(got) != 0 {
		t.Error("a held-back line that was not written is announced", got)
	}
}

func TestFR_ALERT_04_E4_AFailedJudgementAsTheSilenceBeginsKeepsNoOldReports(t *testing.T) {
	w := newWorld(t)
	w.only("host_offline")
	h := w.host("h1")
	h.up = true
	w.wait(2 * time.Minute)
	h.up = false
	w.wait(5 * time.Minute)
	w.push(h)
	for range 11 {
		w.clock.Advance(15 * time.Second)
		w.evaluate(true)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	w.clock.Advance(15 * time.Second)
	if err := w.engine.Evaluate(cancelled, true); err == nil {
		t.Fatal("the evaluation did not fail")
	}
	w.clock.Advance(5 * time.Second)
	w.push(h)
	w.want("SELECT status FROM incidents", "open")
	w.clock.Advance(15 * time.Second)
	w.push(h)
	w.want("SELECT status FROM incidents", "resolved")
}

func TestFR_ALERT_06_TheEngineSaysSoWhenAnIncidentOpensOrCloses(t *testing.T) {
	w := newWorld(t)
	w.only("disk_almost_full")
	woken := 0
	w.engine.Notify = func() { woken++ }
	h := w.host("h1")
	h.up = true
	w.wait(2 * time.Minute)
	if woken != 0 {
		t.Fatal("woken with nothing to say", woken)
	}
	h.disk = 99
	w.wait(3 * time.Minute)
	if woken != 1 {
		t.Fatal("after it opened", woken)
	}
	h.disk = 20
	w.wait(3 * time.Minute)
	if woken != 2 {
		t.Fatal("after it recovered", woken)
	}
}

func TestFR_ALERT_04_L2_09_ALongerThresholdDoesNotBringASilentHostBack(t *testing.T) {
	w := newWorld(t)
	w.only("host_offline")
	h := w.host("h1")
	h.up = true
	w.wait(2 * time.Minute)
	h.up = false
	w.wait(5 * time.Minute)
	w.exec("UPDATE alert_rules SET for_seconds = 900 WHERE id = ?", w.rule("host_offline"))
	w.wait(time.Minute)
	w.want("SELECT status FROM incidents", "open")
}

func TestFR_INC_01_ACheckIncidentSaysWhatIsCheckedAndWhyItFailed(t *testing.T) {
	const tcp = "db.example.net:5432"
	cases := []struct {
		name, kind, target, code, said string
		status                         int
	}{
		{"a", "tcp", tcp, "timeout", tcp + ": no answer in time", 0},
		{"b", "tcp", tcp, "dns", tcp + ": the name was not found", 0},
		{"c", "tcp", tcp, "refused", tcp + ": the connection was refused", 0},
		{"d", "icmp", "host.example.net", "unreachable", "host.example.net: the address could not be reached", 0},
		{"e", "tcp", tcp, "tls", tcp + ": the secure connection failed", 0},
		{"f", "tcp", tcp, "cert_expired", tcp + ": the certificate has expired", 0},
		{"g", "tcp", tcp, "keyword", tcp + ": the keyword was not in the page", 0},
		{"h", "tcp", tcp, "blocked", tcp + ": the hub does not connect to this address", 0},
		{"i", "tcp", tcp, "internal", tcp + ": the hub could not run the check", 0},
		{"j", "tcp", tcp, "", tcp + ": it failed", 0},
		{"k", "http", "https://user:secret@shop.example.com:8443/health?key=secret#part", "status", "https://shop.example.com:8443/health: unexpected status 503", 503},
		{"l", "http", "http://shop.example.com/?", "status", "http://shop.example.com/: unexpected status", 0},
	}
	w := newWorld(t)
	w.only("check_failing")
	for _, c := range cases {
		w.check(c.name, "")
		w.exec("UPDATE checks SET type = ?, target = ? WHERE id = ?", c.kind, c.target, w.checks[c.name].id)
	}
	w.evaluate(true)
	for _, c := range cases {
		check := w.checks[c.name]
		check.failing = true
		w.probe(check)
		w.probe(check)
		w.metric("UPDATE check_state SET last_error = nullif(?, '') WHERE check_id = ?", c.code, check.id)
		if c.status > 0 {
			for at, status := range []int{500, c.status} {
				w.metric("INSERT INTO check_results (check_id, ts, ok, status_code, error) VALUES (?, ?, 0, ?, 'status')", check.id, at, status)
			}
			w.metric("INSERT INTO check_results (check_id, ts, ok, status_code, error, trigger) VALUES (?, 9, 0, 599, 'status', 'manual')", check.id)
		}
	}
	w.wait(30 * time.Second)
	for _, c := range cases {
		w.want("SELECT lede FROM incidents WHERE check_name = '"+c.name+"'", c.said+", 2 checks in a row.")
	}
}

func TestFR_INC_01_OneFailedCheckIsCountedInTheSingular(t *testing.T) {
	w := newWorld(t)
	w.only("check_failing")
	w.exec(`UPDATE alert_rules SET params_json = '{"fail_count":1,"recover_count":2}'`)
	c := w.check("web", "")
	w.evaluate(true)
	c.failing = true
	w.probe(c)
	w.wait(30 * time.Second)
	w.want("SELECT lede FROM incidents", "example.test: it failed, 1 check in a row.")
}

func TestFR_ALERT_07_AHeldBackCheckIsNamed(t *testing.T) {
	w := newWorld(t)
	w.only("host_offline", "check_failing")
	h := w.host("web")
	h.up = true
	c := w.check("Database port", "web")
	c.runs = true
	w.wait(2 * time.Minute)
	h.up, c.failing = false, true
	w.wait(6 * time.Minute)
	w.want("SELECT text FROM incident_events WHERE type = 'held_back'", "Uptime check failing for Database port held back by host offline")
}

func TestFR_ALERT_04_E4_AReportNoJudgementFoundSilentStillCounts(t *testing.T) {
	w := newWorld(t)
	w.only("host_offline")
	h := w.host("h1")
	h.up = true
	w.wait(2 * time.Minute)
	h.up = false
	w.wait(5 * time.Minute)
	w.push(h)
	for range 11 {
		w.clock.Advance(15 * time.Second)
		w.evaluate(true)
	}
	w.want("SELECT status FROM incidents", "open")
	w.clock.Advance(20 * time.Second)
	w.push(h)
	w.want("SELECT status FROM incidents", "resolved")
}

func TestFR_ALERT_08_TheEngineForgetsWhatItJudgedFiringOnceItJudgesItNoMore(t *testing.T) {
	w := newWorld(t)
	h := w.host("web")
	h.up = true
	w.wait(2 * time.Minute)
	h.up = false
	w.wait(10 * time.Minute)
	if len(w.engine.firing) != 1 {
		t.Fatal("judged firing", w.engine.firing)
	}
	w.exec("UPDATE incidents SET status = 'resolved', resolved_at = ?, resolve_reason = 'manual', manual_latch = 1", w.clock.Now().Unix())
	w.wait(time.Minute)
	if len(w.engine.firing) != 0 {
		t.Error("still remembered", w.engine.firing)
	}
}
