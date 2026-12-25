package check

import (
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func (w *sched) beats(t *testing.T, during func()) int {
	t.Helper()
	n := 0
	w.Beat = func() { n++ }
	during()
	return n
}

func TestFR_HUB_14_AStoredResultIsABeatAndALostOneIsNot(t *testing.T) {
	w := newSched(t, 4)
	w.add(1)
	w.add(2)
	if n := w.beats(t, func() { w.turn() }); n != 2 || !w.moving() {
		t.Fatal("two stored results: ", n, w.moving())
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
	if n := w.beats(t, func() { w.after(time.Minute) }); n != 0 || w.moving() {
		t.Fatal("nothing can be stored: ", n, w.moving())
	}
	full("DROP TRIGGER full")
	if n := w.beats(t, func() { w.after(time.Minute) }); n != 2 || !w.moving() {
		t.Fatal("stored again: ", n, w.moving())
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
	w.advance(90 * time.Second)
	if !w.moving() {
		t.Fatal("90 seconds is still a slow probe")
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
