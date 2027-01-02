package check

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/config"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

type sched struct {
	*Scheduler
	t      *testing.T
	ctx    context.Context
	log    *syncText
	mu     sync.Mutex
	gives  func(Spec) Result
	events []Updated
	judged []string
}

type syncText struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncText) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncText) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func passing(Spec) Result { return Result{OK: true, LatencyMS: ms(12), StatusCode: 200} }
func failing(Spec) Result { return Result{Error: Refused} }
func slow(Spec) Result    { return Result{OK: true, Slow: true, LatencyMS: ms(900)} }

func ms(n int) *int { return &n }

func newSched(t *testing.T, slots int) *sched {
	t.Helper()
	db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: t.TempDir(), Readers: 2})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	clock := testkit.NewClock()
	w := &sched{t: t, ctx: t.Context(), log: &syncText{}, gives: passing}
	w.Scheduler = NewScheduler(w.ctx, Options{DB: db, Clock: clock, Timers: clock, Slots: slots, Judge: w,
		Log: slog.New(slog.NewTextHandler(w.log, nil)),
		Probe: func(_ context.Context, s Spec) Result {
			w.mu.Lock()
			gives := w.gives
			w.mu.Unlock()
			return gives(s)
		},
		Publish: func(name string, data any) {
			w.mu.Lock()
			defer w.mu.Unlock()
			if name != "check.updated" {
				t.Error("published", name)
			}
			w.events = append(w.events, data.(Updated))
		}})
	w.Jitter = func(time.Duration) time.Duration { return 0 }
	return w
}

func (w *sched) Checked(hostID string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.judged = append(w.judged, hostID)
}

func (w *sched) probing(gives func(Spec) Result) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.gives = gives
}

func (w *sched) exec(query string, args ...any) {
	w.t.Helper()
	if err := w.DB.Hostwatch.Writer.Do(w.ctx, func(tx *sqlitex.Tx) error {
		_, err := tx.Exec(query, args...)
		return err
	}); err != nil {
		w.t.Fatal(err)
	}
}

func checkID(n int) string { return fmt.Sprintf("chk_%026d", n) }

func (w *sched) add(n int, change ...func(*storeconfig.Check)) string {
	w.t.Helper()
	c := storeconfig.NewCheck(w.Clock.Now().Unix())
	c.ID, c.Name, c.Type, c.Target = checkID(n), fmt.Sprintf("check %d", n), "tcp", fmt.Sprintf("host%d.test:80", n)
	for _, f := range change {
		f(&c)
	}
	w.save(c)
	return c.ID
}

func (w *sched) save(c storeconfig.Check) {
	w.t.Helper()
	if err := w.DB.Hostwatch.Writer.Do(w.ctx, func(tx *sqlitex.Tx) error { return storeconfig.SaveCheck(w.ctx, tx, c) }); err != nil {
		w.t.Fatal(err)
	}
}

func (w *sched) stored(id string) storeconfig.Check {
	w.t.Helper()
	c, err := storeconfig.CheckByID(w.ctx, w.DB.Hostwatch.Reader, id)
	if err != nil {
		w.t.Fatal(err)
	}
	return c
}

func (w *sched) loaded() {
	w.t.Helper()
	if err := w.load(w.ctx, false); err != nil {
		w.t.Fatal(err)
	}
}

func (w *sched) advance(d time.Duration) { w.Clock.(interface{ Advance(time.Duration) }).Advance(d) }

func (w *sched) turn() (ran int) {
	w.t.Helper()
	w.loaded()
	for jobs := w.start(); len(jobs) > 0; jobs = w.start() {
		for _, j := range jobs {
			w.work(w.ctx, j)
			ran++
		}
	}
	return ran
}

func (w *sched) after(d time.Duration) int {
	w.t.Helper()
	w.advance(d)
	return w.turn()
}

func (w *sched) state(id string) (s storemetrics.CheckState) {
	w.t.Helper()
	if err := w.DB.Metrics.Reader.Do(w.ctx, func(tx *sqlitex.Tx) error {
		all, err := storemetrics.CheckStates(w.ctx, tx, id)
		s = all[id]
		return err
	}); err != nil {
		w.t.Fatal(err)
	}
	return s
}

func (w *sched) results(id string) (out []storemetrics.CheckResult) {
	w.t.Helper()
	if err := w.DB.Metrics.Reader.Do(w.ctx, func(tx *sqlitex.Tx) (err error) {
		out, err = storemetrics.Results(w.ctx, tx, id, storemetrics.ResultFilter{Limit: 1000})
		return err
	}); err != nil {
		w.t.Fatal(err)
	}
	return out
}

func (w *sched) standing(id string) string {
	s := w.state(id)
	return fmt.Sprintf("%s f%d s%d %q rows %d", s.State, s.Failures, s.Successes, s.LastError, len(w.results(id)))
}

func (w *sched) rows(query string) (out []string) {
	w.t.Helper()
	if err := w.DB.Metrics.Reader.Do(w.ctx, func(tx *sqlitex.Tx) error {
		rows, err := tx.Query(query)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				return err
			}
			out = append(out, line)
		}
		return rows.Err()
	}); err != nil {
		w.t.Fatal(err)
	}
	return out
}

func TestFR_CHECK_02_C2_01_ThreeHundredChecksForAnHourStayInThePoolAndKeepTheirSpacing(t *testing.T) {
	w := newSched(t, 16)
	intervals := []int{30, 60, 300}
	for n := range 300 {
		w.add(n, func(c *storeconfig.Check) { c.IntervalSeconds = intervals[n%3] })
	}
	seed := 0
	w.Jitter = func(d time.Duration) time.Duration {
		seed += 7
		return time.Duration(seed) * time.Second % d
	}
	if err := w.load(w.ctx, true); err != nil {
		t.Fatal(err)
	}
	starts := map[string][]time.Duration{}
	held := map[string]job{}
	most := 0
	for second := range 3600 {
		for _, j := range w.start() {
			if _, twice := held[j.check.ID]; twice {
				t.Fatal(second, "runs twice at once", j.check.ID)
			}
			held[j.check.ID] = j
			starts[j.check.ID] = append(starts[j.check.ID], w.Timers.Elapsed())
		}
		most = max(most, len(held))
		for id, j := range held {
			if w.Timers.Elapsed()-starts[id][len(starts[id])-1] >= time.Second {
				w.finish(j, false, false, Result{})
				delete(held, id)
			}
		}
		w.advance(time.Second)
	}
	if most > 16 || most < 8 {
		t.Fatal("most at once", most)
	}
	if len(starts) != 300 {
		t.Fatal("checks that ran", len(starts))
	}
	for id, at := range starts {
		every := time.Duration(w.stored(id).IntervalSeconds) * time.Second
		if want := int(time.Hour / every); len(at) < want-1 || len(at) > want {
			t.Fatal(id, "ran", len(at), "times, want", want)
		}
		for i := 2; i < len(at); i++ {
			if at[i]-at[i-1] != every {
				t.Fatal(id, "spacing", at[i]-at[i-1], "want", every)
			}
		}
	}
}

func TestFR_CHECK_02_1_2_C2_04_HangingTargetsDelayOthersButLoseNone(t *testing.T) {
	w := newSched(t, 16)
	for n := range 100 {
		w.add(n, func(c *storeconfig.Check) { c.IntervalSeconds, c.Retries = 30, 0 })
	}
	w.loaded()
	var held []job
	ran := map[string]int{}
	for range 120 {
		jobs := w.start()
		held = append(held, jobs...)
		if len(held) > 16 {
			t.Fatal("in flight", len(held))
		}
		w.advance(time.Second)
	}
	if len(held) != 16 {
		t.Fatal("hanging", len(held))
	}
	for len(held) > 0 {
		for _, j := range held {
			w.work(w.ctx, j)
			ran[j.check.ID]++
		}
		held = w.start()
		w.advance(time.Second)
	}
	if len(ran) != 100 {
		t.Fatal("every check ran", len(ran))
	}
	for id, n := range ran {
		if n != 1 {
			t.Fatal(id, "a missed cycle is not run again", n)
		}
	}
	if !strings.Contains(w.log.String(), "checks start late") {
		t.Fatal("the delay is not visible:", w.log.String())
	}
}

func TestFR_CHECK_02_3_C2_03_ARestartSpreadsTheChecksAndRunsAMissedOneOnce(t *testing.T) {
	w := newSched(t, 300)
	for n := range 300 {
		w.add(n)
	}
	w.Jitter = nil
	w.Scheduler = NewScheduler(w.ctx, w.Options)
	if err := w.load(w.ctx, true); err != nil {
		t.Fatal(err)
	}
	perSecond := make([]int, 61)
	for second := range perSecond {
		for _, j := range w.start() {
			perSecond[second]++
			w.work(w.ctx, j)
		}
		w.advance(time.Second)
	}
	if most := slices.Max(perSecond); most > 25 {
		t.Fatal("started together", perSecond)
	}
	ran := 0
	w.advance(time.Hour)
	for jobs := w.start(); len(jobs) > 0; jobs = w.start() {
		for _, j := range jobs {
			w.work(w.ctx, j)
			ran++
		}
	}
	if ran != 300 {
		t.Fatal("after an hour asleep", ran)
	}
}

func TestFR_CHECK_02_ACheckAddedLaterStartsWithinFiveSecondsAndAChangedIntervalReschedules(t *testing.T) {
	w := newSched(t, 16)
	var spreads []time.Duration
	w.Jitter = func(d time.Duration) time.Duration { spreads = append(spreads, d); return d - 1 }
	w.add(1, func(c *storeconfig.Check) { c.IntervalSeconds = 300 })
	if err := w.load(w.ctx, true); err != nil {
		t.Fatal(err)
	}
	w.add(2, func(c *storeconfig.Check) { c.IntervalSeconds = 300 })
	w.loaded()
	w.loaded()
	if !slices.Equal(spreads, []time.Duration{300 * time.Second, 5 * time.Second}) {
		t.Fatal(spreads)
	}
	c := w.stored(checkID(1))
	c.Name = "renamed"
	w.save(c)
	w.loaded()
	c.IntervalSeconds = 30
	w.save(c)
	w.loaded()
	if len(spreads) != 3 || w.plan[c.ID].check.Name != "renamed" || w.plan[c.ID].check.IntervalSeconds != 30 {
		t.Fatal(spreads, w.plan[c.ID].check)
	}
	if w.after(5*time.Second) != 2 {
		t.Fatal("both are due")
	}
}

func TestFR_CHECK_06_1_2_3_C2_05_RetriesStateAndCounters(t *testing.T) {
	w := newSched(t, 4)
	id := w.add(1, func(c *storeconfig.Check) { c.IntervalSeconds = 30 })
	answers := []Result{{Error: Refused}, {OK: true, LatencyMS: ms(5)}}
	attempts := 0
	w.probing(func(Spec) Result {
		attempts++
		out := answers[0]
		if len(answers) > 1 {
			answers = answers[1:]
		}
		return out
	})
	if w.turn() != 1 || len(w.results(id)) != 0 {
		t.Fatal("a failed attempt writes nothing while a retry is due", attempts, w.results(id))
	}
	if w.after(1999*time.Millisecond) != 0 {
		t.Fatal("the retry came early")
	}
	if w.after(time.Millisecond) != 1 || w.standing(id) != `ok f0 s1 "" rows 1` || attempts != 2 {
		t.Fatal(attempts, w.standing(id))
	}
	since := w.state(id).Since

	attempts, answers = 0, []Result{{Error: Timeout}}
	w.after(28 * time.Second)
	w.after(2 * time.Second)
	w.after(2 * time.Second)
	if attempts != 3 || w.standing(id) != `crit f1 s0 "timeout" rows 2` {
		t.Fatal(attempts, w.standing(id))
	}
	if got := w.state(id).Since; got != since+32 {
		t.Fatal("state since", got-since)
	}
	w.after(26 * time.Second)
	w.after(2 * time.Second)
	w.after(2 * time.Second)
	if w.standing(id) != `crit f2 s0 "timeout" rows 3` || w.state(id).Since != since+32 {
		t.Fatal(w.standing(id), w.state(id).Since-since)
	}

	answers = []Result{{OK: true, LatencyMS: ms(5)}}
	w.after(26 * time.Second)
	if w.standing(id) != `ok f0 s1 "" rows 4` {
		t.Fatal(w.standing(id))
	}
	w.after(30 * time.Second)
	if w.standing(id) != `ok f0 s2 "" rows 5` {
		t.Fatal(w.standing(id))
	}
	s := w.state(id)
	if *s.LastFailAt != since+62 || *s.LastOKAt != *s.LastResultAt || *s.LastLatencyMS != 5 {
		t.Fatal(*s.LastFailAt-since, *s.LastOKAt, *s.LastResultAt, *s.LastLatencyMS)
	}
	if got := w.rows("SELECT level || ' ' || text FROM hub_events ORDER BY id"); !slices.Equal(got,
		[]string{"crit check 1 is failing: no answer in time", "ok check 1 recovered"}) {
		t.Fatal(got)
	}
}

func TestFR_CHECK_06_4_ThreeSlowCyclesAreAWarnAndNotFailing(t *testing.T) {
	w := newSched(t, 4)
	id := w.add(1, func(c *storeconfig.Check) { c.IntervalSeconds, c.SlowMS, c.Retries = 30, ms(100), 0 })
	states := func(results ...func(Spec) Result) (out []string) {
		for _, r := range results {
			w.probing(r)
			w.turn()
			w.advance(30 * time.Second)
			out = append(out, w.state(id).State)
		}
		return out
	}
	got := states(slow, slow, slow, slow, passing, slow, slow, failing, slow, slow, slow)
	want := []string{"ok", "ok", "warn", "warn", "ok", "ok", "ok", "crit", "ok", "ok", "warn"}
	if !slices.Equal(got, want) {
		t.Fatal(got)
	}
	if got := w.rows("SELECT level || ' ' || text FROM hub_events ORDER BY id"); !slices.Equal(got, []string{"warn check 1 is slow",
		"ok check 1 recovered", "crit check 1 is failing: the connection was refused", "ok check 1 recovered", "warn check 1 is slow"}) {
		t.Fatal(got)
	}
}

func TestFR_CHECK_05_2_C2_05_PingNotPermittedIsAConfigurationErrorAndNoResult(t *testing.T) {
	w := newSched(t, 4)
	id := w.add(1, func(c *storeconfig.Check) { c.Type, c.Target, c.IntervalSeconds = "icmp", "host1.test", 30 })
	attempts := 0
	w.probing(func(Spec) Result { attempts++; return Result{Error: ICMPNotPermitted} })
	w.turn()
	w.after(2 * time.Second)
	if attempts != 1 || w.standing(id) != `unknown f0 s0 "icmp_not_permitted" rows 0` || w.state(id).LastResultAt != nil {
		t.Fatal(attempts, w.standing(id))
	}
	w.probing(failing)
	w.after(28 * time.Second)
	w.after(2 * time.Second)
	w.after(2 * time.Second)
	if w.standing(id) != `crit f1 s0 "refused" rows 1` {
		t.Fatal(w.standing(id))
	}
	w.probing(func(Spec) Result { return Result{Error: ICMPNotPermitted} })
	w.after(26 * time.Second)
	if w.standing(id) != `unknown f0 s0 "icmp_not_permitted" rows 1` {
		t.Fatal(w.standing(id))
	}
	if last := w.events[len(w.events)-1]; last.Status != "pending" || *last.LastResult.Error != "refused" {
		t.Fatal(last.Status, last.LastResult)
	}
	if got := w.rows("SELECT level FROM hub_events ORDER BY id"); !slices.Equal(got, []string{"crit"}) {
		t.Fatal("not permitted is not down", got)
	}
}

func TestFR_CHECK_11_AFailureToConnectKeepsTheCertificateDays(t *testing.T) {
	w := newSched(t, 4)
	id := w.add(1, func(c *storeconfig.Check) {
		c.Type, c.Target, c.IntervalSeconds, c.Retries = "http", "https://site.test", 30, 0
	})
	w.probing(func(Spec) Result { return Result{OK: true, TLSDaysLeft: ms(10), LatencyMS: ms(3), StatusCode: 200} })
	w.turn()
	w.probing(failing)
	w.after(30 * time.Second)
	if got := w.state(id).TLSDaysLeft; got == nil || *got != 10 {
		t.Fatal(got)
	}
	w.probing(func(Spec) Result { return Result{Error: CertExpired, TLSDaysLeft: ms(-1)} })
	w.after(30 * time.Second)
	rows := w.results(id)
	if got := w.state(id).TLSDaysLeft; *got != -1 || *rows[0].Error != "cert_expired" || rows[1].TLSDaysLeft != nil ||
		*rows[2].StatusCode != 200 || rows[0].StatusCode != nil {
		t.Fatal(*got, rows)
	}
}

func TestFR_CHECK_07_TheResultCarriesMaintenanceAndTheStateIsThereWhenTheEngineIsTold(t *testing.T) {
	w := newSched(t, 4)
	w.exec(`INSERT INTO hosts (id, name, agent_secret_hash) VALUES ('hst_00000000000000000000000001', 'web', ?)`, strings.Repeat("0", 64))
	id := w.add(1, func(c *storeconfig.Check) { c.HostID, c.IntervalSeconds = "hst_00000000000000000000000001", 30 })
	other := w.add(2, func(c *storeconfig.Check) { c.IntervalSeconds = 30 })
	var asked []string
	w.InMaintenance = func(c storeconfig.Check, at time.Time) bool {
		asked = append(asked, fmt.Sprint(c.HostID, " ", at.Unix()-testkit.Epoch.Unix()))
		return c.HostID != ""
	}
	seen := map[string]string{}
	w.Judge = judge(func(hostID string) { seen[hostID] = w.standing(id) + "; " + w.standing(other) })
	w.turn()
	if !w.results(id)[0].InMaintenance || w.results(other)[0].InMaintenance || len(asked) != 2 {
		t.Fatal(w.results(id), asked)
	}
	if len(seen) != 2 || !strings.HasPrefix(seen["hst_00000000000000000000000001"], `ok f0 s1 "" rows 1`) {
		t.Fatal(seen)
	}
}

type judge func(string)

func (f judge) Checked(hostID string) { f(hostID) }

func TestFR_CHECK_10_C2_08_AResultOfAChangedPausedOrDeletedCheckIsDropped(t *testing.T) {
	for name, change := range map[string]func(*sched, string){
		"paused":  func(w *sched, id string) { w.exec("UPDATE checks SET paused_at = 1 WHERE id = ?", id) },
		"deleted": func(w *sched, id string) { w.exec("DELETE FROM checks WHERE id = ?", id) },
		"target":  func(w *sched, id string) { w.exec("UPDATE checks SET target = 'other.test:81' WHERE id = ?", id) },
		"timeout": func(w *sched, id string) { w.exec("UPDATE checks SET timeout_seconds = 9 WHERE id = ?", id) },
	} {
		t.Run(name, func(t *testing.T) {
			w := newSched(t, 4)
			id := w.add(1)
			w.probing(func(Spec) Result {
				change(w, id)
				return Result{Error: Refused}
			})
			c := w.stored(id)
			c.Retries = 0
			w.save(c)
			w.loaded()
			for _, j := range w.start() {
				w.work(w.ctx, j)
			}
			if len(w.results(id)) != 0 || w.state(id).State != "" || len(w.events) != 0 || len(w.judged) != 0 {
				t.Fatal(w.results(id), w.state(id), w.events)
			}
		})
	}
	t.Run("renamed", func(t *testing.T) {
		w := newSched(t, 4)
		id := w.add(1)
		w.probing(func(Spec) Result {
			w.exec("UPDATE checks SET name = 'new' WHERE id = ?", id)
			return Result{OK: true}
		})
		w.turn()
		if len(w.results(id)) != 1 {
			t.Fatal("a rename keeps the result")
		}
	})
}

func TestFR_CHECK_10_1_APausedCheckIsNotProbedAndAResumedOneStartsAgain(t *testing.T) {
	w := newSched(t, 4)
	id := w.add(1, func(c *storeconfig.Check) { c.IntervalSeconds = 30 })
	w.probing(failing)
	w.turn()
	w.exec("UPDATE checks SET paused_at = 1 WHERE id = ?", id)
	w.probing(passing)
	for range 10 {
		if w.after(30*time.Second) != 0 {
			t.Fatal("a paused check was probed, or its retry was")
		}
	}
	w.exec("UPDATE checks SET paused_at = NULL WHERE id = ?", id)
	if w.turn() != 1 || w.standing(id) != `ok f0 s1 "" rows 1` {
		t.Fatal(w.standing(id))
	}
}

func TestFR_CHECK_02_AWorkerOfAReplacedCheckMovesNothingAndNeverRunsTwice(t *testing.T) {
	w := newSched(t, 4)
	id := w.add(1)
	w.loaded()
	first := w.start()
	w.exec("UPDATE checks SET paused_at = 1 WHERE id = ?", id)
	w.loaded()
	w.exec("UPDATE checks SET paused_at = NULL WHERE id = ?", id)
	w.loaded()
	if len(w.start()) != 0 {
		t.Fatal("the same check runs twice at once")
	}
	w.probing(failing)
	w.work(w.ctx, first[0])
	if w.plan[id].attempt != 0 {
		t.Fatal("the old worker gave the new entry a retry")
	}
	if len(w.start()) != 1 {
		t.Fatal("the new entry is due")
	}
}

func TestFR_CHECK_02_AWallClockSetBackStopsNoCheck(t *testing.T) {
	w := newSched(t, 4)
	id := w.add(1, func(c *storeconfig.Check) { c.IntervalSeconds = 30 })
	w.turn()
	w.advance(-3 * time.Hour)
	if w.after(30*time.Second) != 1 || len(w.results(id)) != 2 {
		t.Fatal("no run after the clock went back")
	}
}

func TestFR_CHECK_02_C2_02_AStopInTheMiddleOfSixteenProbesWritesNothingAndReturns(t *testing.T) {
	w := newSched(t, 16)
	for n := range 16 {
		w.add(n, func(c *storeconfig.Check) { c.Retries = n % 2 })
	}
	ctx, stop := context.WithCancel(t.Context())
	var started sync.WaitGroup
	started.Add(16)
	w.Probe = func(ctx context.Context, _ Spec) Result {
		started.Done()
		<-ctx.Done()
		return Result{Error: Timeout}
	}
	done := make(chan struct{})
	go func() { defer close(done); w.Run(ctx) }()
	started.Wait()
	stop()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the scheduler did not stop")
	}
	if got := w.rows("SELECT check_id FROM check_results UNION ALL SELECT check_id FROM check_state UNION ALL SELECT text FROM hub_events"); len(got) != 0 {
		t.Fatal("a stopping hub wrote", got)
	}
}

func TestFR_CHECK_02_TheRunningSchedulerFindsNewChecksOnItsTimers(t *testing.T) {
	w := newSched(t, 4)
	probed := make(chan string, 10)
	w.Probe = func(_ context.Context, s Spec) Result { probed <- s.Target; return Result{OK: true} }
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); w.Run(ctx) }()
	defer func() { stop(); <-done }()
	w.add(7)
	for range 500 {
		w.advance(time.Second)
		select {
		case target := <-probed:
			if target != "host7.test:80" {
				t.Fatal(target)
			}
			return
		case <-time.After(10 * time.Millisecond):
		}
	}
	t.Fatal("the new check never ran")
}

func TestFR_CHECK_09_2_3_C2_07_RunNowIsOneAttemptThatLeavesTheCountersAlone(t *testing.T) {
	w := newSched(t, 1)
	id := w.add(1, func(c *storeconfig.Check) { c.IntervalSeconds, c.Retries = 30, 0 })
	w.probing(failing)
	w.turn()
	w.advance(time.Second)
	before := w.state(id)
	attempts := 0
	w.probing(func(Spec) Result { attempts++; return Result{OK: true, LatencyMS: ms(7), TLSDaysLeft: ms(3)} })
	got, err := w.RunNow(id)
	if err != nil || !got.OK || *got.LatencyMS != 7 || got.Trigger != "manual" || attempts != 1 {
		t.Fatal(got, err, attempts)
	}
	s := w.state(id)
	if s.State != "crit" || s.Failures != before.Failures || s.Successes != 0 || s.Since != before.Since || s.LastError != "refused" {
		t.Fatal("run now moved the cycle state", s)
	}
	if *s.LastResultAt != before.Since+1 || *s.LastLatencyMS != 7 || *s.TLSDaysLeft != 3 || *s.LastOKAt != before.Since+1 {
		t.Fatal("the last result", *s.LastResultAt-before.Since)
	}
	if rows := w.results(id); len(rows) != 2 || rows[0] != got && rows[0].Trigger != "manual" {
		t.Fatal(rows)
	}
	w.probing(failing)
	for range 3 {
		w.advance(time.Second)
		if _, err := w.RunNow(id); err != nil {
			t.Fatal(err)
		}
	}
	if s := w.state(id); s.Failures != 1 || s.Successes != 0 {
		t.Fatal("presses counted as cycles", s)
	}
	if got := w.rows("SELECT level FROM hub_events ORDER BY id"); len(got) != 1 {
		t.Fatal(got)
	}
	w.probing(passing)
	if w.after(30*time.Second) != 1 {
		t.Fatal("run now moved the schedule")
	}
}

func TestFR_CHECK_09_2_C2_07_ASecondRunIsRefusedWhileOneRunsAndDuringARetryGap(t *testing.T) {
	w := newSched(t, 1)
	id := w.add(1, func(c *storeconfig.Check) { c.IntervalSeconds, c.Retries = 30, 1 })
	release := make(chan struct{})
	entered := make(chan struct{}, 20)
	w.probing(func(Spec) Result {
		entered <- struct{}{}
		<-release
		return Result{OK: true}
	})
	w.loaded()
	first := make(chan error, 1)
	go func() { _, err := w.RunNow(id); first <- err }()
	<-entered
	for range 19 {
		if _, err := w.RunNow(id); err != ErrRunning {
			t.Fatal(err)
		}
	}
	if len(w.start()) != 0 {
		t.Fatal("the cycle ran while a manual probe was out")
	}
	close(release)
	if err := <-first; err != nil || len(entered) != 0 {
		t.Fatal(err, len(entered))
	}
	w.probing(failing)
	jobs := w.start()
	if _, err := w.RunNow(id); err != ErrRunning {
		t.Fatal("during the scheduled probe", err)
	}
	w.work(w.ctx, jobs[0])
	if _, err := w.RunNow(id); err != ErrRunning {
		t.Fatal("in the retry gap", err)
	}
	w.after(2 * time.Second)
	w.probing(passing)
	if _, err := w.RunNow(id); err != nil {
		t.Fatal("after the cycle", err)
	}
}

func TestFR_CHECK_09_10_RunNowOfAPausedMissingOrImpossibleCheck(t *testing.T) {
	w := newSched(t, 1)
	id := w.add(1, func(c *storeconfig.Check) { c.Type, c.Target = "icmp", "host1.test" })
	if _, err := w.RunNow(checkID(9)); err != storeconfig.ErrNotFound {
		t.Fatal(err)
	}
	if _, err := w.RunNow(""); err != storeconfig.ErrNotFound {
		t.Fatal(err)
	}
	w.probing(func(Spec) Result { return Result{Error: ICMPNotPermitted} })
	if _, err := w.RunNow(id); err != ICMPNotPermitted {
		t.Fatal(err)
	}
	if w.standing(id) != `unknown f0 s0 "icmp_not_permitted" rows 0` {
		t.Fatal(w.standing(id))
	}
	w.probing(failing)
	w.loaded()
	for range 3 {
		w.turn()
		w.advance(2 * time.Second)
	}
	w.probing(func(Spec) Result { return Result{Error: ICMPNotPermitted} })
	if _, err := w.RunNow(id); err != ICMPNotPermitted || w.standing(id) != `crit f1 s0 "icmp_not_permitted" rows 1` {
		t.Fatal("run now moved the counters", err, w.standing(id))
	}
	w.exec("UPDATE checks SET target = 'host2.test' WHERE id = ?", id)
	w.probing(func(Spec) Result { return Result{Error: ICMPNotPermitted} })
	w.advance(time.Hour)
	w.turn()
	w.probing(passing)
	if _, err := w.RunNow(id); err != nil || w.state(id).LastError != "" || w.state(id).State != "unknown" {
		t.Fatal("a ping that works clears the configuration error", w.state(id), err)
	}
	w.exec("UPDATE checks SET paused_at = 1 WHERE id = ?", id)
	w.probing(func(Spec) Result { t.Fatal("a paused check was probed"); return Result{} })
	if _, err := w.RunNow(id); err != ErrPaused {
		t.Fatal(err)
	}
}

func TestFR_CHECK_09_RunNowOnAStoppingHubWritesNothing(t *testing.T) {
	w := newSched(t, 1)
	id := w.add(1)
	ctx, stop := context.WithCancel(t.Context())
	w.Scheduler.ctx = ctx
	w.probing(func(Spec) Result { stop(); return Result{Error: Timeout} })
	if _, err := w.RunNow(id); err != ErrStopped {
		t.Fatal(err)
	}
	if len(w.results(id)) != 0 {
		t.Fatal("a stopping hub wrote a failure")
	}
}

func TestFR_CHECK_06_ResultsDatedAheadDoNotMakeACheckSlow(t *testing.T) {
	w := newSched(t, 4)
	id := w.add(1, func(c *storeconfig.Check) { c.IntervalSeconds, c.SlowMS, c.Retries = 30, ms(100), 0 })
	w.probing(slow)
	w.advance(3 * time.Hour)
	w.turn()
	w.after(30 * time.Second)
	w.after(30 * time.Second)
	if w.state(id).State != "warn" {
		t.Fatal(w.state(id).State)
	}
	w.advance(-3 * time.Hour)
	w.probing(passing)
	w.after(30 * time.Second)
	if w.state(id).State != "ok" {
		t.Fatal(w.state(id).State)
	}
	w.probing(slow)
	w.after(30 * time.Second)
	w.after(30 * time.Second)
	w.after(30 * time.Second)
	if w.state(id).State != "warn" {
		t.Fatal("the rows from ahead still decide", w.state(id).State)
	}
}

func TestFR_CHECK_06_C2_07_TheStreamCarriesTheStoredLastResultWhenPingStopsBeingPermitted(t *testing.T) {
	w := newSched(t, 4)
	id := w.add(1, func(c *storeconfig.Check) { c.Type, c.Target, c.IntervalSeconds = "icmp", "host1.test", 30 })
	w.turn()
	stored := w.results(id)[0]
	w.probing(func(Spec) Result { return Result{Error: ICMPNotPermitted} })
	w.after(30 * time.Second)
	last := w.events[len(w.events)-1]
	if last.LastResult == nil || last.LastResult.TS != stored.TS || last.Status != "pending" {
		t.Fatalf("%+v", last)
	}
}

func TestFR_CHECK_02_06_TheRetryGapHoldsNoSlot(t *testing.T) {
	w := newSched(t, 1)
	down := w.add(1, func(c *storeconfig.Check) { c.IntervalSeconds, c.Retries = 30, 2 })
	up := w.add(2, func(c *storeconfig.Check) { c.IntervalSeconds = 30 })
	w.probing(func(s Spec) Result {
		if s.Target == "host1.test:80" {
			return failing(s)
		}
		return passing(s)
	})
	if w.turn() != 2 || len(w.results(up)) != 1 || len(w.results(down)) != 0 {
		t.Fatal("the second check waited for the retries of the first", w.results(up))
	}
}

func TestFR_CHECK_07_OneCheckThatCannotBeStoredStopsNoOther(t *testing.T) {
	w := newSched(t, 4)
	for n := range 30 {
		w.add(n, func(c *storeconfig.Check) { c.IntervalSeconds = 30 })
	}
	if err := w.DB.Metrics.Writer.Do(w.ctx, func(tx *sqlitex.Tx) error {
		_, err := tx.Exec(fmt.Sprintf(`CREATE TRIGGER full BEFORE INSERT ON check_results WHEN NEW.check_id = '%s'
			BEGIN SELECT RAISE(ABORT, 'database or disk is full'); END`, checkID(3)))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		if w.turn() != 30 {
			t.Fatal("not every check ran")
		}
		w.advance(30 * time.Second)
	}
	if got := w.rows("SELECT CAST(count(*) AS TEXT) FROM check_results"); got[0] != "145" {
		t.Fatal(got)
	}
	if got := w.rows("SELECT check_id FROM check_state WHERE check_id = '" + checkID(3) + "'"); len(got) != 0 {
		t.Fatal("half a cycle was stored", got)
	}
	if got := strings.Count(w.log.String(), "a check result was not stored"); got != 3 {
		t.Fatal("one report a minute, got", got, w.log.String())
	}
}

func TestFR_CHECK_02_06_TheSchedulerSleepsUntilTheNextCheckIsDue(t *testing.T) {
	w := newSched(t, 1)
	if got := w.idle(); got != time.Second {
		t.Fatal("an empty hub looks for new checks every second, got", got)
	}
	w.add(1, func(c *storeconfig.Check) { c.IntervalSeconds, c.Retries = 30, 0 })
	w.Jitter = func(time.Duration) time.Duration { return 400 * time.Millisecond }
	w.loaded()
	if got := w.idle(); got != 400*time.Millisecond {
		t.Fatal(got)
	}
	w.advance(400 * time.Millisecond)
	if got := w.idle(); got != time.Second {
		t.Fatal("a check that is due and waits for a slot does not spin the loop", got)
	}
}

func TestFR_CHECK_06_4_OnlyScheduledCyclesMakeACheckSlow(t *testing.T) {
	w := newSched(t, 1)
	id := w.add(1, func(c *storeconfig.Check) { c.IntervalSeconds, c.SlowMS, c.Retries = 30, ms(100), 0 })
	press := func(gives func(Spec) Result) {
		t.Helper()
		w.advance(time.Second)
		w.probing(gives)
		if _, err := w.RunNow(id); err != nil {
			t.Fatal(err)
		}
	}
	cycle := func(gives func(Spec) Result) string {
		t.Helper()
		w.advance(30 * time.Second)
		w.probing(gives)
		w.turn()
		return w.state(id).State
	}
	cycle(slow)
	cycle(slow)
	press(slow)
	if got := cycle(passing); got != "ok" {
		t.Fatal(got)
	}
	cycle(slow)
	cycle(slow)
	press(passing)
	if got := cycle(slow); got != "warn" {
		t.Fatal("a fast manual run broke the row of slow cycles", got)
	}
}

func TestFR_CHECK_10_AChangedTargetIsProbedSoon(t *testing.T) {
	w := newSched(t, 1)
	id := w.add(1, func(c *storeconfig.Check) { c.IntervalSeconds = 300 })
	w.turn()
	w.exec("UPDATE checks SET target = 'other.test:80' WHERE id = ?", id)
	w.Jitter = func(d time.Duration) time.Duration { return d - 1 }
	w.loaded()
	if w.after(5*time.Second) != 1 {
		t.Fatal("the new target waits for the old schedule")
	}
}

func TestFR_CHECK_01_03_TheProbeGetsEverySettingOfTheCheck(t *testing.T) {
	w := newSched(t, 1)
	w.add(1, func(c *storeconfig.Check) {
		c.Type, c.Target, c.TimeoutSeconds, c.SlowMS = "http", "https://site.test/a", 7, ms(250)
		c.Method, c.ExpectedStatus, c.Keyword, c.MaxRedirects, c.VerifyTLS = "HEAD", "204", "up", 2, false
	})
	var got []Spec
	w.probing(func(s Spec) Result { got = append(got, s); return Result{OK: true} })
	w.turn()
	want := Spec{Type: HTTP, Target: "https://site.test/a", Timeout: 7 * time.Second, Method: "HEAD", ExpectedStatus: "204", Keyword: "up",
		MaxRedirects: 2, SkipTLSVerify: true, SlowAfter: 250 * time.Millisecond}
	if len(got) != 1 || got[0] != want {
		t.Fatal(got)
	}
}

func TestFR_CHECK_06_C2_05_AHubWithNoRouteStoresNoResultAndKeepsStateAndCounters(t *testing.T) {
	w := newSched(t, 4)
	id := w.add(1, func(c *storeconfig.Check) { c.IntervalSeconds, c.Retries = 30, 0 })
	w.probing(failing)
	w.turn()
	since := w.state(id).Since
	offline := func(Spec) Result { return Result{Error: HubOffline} }
	w.probing(offline)
	for range 3 {
		w.after(30 * time.Second)
	}
	if w.standing(id) != `crit f1 s0 "hub_offline" rows 1` || w.state(id).Since != since {
		t.Fatal(w.standing(id))
	}
	if last := w.events[len(w.events)-1]; last.Status != "crit" || *last.LastResult.Error != "refused" {
		t.Fatalf("%+v", last)
	}
	if _, err := w.RunNow(id); err != HubOffline || w.standing(id) != `crit f1 s0 "hub_offline" rows 1` {
		t.Fatal(err, w.standing(id))
	}
	w.probing(passing)
	w.advance(time.Second)
	if _, err := w.RunNow(id); err != nil || w.state(id).LastError != "" {
		t.Fatal("a run that reaches the target clears it", err, w.state(id).LastError)
	}
	w.after(30 * time.Second)
	w.probing(offline)
	w.after(30 * time.Second)
	if w.standing(id) != `ok f0 s1 "hub_offline" rows 3` {
		t.Fatal(w.standing(id))
	}
	if got := w.rows("SELECT level FROM hub_events ORDER BY id"); !slices.Equal(got, []string{"crit", "ok"}) {
		t.Fatal("a hub with no route is not a change of the check", got)
	}
}

func TestFR_CHECK_06_4_C2_08_SlowCyclesOfAnOldTargetDoNotWarnAboutTheNewOne(t *testing.T) {
	w := newSched(t, 16)
	id := w.add(1, func(c *storeconfig.Check) { c.IntervalSeconds, c.SlowMS, c.Retries = 30, ms(100), 0 })
	cycle := func() string {
		w.turn()
		w.advance(30 * time.Second)
		return w.state(id).State
	}
	w.probing(slow)
	cycle()
	cycle()
	if got := cycle(); got != "warn" {
		t.Fatal(got)
	}
	c := w.stored(id)
	c.Target = "new.test:80"
	w.save(c)
	if err := w.DB.Metrics.Writer.Do(w.ctx, func(tx *sqlitex.Tx) error {
		return storemetrics.SaveCheckState(w.ctx, tx, storemetrics.CheckState{CheckID: id, State: "unknown", Since: 1})
	}); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"ok", "ok", "warn"} {
		if got := cycle(); got != want {
			t.Fatal(i, got, "want", want, w.standing(id))
		}
	}
}

func TestFR_CHECK_07_09_RunNowNeverReplacesTheCycleResultOfTheSameSecond(t *testing.T) {
	w := newSched(t, 4)
	id := w.add(1, func(c *storeconfig.Check) { c.IntervalSeconds, c.Retries = 30, 0 })
	w.probing(failing)
	w.turn()
	w.probing(passing)
	got, err := w.RunNow(id)
	if err != nil || !got.OK {
		t.Fatal(got, err)
	}
	rows := w.results(id)
	if len(rows) != 1 || rows[0].OK || rows[0].Trigger != "scheduled" {
		t.Fatalf("%+v", rows)
	}
	if last := w.events[len(w.events)-1].LastResult; last.OK || last.Trigger != "scheduled" {
		t.Fatalf("%+v", last)
	}
	w.advance(time.Second)
	w.RunNow(id)
	w.probing(failing)
	w.RunNow(id)
	if rows := w.results(id); len(rows) != 2 || rows[0].OK || rows[0].Trigger != "manual" {
		t.Fatalf("a manual run replaces a manual one %+v", rows)
	}
	w.advance(30 * time.Second)
	w.RunNow(id)
	w.probing(passing)
	w.turn()
	if rows := w.results(id); !rows[0].OK || rows[0].Trigger != "scheduled" {
		t.Fatalf("a cycle replaces a manual run of the same second %+v", rows[0])
	}
}

func TestFR_CHECK_02_C2_04_ALateStartSaysHowManySlotsAreTaken(t *testing.T) {
	w := newSched(t, 16)
	id := w.add(1, func(c *storeconfig.Check) { c.IntervalSeconds = 30 })
	release, entered := make(chan struct{}), make(chan struct{}, 2)
	w.probing(func(Spec) Result {
		entered <- struct{}{}
		<-release
		return Result{OK: true}
	})
	w.loaded()
	done := make(chan struct{})
	go func() { defer close(done); w.RunNow(id) }()
	<-entered
	w.advance(10 * time.Second)
	if len(w.start()) != 0 {
		t.Fatal("the cycle ran beside the manual probe")
	}
	close(release)
	<-done
	if len(w.start()) != 1 {
		t.Fatal("the cycle did not start")
	}
	if got := w.log.String(); !strings.Contains(got, `msg="checks start late" late=1 in_use=1 slots=16`) {
		t.Fatal(got)
	}
}

func TestFR_CHECK_11_TheExpiryDateMovesWithTheDaysOfTheSameCertificate(t *testing.T) {
	w := newSched(t, 4)
	id := w.add(1, func(c *storeconfig.Check) {
		c.Type, c.Target, c.IntervalSeconds, c.Retries = "http", "https://site.test", 30, 0
	})
	stored := func(days int, notAfter int64) {
		t.Helper()
		s := w.state(id)
		if s.TLSDaysLeft == nil || s.TLSNotAfter == nil || *s.TLSDaysLeft != days || *s.TLSNotAfter != notAfter {
			t.Fatalf("state holds days %v and date %v, want %d and %d", s.TLSDaysLeft, s.TLSNotAfter, days, notAfter)
		}
	}
	presents := func(days int, notAfter int64) {
		w.probing(func(Spec) Result { return Result{OK: true, TLSDaysLeft: &days, TLSNotAfter: &notAfter} })
		w.turn()
	}
	presents(10, 1000)
	stored(10, 1000)
	w.probing(failing)
	w.after(30 * time.Second)
	stored(10, 1000)
	w.probing(func(Spec) Result { return Result{OK: true, TLSDaysLeft: ms(5), TLSNotAfter: new(int64(500))} })
	w.after(30 * time.Second)
	stored(5, 500)
	if err := storemetrics.ResetCheckState(t.Context(), w.DB.Metrics.Writer, id, 1); err != nil {
		t.Fatal(err)
	}
	if s := w.state(id); s.TLSDaysLeft != nil || s.TLSNotAfter != nil {
		t.Fatalf("a changed check kept the old certificate: %v %v", s.TLSDaysLeft, s.TLSNotAfter)
	}
}

func TestFR_CHECK_06_FR_HUB_07_TheHistorySaysWhyInWords(t *testing.T) {
	source, err := os.ReadFile("check.go")
	if err != nil {
		t.Fatal(err)
	}
	said := map[Code]struct {
		status int
		want   string
	}{
		Timeout:     {0, "no answer in time"},
		DNS:         {0, "the name was not found"},
		Refused:     {0, "the connection was refused"},
		Unreachable: {0, "the address could not be reached"},
		TLS:         {0, "the secure connection failed"},
		CertExpired: {0, "the certificate has expired"},
		Status:      {503, "unexpected status 503"},
		Keyword:     {200, "the keyword was not in the page"},
		Blocked:     {302, "the hub does not connect to this address"},
		Internal:    {0, "the hub could not run the check"},
	}
	for _, m := range regexp.MustCompile(`Code = "(\w+)"`).FindAllStringSubmatch(string(source), -1) {
		code := Code(m[1])
		if _, listed := said[code]; !listed && code != ICMPNotPermitted && code != HubOffline {
			t.Error("no sentence is expected for", code)
		}
	}
	for code, c := range said {
		w := newSched(t, 4)
		w.add(1, func(job *storeconfig.Check) {
			job.Type, job.Target, job.Retries = "http", "http://admin:hunter2@10.1.2.3:8443/health?token=hwe_TESTTESTTEST", 0
		})
		w.probing(func(Spec) Result { return Result{Error: code, StatusCode: c.status} })
		w.turn()
		if got := w.rows("SELECT text FROM hub_events"); !slices.Equal(got, []string{"check 1 is failing: " + c.want}) {
			t.Error(code, got)
		}
	}
}

func TestFR_CHECK_02_NFR_01_TheDefaultPoolTakesFortyDeadTargetsAtOnceAndEachOnlyOnce(t *testing.T) {
	c, err := config.Load([]string{"--config-dir", t.TempDir()}, func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	w := newSched(t, c.CheckConcurrency)
	for n := range 40 {
		w.add(n+1, func(c *storeconfig.Check) { c.IntervalSeconds = 30 })
	}
	w.loaded()
	if got := len(w.start()); got != 40 {
		t.Fatalf("%d of 40 dead targets are probed, the others wait", got)
	}
	for range 10 {
		w.advance(30 * time.Second)
		if got := len(w.start()); got != 0 {
			t.Fatalf("%d more probes of targets that have not answered", got)
		}
	}
	if _, err := w.RunNow(checkID(1)); !errors.Is(err, ErrRunning) {
		t.Fatal("a second probe of the same target:", err)
	}
}
