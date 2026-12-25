package check

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func TestFR_HUB_14_ALostResultIsNoWorkUntilItIsStored(t *testing.T) {
	w := newSched(t, 4)
	w.add(1)
	w.add(2)
	if w.turn(); !w.moving() {
		t.Fatal("two stored results")
	}
	w.exec("UPDATE checks SET name = name")
	full := func(sql string) {
		t.Helper()
		if err := w.DB.Metrics.Writer.Do(w.ctx, func(tx *sqlitex.Tx) error {
			_, err := tx.Exec(sql)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	full("CREATE TRIGGER full BEFORE INSERT ON check_results BEGIN SELECT RAISE(ABORT, 'database or disk is full'); END")
	if w.after(time.Minute); w.moving() {
		t.Fatal("nothing can be stored")
	}
	full("DROP TRIGGER full")
	if w.after(time.Minute); !w.moving() {
		t.Fatal("stored again")
	}
}

func TestFR_HUB_14_ALostResultGoesWithItsCheckAndOnlyWithIt(t *testing.T) {
	w := newSched(t, 4)
	lost := w.add(1)
	full := func(sql string) {
		t.Helper()
		if err := w.DB.Metrics.Writer.Do(w.ctx, func(tx *sqlitex.Tx) error {
			_, err := tx.Exec(sql)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	full("CREATE TRIGGER full BEFORE INSERT ON check_results WHEN NEW.check_id = '" + lost + "' BEGIN SELECT RAISE(ABORT, 'database or disk is full'); END")
	w.turn()
	w.add(2)
	if w.after(time.Minute); w.moving() {
		t.Fatal("another check stored its result, this one still cannot")
	}
	w.exec("UPDATE checks SET paused_at = 1 WHERE id = ?", lost)
	if w.after(time.Minute); !w.moving() {
		t.Fatal("the check whose result was lost is paused")
	}
}

func TestFR_HUB_14_ASchedulerThatCannotReadItsChecksDoesNotBeat(t *testing.T) {
	for _, readable := range []bool{true, false} {
		w := newSched(t, 1)
		if !readable {
			w.exec("ALTER TABLE checks RENAME TO broken")
		}
		var beats atomic.Int32
		w.Beat = func() { beats.Add(1) }
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			w.Run(ctx)
		}()
		for end := time.Now().Add(10 * time.Second); w.log.String() == "" && beats.Load() == 0 && time.Now().Before(end); {
			time.Sleep(time.Millisecond)
		}
		cancel()
		<-done
		if (beats.Load() > 0) != readable {
			t.Fatal(readable, beats.Load(), w.log)
		}
	}
}

func TestFR_HUB_14_AWaitingQueueThatDoesNotMoveIsNotABeat(t *testing.T) {
	w := newSched(t, 1)
	w.add(1)
	w.loaded()
	held := w.start()
	if len(held) != 1 {
		t.Fatal(held)
	}
	w.advance(5 * time.Second)
	if !w.moving() {
		t.Fatal("the probe has only started")
	}
	w.advance(time.Second)
	if w.moving() {
		t.Fatal("a probe that never returns")
	}
	w.work(w.ctx, held[0])
	if !w.moving() {
		t.Fatal("the probe returned")
	}
}

func TestFR_HUB_14_ALongQueueOfSlowProbesIsWork(t *testing.T) {
	w := newSched(t, 1)
	for n := range 5 {
		w.add(n + 1)
	}
	w.probing(func(Spec) Result {
		w.advance(50 * time.Second)
		return Result{Error: "timeout"}
	})
	w.loaded()
	for range 5 {
		for _, j := range w.start() {
			w.work(w.ctx, j)
		}
		if !w.moving() {
			t.Fatal("probes end one after the other")
		}
	}
}

func TestFR_HUB_14_B4_02_AHungSchedulerIsSilentAndASlowProbeIsNot(t *testing.T) {
	for _, hung := range []bool{false, true} {
		w := newSched(t, 1)
		w.add(1, func(c *storeconfig.Check) { c.IntervalSeconds, c.TimeoutSeconds, c.Retries = 300, 60, 5 })
		w.probing(func(Spec) Result { return Result{Error: "timeout"} })
		w.loaded()
		last := w.Timers.Elapsed()
		var held []job
		longest := time.Duration(0)
		for second := range 600 {
			held = append(held, w.start()...)
			if len(held) > 0 && second%60 == 59 && !hung {
				w.work(w.ctx, held[0])
				held = nil
			}
			if w.moving() {
				last = w.Timers.Elapsed()
			}
			longest = max(longest, w.Timers.Elapsed()-last)
			w.advance(time.Second)
		}
		if longest > 2*time.Minute != hung {
			t.Fatal("hung ", hung, ": no beat for ", longest)
		}
	}
}

func TestFR_HUB_14_B4_02_TheRunningSchedulerFallsSilentWhenItsOnlySlotHangs(t *testing.T) {
	w := newSched(t, 1)
	w.add(1)
	started, release := make(chan struct{}), make(chan struct{})
	w.probing(func(Spec) Result {
		close(started)
		<-release
		return Result{OK: true}
	})
	var beats atomic.Int32
	w.Beat = func() { beats.Add(1) }
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.Run(ctx)
	}()
	<-started
	pass := func() {
		for range 20 {
			w.advance(time.Second)
			time.Sleep(3 * time.Millisecond)
		}
	}
	pass()
	before := beats.Load()
	pass()
	after := beats.Load()
	cancel()
	close(release)
	<-done
	if before == 0 || after != before {
		t.Fatal("beats before and while it hangs: ", before, after)
	}
}
