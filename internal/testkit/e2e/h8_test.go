package e2e

import (
	"database/sql"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
)

func (w *world) beside() *sql.DB {
	w.t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(w.data, "metrics.db")+"?_txlock=immediate&_pragma=busy_timeout(5000)")
	if err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() { db.Close() })
	return db
}

func (w *world) meta(db *sql.DB, key string) (value string) {
	w.t.Helper()
	if err := db.QueryRow("SELECT value FROM metrics_meta WHERE key = ?", key).Scan(&value); err != nil {
		w.t.Fatal(key, err)
	}
	return value
}

func (w *world) caughtUp(db *sql.DB, when string) {
	w.t.Helper()
	got := w.meta(db, "rollup_1m.watermark")
	if want := strconv.FormatInt(w.hubTime().Unix()/60*60-120, 10); got != want {
		w.t.Fatalf("%s: the minute watermark is %q, want %s", when, got, want)
	}
}

func TestNFR_18_H8_01_TenMinuteJumpsLeaveNoRollupLag(t *testing.T) {
	w := newWorld(t)
	w.start()
	a := w.agent("a", w.admin().token()).start()
	a.reports(time.Minute)
	db := w.beside()
	for jump := range 20 {
		w.advance(10 * time.Minute)
		w.caughtUp(db, "jump "+strconv.Itoa(jump))
	}
}

func TestNFR_18_H8_01_TheStreamAndItsKeepaliveWaitOnTheFakeClock(t *testing.T) {
	w := newWorld(t)
	w.start()
	b := w.admin()
	live := b.stream()
	for beat := range 3 {
		w.advance(8 * time.Second)
		w.advance(7 * time.Second)
		changes := len(live.events("hub.status_changed"))
		b.want(200, "PATCH", "/api/v1/me", `{"display_name":"Ada"}`)
		w.eventually("the change made after the period", func() bool { return len(live.events("hub.status_changed")) > changes })
		if got := strings.Count(live.lines.String(), ":keepalive"); got != beat+1 {
			t.Fatalf("%d keepalives after %d periods", got, beat+1)
		}
	}
	w.agent("a", b.token()).start()
	w.until("host.created", time.Minute, func() bool { return len(live.events("host.created")) == 1 })
	b.want(204, "POST", "/api/v1/auth/logout", "")
	w.until("bye", time.Minute, func() bool { return len(live.events("bye")) == 1 })
	w.advance(15 * time.Second)
	w.advance(15 * time.Second)
}

func TestNFR_18_H8_02_AdvanceWaitsForASlowBackgroundJob(t *testing.T) {
	w := newWorld(t)
	w.start()
	now := w.hubTime()
	w.advance(now.Truncate(time.Minute).Add(time.Minute + 4*time.Second).Sub(now))
	db := w.beside()
	held, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	released := make(chan error, 1)
	since := clock.Stopwatch()
	go func() {
		<-clock.After(200 * time.Millisecond)
		released <- held.Rollback()
	}()
	w.advance(time.Second)
	if took := since(); took < 200*time.Millisecond {
		t.Fatalf("advance returned after %v, while the job was still blocked", took)
	}
	w.caughtUp(db, "after a slow job")
	if err := <-released; err != nil {
		t.Fatal(err)
	}
}

func TestNFR_18_H8_02_AnAdvanceWaitsForTheJobsAHubIsStillRunning(t *testing.T) {
	w := newWorld(t)
	w.start()
	w.terminate()
	w.alter(true, "DELETE FROM metrics_meta")
	w.alter(true, "INSERT INTO host_samples (host_id, ts, agent_ts) VALUES ('hst_gone', 0, 0)")
	w.start()
	w.advance(10 * time.Minute)
	w.caughtUp(w.beside(), "after a start that was still rolling up")
}

func TestNFR_18_H8_03_AHubWhoseJobsWaitOnTheFakeClockStops(t *testing.T) {
	w := newWorld(t)
	w.start()
	w.admin().stream()
	w.advance(time.Minute)
	w.terminate()
	if log := w.log.String(); strings.Contains(log, "did not close in time") || strings.Contains(log, "did not finish in time") {
		t.Fatal(tail(log, 30))
	}
}

func TestNFR_18_H8_05_AFailingJobHoldsNeitherAdvanceNorTheJobDueWithIt(t *testing.T) {
	w := newWorld(t)
	w.start()
	w.advance(time.Minute)
	db := w.beside()
	if _, err := db.Exec(`CREATE TRIGGER h8_broken_job BEFORE INSERT ON metrics_meta WHEN NEW.key = 'rollup_1m.watermark'
		BEGIN SELECT RAISE(ABORT, 'broken job'); END`); err != nil {
		t.Fatal(err)
	}
	for round := range 2 {
		w.advance(10 * time.Minute)
		got := w.meta(db, "job.retention_raw.last_run_at")
		if want := strconv.FormatInt(w.hubTime().Unix(), 10); got != want {
			t.Fatalf("round %d: retention_raw last ran at %q, want %s", round, got, want)
		}
		w.eventually("the broken job is logged", func() bool {
			return strings.Count(w.log.String(), `msg="background job failed" job=rollup_1m `) > round
		})
	}
	w.pass(time.Minute)
	failures := func() int { return strings.Count(w.log.String(), `msg="background job failed" job=rollup_1m `) }
	w.eventually("the third failure", func() bool { return failures() >= 3 })
	if got := failures(); got != 3 {
		t.Fatalf("the broken job failed %d times, want 3", got)
	}
}

type looper struct{ wake, working, release, never chan struct{} }

func (l *looper) run(timers clock.Timers) {
	beat := timers.After(time.Hour)
	for {
		select {
		case _, open := <-l.wake:
			if !open {
				return
			}
			l.work()
		case <-beat:
		}
	}
}

func (l *looper) work() {
	l.working <- struct{}{}
	select {
	case <-l.release:
	case <-l.never:
	}
}

func TestNFR_18_H8_02_ALoopIsWaitingOnlyInItsOwnSelect(t *testing.T) {
	const name = internal + "testkit/e2e.(*looper).run"
	hubWaiters[name] = true
	defer delete(hubWaiters, name)
	timers := &hubTimers{Fake: clock.NewFake(time.Unix(0, 0))}
	l := &looper{wake: make(chan struct{}), working: make(chan struct{}), release: make(chan struct{})}
	waiting := func() bool { return parked(false) }
	if parked(true) {
		t.Fatal("a ready hub whose loop has not started counts as waiting")
	}
	go l.run(timers)
	await("the loop never waited", waiting)
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	l.wake <- struct{}{}
	if waiting() {
		t.Fatal("a loop that was woken and has not run yet counts as waiting")
	}
	<-l.working
	if waiting() {
		t.Fatal("a loop woken by a channel counts as waiting while it works")
	}
	l.release <- struct{}{}
	await("the loop never waited again", waiting)
	close(l.wake)
	await("a loop that returned is still waited for", waiting)
}

type twoTimers struct{ poke, done chan struct{} }

func (l *twoTimers) run(timers clock.Timers) {
	tick := timers.After(5 * time.Second)
	var retry <-chan time.Time
	for {
		select {
		case <-l.poke:
			retry = timers.After(2 * time.Second)
		case <-retry:
			retry = nil
		case <-tick:
			tick = timers.After(5 * time.Second)
		case <-l.done:
			return
		}
	}
}

func TestNFR_18_H8_02_ALoopWhoseSecondTimerFiredStillCountsAsWaiting(t *testing.T) {
	const name = internal + "testkit/e2e.(*twoTimers).run"
	hubWaiters[name] = true
	defer delete(hubWaiters, name)
	timers := &hubTimers{Fake: clock.NewFake(time.Unix(0, 0))}
	l := &twoTimers{make(chan struct{}), make(chan struct{})}
	defer close(l.done)
	go l.run(timers)
	l.poke <- struct{}{}
	timers.settle(t.Context(), &readiness{})
	timers.Advance(2 * time.Second)
	timers.settle(t.Context(), &readiness{})
}

func TestNFR_18_H8_02_AGoroutineThatHasNotStartedIsNotWaiting(t *testing.T) {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	var started sync.WaitGroup
	release := make(chan struct{})
	started.Go(func() { <-release })
	early := parked(false)
	close(release)
	started.Wait()
	if early {
		t.Fatal("a goroutine that has not run yet counts as waiting")
	}
}
