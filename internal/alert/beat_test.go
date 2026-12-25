package alert

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
)

type ticking struct {
	*clock.Fake
	after chan struct{}
}

func (a *ticking) After(d time.Duration) <-chan time.Time {
	fire := a.Fake.After(d)
	a.after <- struct{}{}
	return fire
}

func TestFR_HUB_14_TheEngineBeatsOnlyAfterATickThatJudgedEverything(t *testing.T) {
	w := newWorld(t)
	w.host("web-1")
	w.exec("UPDATE backup_settings SET last_success_at = 1")
	beats := make(chan struct{}, 64)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	w.exec("CREATE TRIGGER full BEFORE INSERT ON incidents BEGIN SELECT RAISE(ABORT, 'database or disk is full'); END")
	timers := &ticking{Fake: w.clock, after: make(chan struct{}, 64)}
	w.engine = New(w.db, w.clock, timers, w.publish, slog.New(slog.DiscardHandler))
	w.engine.Beat = func() { beats <- struct{}{} }
	go func() {
		defer close(done)
		w.engine.Run(ctx)
	}()
	defer func() { cancel(); <-done }()
	ticked := func() {
		t.Helper()
		select {
		case <-timers.after:
		case <-time.After(10 * time.Second):
			t.Fatal("the engine did not finish a tick")
		}
	}
	tick := func() {
		t.Helper()
		w.clock.Advance(15 * time.Second)
		ticked()
	}
	ticked()
	for range 3 {
		tick()
	}
	if n := len(beats); n != 0 {
		t.Fatal("beats while no incident can be opened: ", n)
	}
	w.exec("DROP TRIGGER full")
	tick()
	select {
	case <-beats:
	case <-time.After(10 * time.Second):
		t.Fatal("no beat once the incident can be opened")
	}
	for range cap(beats) {
		w.engine.Poke("hst_00000000000000000000000000", nil)
		w.engine.Wake()
		time.Sleep(time.Millisecond)
	}
	if n := len(beats); n != 0 {
		t.Fatal("a pass between two ticks is not a beat: ", n)
	}
}
