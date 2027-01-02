package alert

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"strconv"
	"testing"
	"time"

	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type stalling struct {
	*world
	beats []time.Duration
}

func stallWorld(t testing.TB) *stalling {
	s := &stalling{world: newWorld(t)}
	s.engine.Beat = func() { s.beats = append(s.beats, s.clock.Elapsed()) }
	return s
}

func (s *stalling) run(d time.Duration) {
	s.t.Helper()
	for end := s.clock.Elapsed() + d; s.clock.Elapsed() < end; {
		s.clock.Advance(time.Second)
		now := s.clock.Elapsed()
		for _, c := range sorted(s.checks) {
			if c.runs && now >= c.due {
				s.probe(c)
				c.due = now + time.Minute
			}
		}
		for _, h := range sorted(s.hosts) {
			if h.up && now >= h.due {
				h.due = now + h.every
				s.push(h)
			}
		}
		if now >= s.nextRun {
			s.nextRun = now + tickEvery
			s.engine.round(context.Background(), true)
		}
	}
}

func (s *stalling) every(period, stall time.Duration, times int) {
	s.t.Helper()
	for range times {
		s.clock.Advance(stall)
		s.run(period - stall)
	}
}

func (s *stalling) beatsSince(at time.Duration) (n int) {
	for _, beat := range s.beats {
		if beat > at {
			n++
		}
	}
	return n
}

func (s *stalling) opened(name string) bool {
	return len(s.column("SELECT id FROM incidents WHERE host_id = ?", s.hosts[name].id)) > 0
}

type stallCase struct {
	period, slowest, rule time.Duration
}

type stallResult struct {
	dead, hot, healthy  bool
	beats               int
	quietAfterLastStall time.Duration
}

func playStalls(t testing.TB, c stallCase, stall time.Duration, times int) (r stallResult) {
	s := stallWorld(t)
	s.only("host_offline")
	s.newRule("metric_threshold", "today", `{"metric":"cpu","op":"gt","threshold":85,"clear":75,"recover_for_seconds":120}`, int(c.rule/time.Second))
	slow, dies, hot := s.host("slow"), s.host("dies"), s.host("hot")
	slow.up, dies.up, hot.up, slow.every = true, true, true, c.slowest
	s.run(10 * time.Minute)
	dies.up, hot.cpu = false, 97
	s.every(c.period, stall, 3)
	third := s.clock.Elapsed() - (c.period - stall)
	s.every(c.period, stall, times-3)
	r.beats = s.beatsSince(third + tickEvery)
	r.dead, r.hot, r.healthy = s.opened("dies"), s.opened("hot"), !s.opened("slow")
	last := s.clock.Elapsed() - (c.period - stall)
	before := len(s.beats)
	s.run(20 * time.Minute)
	r.quietAfterLastStall = 20 * time.Minute
	for _, beat := range s.beats[before-min(before, r.beats):] {
		if beat > last+tickEvery {
			r.quietAfterLastStall = beat - last
			break
		}
	}
	return r
}

func TestFR_HUB_14_ARY141_AStallEvery330SecondsWithOneSlowAgentStopsTheBeat(t *testing.T) {
	r := playStalls(t, stallCase{330 * time.Second, time.Minute, 10 * time.Minute}, 40*time.Second, 5)
	if r.dead {
		t.Fatal("the world no longer hides the dead server")
	}
	if r.beats != 0 || !r.healthy {
		t.Fatalf("%d beats while the dead server cannot be reported, healthy silent %v", r.beats, r.healthy)
	}
}

func TestFR_HUB_14_ARY141_NoBeatWhileAWaitingAlertCannotBeRaised(t *testing.T) {
	oneGoroutine(t)
	for _, period := range []time.Duration{200, 290, 330, 420, 600} {
		for _, slowest := range []time.Duration{15 * time.Second, time.Minute} {
			for _, rule := range []time.Duration{2 * time.Minute, 5 * time.Minute, 10 * time.Minute} {
				c := stallCase{period * time.Second, slowest, rule}
				r := playStalls(t, c, 40*time.Second, 5)
				t.Logf("| %s | %s | %s | %v | %v | %d | %s |", c.period, slowest, rule, r.dead, r.hot, r.beats, r.quietAfterLastStall.Round(time.Second))
				if r.beats > 0 && !(r.dead && (r.hot || c.rule > steadyMost)) {
					t.Errorf("%+v: beats although an alert was never raised: %+v", c, r)
				}
				if !r.healthy {
					t.Errorf("%+v: a healthy server was accused", c)
				}
				if r.quietAfterLastStall > steadyMost+tickEvery {
					t.Errorf("%+v: no beat %s after the last stall", c, r.quietAfterLastStall)
				}
			}
		}
	}
}

func TestFR_HUB_14_ARY141_TheCalmAskedForFollowsTheLongestWaitingAlert(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*stalling)
		want   time.Duration
	}{
		"only a dead server":          {func(*stalling) {}, 5 * time.Minute},
		"a slow agent":                {func(s *stalling) { s.host("slow").every = time.Minute }, steadyMost},
		"a rule of five minutes":      {func(s *stalling) { s.newRule("metric_threshold", "today", cpuRule, 300) }, 6 * time.Minute},
		"a rule of five minutes, log": {func(s *stalling) { s.newRule("metric_threshold", "log", cpuRule, 300) }, steadyLeast},
		"a rule of an hour":           {func(s *stalling) { s.newRule("metric_threshold", "wake", cpuRule, 3600) }, steadyMost},
		"five failed checks":          {func(s *stalling) { s.slowCheck(5) }, 6 * time.Minute},
		"one failed check every five minutes": {func(s *stalling) {
			s.slowCheck(1)
			s.exec("UPDATE checks SET interval_seconds = 300")
		}, 6 * time.Minute},
		"a check rule that holds for three minutes": {func(s *stalling) {
			s.slowCheck(2)
			s.exec("UPDATE alert_rules SET for_seconds = 180 WHERE kind = 'check_failing'")
		}, 6 * time.Minute},
		"a server left to die slowly": {func(s *stalling) { s.newRule("host_offline", "wake", `{"recover_samples":2}`, 330) }, 390 * time.Second},
		"a switched off rule": {func(s *stalling) {
			s.exec("UPDATE alert_rules SET enabled = 0 WHERE id = ?", s.newRule("metric_threshold", "wake", cpuRule, 3600))
		}, steadyLeast},
	} {
		s := stallWorld(t)
		s.only("host_offline", "check_failing")
		s.host("a")
		c.change(s)
		for _, h := range s.hosts {
			h.up = true
		}
		s.run(2 * time.Minute)
		s.every(2*time.Minute, 40*time.Second, 3)
		if got := s.engine.Calming(); got != c.want {
			t.Errorf("%s: %s without a stall asked for, want %s", name, got, c.want)
		}
		s.run(c.want)
		if got := s.engine.Calming(); got != 0 {
			t.Errorf("%s: still waiting after %s of calm", name, c.want)
		}
	}
}

func TestFR_HUB_14_ARY141_AnAlertThatCannotBeStoredKeepsNeitherTheBannerNorTheStallReason(t *testing.T) {
	s := stallWorld(t)
	s.only("host_offline")
	s.host("a").up, s.host("dead").up = true, true
	s.run(2 * time.Minute)
	s.every(2*time.Minute, 40*time.Second, 3)
	s.exec("CREATE TRIGGER full BEFORE INSERT ON incidents BEGIN SELECT RAISE(ABORT, 'constraint'); END")
	s.hosts["dead"].up = false
	s.run(10 * time.Minute)
	beats := len(s.beats)
	s.run(time.Hour)
	if got := s.engine.Calming(); got != 0 {
		t.Fatal("an hour without a stall, still waiting: ", got)
	}
	if len(s.beats) != beats {
		t.Fatal("beats while an incident cannot be stored: ", len(s.beats)-beats)
	}
}

func TestFR_HUB_14_ARY141_TheEngineHasBeatenWhenItSaysTheCalmIsOver(t *testing.T) {
	s := stallWorld(t)
	s.only("host_offline")
	s.host("a").up = true
	s.run(2 * time.Minute)
	s.every(2*time.Minute, 40*time.Second, 3)
	beats, said := len(s.beats), false
	s.engine.send = func(name string, _ any) {
		if name == "hub.status_changed" {
			said = true
			if len(s.beats) == beats {
				t.Error("the calm is announced before the engine has beaten")
			}
		}
	}
	s.run(6 * time.Minute)
	if !said {
		t.Fatal("the calm was never announced")
	}
}

func TestFR_HUB_14_ARY141_ARuleAddedAfterTheCalmAsksForNoNewOne(t *testing.T) {
	s := stallWorld(t)
	s.only("host_offline")
	s.host("a").up = true
	s.run(2 * time.Minute)
	s.every(2*time.Minute, 40*time.Second, 3)
	s.run(4 * time.Minute)
	if got := s.engine.Calming(); got != 0 {
		t.Fatal("five and a half minutes of calm are enough: ", got)
	}
	s.newRule("metric_threshold", "today", cpuRule, 600)
	s.run(15 * time.Second)
	if got := s.engine.Calming(); got != 0 {
		t.Fatal("no new stall, but waiting: ", got)
	}
}

func TestFR_HUB_14_ARY141_TheStallsOf30DecemberKeepTheBeatGapUnderTenMinutes(t *testing.T) {
	oneGoroutine(t)
	s := stallWorld(t)
	s.only("host_offline", "check_failing")
	s.newRule("metric_threshold", "today", cpuRule, 600)
	s.check("shop", "").runs = true
	slow := s.host("slow")
	slow.up, slow.every = true, time.Minute
	s.host("web-1").up = true
	s.run(10 * time.Minute)
	from := s.clock.Elapsed()
	for _, stall := range []struct{ after, long time.Duration }{{170, 33}, {2, 29}, {3, 62}} {
		s.run(stall.after * time.Second)
		s.clock.Advance(stall.long * time.Second)
	}
	s.run(15 * time.Minute)
	worst := time.Duration(0)
	for phase := range 60 {
		sent := from - 2*time.Minute + time.Duration(phase)*time.Second
		for at, due := sent, sent; at < s.clock.Elapsed(); at += time.Second {
			if at < due || s.frozen(from, at) {
				continue
			}
			due = at + time.Minute
			if s.working(at) {
				worst, sent = max(worst, at-sent), at
			}
		}
	}
	t.Log("longest gap between two heartbeats:", worst)
	if worst >= 10*time.Minute {
		t.Error("a service with a grace of ten minutes calls the hub down: ", worst)
	}
}

func (s *stalling) frozen(from, at time.Duration) bool {
	at -= from
	return at > 170*time.Second && at < 203*time.Second || at > 205*time.Second && at < 234*time.Second || at > 237*time.Second && at < 299*time.Second
}

func (s *stalling) working(at time.Duration) bool {
	for _, beat := range s.beats {
		if beat <= at && at-beat <= 2*time.Minute {
			return true
		}
	}
	return false
}

const cpuRule = `{"metric":"cpu","op":"gt","threshold":85,"clear":75,"recover_for_seconds":120}`

func (s *stalling) slowCheck(failures int) {
	s.check("site", "")
	s.exec(`UPDATE alert_rules SET params_json = json_set(params_json, '$.fail_count', ?) WHERE kind = 'check_failing'`, failures)
}

func TestFR_HUB_14_ARY141_TheHubSaysWhenItStartsAndStopsWaiting(t *testing.T) {
	s := stallWorld(t)
	s.host("a").up = true
	changes := func() (n int) {
		for _, event := range s.published() {
			if event == "hub.status_changed {}" {
				n++
			}
		}
		return n
	}
	s.run(2 * time.Minute)
	for stalls := range 2 {
		s.every(2*time.Minute, 40*time.Second, 1)
		if n := changes(); n != 0 || s.engine.Calming() != 0 {
			t.Fatal(stalls+1, " stalls are not a pattern: ", n, s.engine.Calming())
		}
	}
	s.every(2*time.Minute, 40*time.Second, 3)
	if n := changes(); n != 1 || s.engine.Calming() == 0 {
		t.Fatal("stalling again and again is said once: ", n, s.engine.Calming())
	}
	s.run(20 * time.Minute)
	if n := changes(); n != 1 || s.engine.Calming() != 0 {
		t.Fatal("calm again is said once: ", n, s.engine.Calming())
	}
}

func TestFR_HUB_14_ARY141_RandomStallingHubs(t *testing.T) {
	oneGoroutine(t)
	runs, seed := 40, uint64(141)
	if s := os.Getenv("WORLD_RUNS"); s != "" {
		runs, _ = strconv.Atoi(s)
	}
	if s := os.Getenv("WORLD_SEED"); s != "" {
		seed, _ = strconv.ParseUint(s, 10, 64)
	}
	silent, missed := 0, 0
	for run := range runs {
		ok := t.Run(fmt.Sprint(run), func(t *testing.T) {
			dice := rand.New(rand.NewPCG(seed+uint64(run), 141))
			between := func(least, most int) time.Duration { return time.Duration(least+dice.IntN(most-least+1)) * time.Second }
			period := between(100, 900)
			stall := min(between(31, 200), period-30*time.Second)
			rule := between(0, 600)
			s := stallWorld(t)
			s.only("host_offline")
			s.newRule("metric_threshold", "today", cpuRule, int(rule/time.Second))
			healthy, dies, hot := s.host("healthy"), s.host("dies"), s.host("hot")
			for _, h := range []*simHost{healthy, dies, hot} {
				h.up, h.every = true, []time.Duration{15, 30, 60}[dice.IntN(3)]*time.Second
			}
			s.run(between(300, 600))
			hot.cpu, dies.up = 97, false
			steady, restarts := dice.IntN(2) == 0, dice.IntN(3) > 0
			times := 5
			for i := range times {
				d := stall
				if !steady {
					d = between(31, 200)
					period = d + between(30, 700)
				}
				if s.clock.Advance(d); restarts && dice.IntN(2) == 0 {
					s.start()
				}
				if i == 2 {
					s.beats = nil
				}
				s.run(period - d)
			}
			if s.opened("healthy") {
				t.Fatalf("seed %d: a healthy server was accused", seed+uint64(run))
			}
			if !s.opened("dies") || !s.opened("hot") {
				missed++
				if len(s.beats) == 0 {
					silent++
				} else if !s.opened("dies") || rule <= 5*time.Minute {
					t.Fatalf("seed %d: period %s, stall %s, rule %s: %d beats, dead %v, hot %v", seed+uint64(run), period, stall, rule, len(s.beats), s.opened("dies"), s.opened("hot"))
				}
			}
			dies.up = true
			s.run(30 * time.Minute)
			if s.opened("healthy") || len(s.column("SELECT id FROM incidents WHERE status = 'open' AND rule_kind = 'host_offline'")) != 0 {
				t.Fatalf("seed %d: a server that reports is still held dead", seed+uint64(run))
			}
		})
		if !ok {
			return
		}
	}
	t.Logf("%d hubs, %d with an alert never raised during the stalls, %d of those silent to the heartbeat", runs, missed, silent)
}

func (s *stalling) start() {
	beat := s.engine.Beat
	s.restart()
	s.engine.Beat = beat
	s.engine.begin(context.Background())
}

func TestFR_HUB_14_ARY160_AHubThatStallsAndStartsInTurnDoesNotBeat(t *testing.T) {
	for _, c := range []struct {
		period, agent time.Duration
		order         string
	}{
		{5 * time.Minute, time.Minute, "sk"}, {6 * time.Minute, time.Minute, "sk"}, {200 * time.Second, 15 * time.Second, "sk"},
		{5 * time.Minute, time.Minute, "ks"}, {5 * time.Minute, time.Minute, "ssk"}, {5 * time.Minute, time.Minute, "skk"},
	} {
		t.Run(fmt.Sprint(c), func(t *testing.T) {
			s := stallWorld(t)
			s.only("host_offline")
			slow, dies := s.host("slow"), s.host("dies")
			slow.up, slow.every, dies.up = true, c.agent, true
			s.start()
			s.run(10 * time.Minute)
			dies.up = false
			for i := range 15 {
				if i == 3 {
					s.beats = nil
				}
				if s.clock.Advance(40 * time.Second); c.order[i%len(c.order)] == 'k' {
					s.start()
				}
				s.run(c.period - 40*time.Second)
			}
			if s.opened("dies") {
				t.Fatal("this hub can report the dead server")
			}
			if len(s.beats) != 0 {
				t.Fatal(len(s.beats), " beats while the dead server cannot be reported")
			}
			s.run(8 * time.Minute)
			if !s.opened("dies") || s.opened("slow") || len(s.beats) == 0 {
				t.Fatal("calm again: ", s.opened("dies"), s.opened("slow"), len(s.beats))
			}
		})
	}
}

func TestFR_HUB_14_ARY160_WhatHoldsTheBeatAndWhatDoesNot(t *testing.T) {
	for name, c := range map[string]struct {
		steps string
		held  bool
	}{
		"an update":                                   {"ck", false},
		"an update and a second one":                  {"ckk", false},
		"a third start in a row":                      {"ckkk", true},
		"one stall":                                   {"cs", false},
		"an update and a stall":                       {"cks", false},
		"a stall and an update":                       {"csk", false},
		"a clock set back":                            {"cj", false},
		"a clock set back while the hub was off":      {"cJk", false},
		"two updates, each after a calm":              {"ckckck", false},
		"a clock that is set back again and again":    {"cjjj", true},
		"two starts, then the clock back and a third": {"ckkJk", true},
		"stall, start, stall":                         {"csks", true},
		"calm between them starts the count anew":     {"cskcsk", false},
	} {
		t.Run(name, func(t *testing.T) {
			s := stallWorld(t)
			s.only("host_offline")
			s.host("a").up = true
			s.start()
			s.run(2 * time.Minute)
			for _, step := range c.steps {
				switch step {
				case 'c':
					s.run(10 * time.Minute)
				case 'k':
					s.clock.Advance(5 * time.Second)
					s.start()
				case 's':
					s.clock.Advance(40 * time.Second)
				case 'j', 'J':
					s.clock.Jump(-3 * time.Hour)
				}
				if step != 'c' && step != 'J' {
					s.beats = nil
					s.run(3 * time.Minute)
				}
			}
			if held := len(s.beats) == 0; held != c.held || held != (s.engine.Calming() > 0) {
				t.Fatalf("held %v, calm asked for %s, want held %v", held, s.engine.Calming(), c.held)
			}
			s.run(5 * time.Minute)
			if s.engine.Calming() != 0 || len(s.beats) == 0 {
				t.Fatal("still held after eight minutes without a stall or a start")
			}
		})
	}
}

func TestFR_HUB_14_ARY160_AnOlderOrUnreadableCountHoldsNothing(t *testing.T) {
	for _, value := range []string{"", "nonsense", "[1798867200,1798867260]", "null"} {
		s := stallWorld(t)
		s.host("a").up = true
		s.metric("INSERT INTO metrics_meta (key, value, updated_at) VALUES ('hub.starts', ?, 0)", value)
		s.start()
		s.run(time.Minute)
		if len(s.beats) == 0 {
			t.Errorf("%q holds the beat", value)
		}
	}
}

func TestFR_HUB_14_ARY160_ACountThatCouldNotBeStoredIsStoredLater(t *testing.T) {
	s := stallWorld(t)
	s.only("host_offline")
	s.host("a").up = true
	stored := func(want int) {
		t.Helper()
		var got int
		if err := s.db.Metrics.Reader.Do(t.Context(), func(tx *sqlitex.Tx) (err error) {
			got, err = storemetrics.Upsets(t.Context(), tx)
			return err
		}); err != nil || got != want {
			t.Fatalf("%d stored, want %d: %v", got, want, err)
		}
	}
	full := func(during func()) {
		s.metric("CREATE TRIGGER full BEFORE INSERT ON metrics_meta WHEN NEW.key = 'hub.starts' BEGIN SELECT RAISE(ABORT, 'database or disk is full'); END")
		during()
		s.metric("DROP TRIGGER full")
		s.run(time.Minute)
	}
	s.start()
	s.run(2 * time.Minute)
	full(func() { s.every(2*time.Minute, 40*time.Second, 1) })
	stored(2)
	full(func() { s.run(10 * time.Minute) })
	stored(0)
}
