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

type slowly struct {
	*ticking
	took time.Duration
}

func (s *slowly) After(d time.Duration) <-chan time.Time {
	s.Advance(s.took)
	return s.ticking.After(d)
}

func TestFR_HUB_14_AnEngineTooSlowToHoldAConditionDoesNotBeat(t *testing.T) {
	for took, opens := range map[time.Duration]bool{10 * time.Second: true, 20 * time.Second: false} {
		w := newWorld(t)
		h := w.host("web-1")
		w.metric("UPDATE host_presence SET first_seen_at = last_seen_at WHERE host_id = ?", h.id)
		ctx, cancel := context.WithCancel(t.Context())
		done, beats := make(chan struct{}), 0
		timers := &slowly{&ticking{Fake: w.clock, after: make(chan struct{}, 64)}, took}
		w.engine = New(w.db, w.clock, timers, w.publish, slog.New(slog.DiscardHandler))
		w.engine.Beat = func() { beats++ }
		go func() {
			defer close(done)
			w.engine.Run(ctx)
		}()
		<-timers.after
		for range 40 {
			w.clock.Advance(15 * time.Second)
			<-timers.after
		}
		cancel()
		<-done
		opened := len(w.column("SELECT id FROM incidents WHERE rule_kind = 'host_offline'")) == 1
		if opened != opens || (beats > 30) != opens {
			t.Fatalf("a tick takes %s: opened %v, %d beats", took, opened, beats)
		}
	}
}

func TestFR_HUB_14_ARestartBetweenTwoTicksIsNotABeat(t *testing.T) {
	w := newWorld(t)
	beats := 0
	w.engine.Beat = func() { beats++ }
	round := func(after time.Duration, tick bool) {
		w.clock.Advance(after)
		w.engine.round(t.Context(), tick)
	}
	round(15*time.Second, true)
	round(15*time.Second, true)
	if beats == 0 {
		t.Fatal("a steady engine beats")
	}
	beats = 0
	for range 5 {
		round(20*time.Second, false)
		round(20*time.Second, false)
		round(20*time.Second, true)
	}
	if beats != 0 {
		t.Fatal("every count was cleared by a pass between the ticks: ", beats)
	}
	for range 20 {
		round(15*time.Second, true)
	}
	if beats == 0 {
		t.Fatal("steady again for five minutes, and no beat")
	}
}

func TestFR_HUB_14_AnEngineThatKeepsStartingItsCountsAgainDoesNotBeat(t *testing.T) {
	for ticks, opens := range map[int]bool{8: false, 24: true} {
		w := newWorld(t)
		h := w.host("web-1")
		w.metric("UPDATE host_presence SET first_seen_at = last_seen_at WHERE host_id = ?", h.id)
		beats, after := 0, 0
		w.engine.Beat = func() { beats++ }
		round := func(d time.Duration) {
			w.clock.Advance(d)
			w.engine.round(t.Context(), true)
		}
		for cycle := range 15 {
			round(40 * time.Second)
			beats = 0
			for range ticks {
				round(15 * time.Second)
			}
			if cycle < 2 && beats != ticks {
				t.Fatal("a jump that is not the third holds back more than one beat: ", beats, " of ", ticks)
			}
			if cycle > 1 {
				after = max(after, beats)
			}
		}
		opened := len(w.column("SELECT id FROM incidents WHERE rule_kind = 'host_offline'")) == 1
		if opened != opens || (after > 0) != opens {
			t.Fatalf("a gap every %d ticks: opened %v, %d beats", ticks, opened, after)
		}
	}
}
