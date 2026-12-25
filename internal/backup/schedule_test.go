package backup

import (
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"
)

func zone(t testing.TB, name string) *time.Location {
	t.Helper()
	l, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func (w *world) at(moment time.Time) {
	w.clock.Jump(moment.Sub(w.clock.Now()))
}

func (w *world) wake() {
	w.t.Helper()
	w.must(w.s.scheduled(context.Background()))
}

func (w *world) scheduled(l *time.Location) (out []string) {
	w.t.Helper()
	for _, r := range w.runs() {
		if r.Trigger == "scheduled" {
			out = append(out, time.Unix(r.StartedAt, 0).In(l).Format("01-02 15:04"))
		}
	}
	return out
}

func day(month time.Month, d, hour, minute int) time.Time {
	return time.Date(2027, month, d, hour, minute, 0, 0, time.UTC)
}

func TestFR_BACKUP_03_1_2_TheDailyTimeAndAHubThatWasNotThereThen(t *testing.T) {
	for name, c := range map[string]struct {
		wakes []time.Time
		want  []string
	}{
		"on the minute, once": {[]time.Time{day(1, 2, 2, 59), day(1, 2, 3, 0), day(1, 2, 3, 0).Add(5 * time.Second), day(1, 2, 3, 59), day(1, 2, 23, 0)},
			[]string{"01-01 03:00", "01-02 03:00"}},
		"off over 03:00, started at 09:00":          {[]time.Time{day(1, 2, 9, 0), day(1, 2, 9, 5)}, []string{"01-01 03:00", "01-02 09:00"}},
		"off for a week":                            {[]time.Time{day(1, 9, 9, 0), day(1, 9, 9, 5)}, []string{"01-01 03:00", "01-09 09:00"}},
		"late, a day after a late one":              {[]time.Time{day(1, 2, 9, 0), day(1, 3, 8, 59), day(1, 3, 9, 1)}, []string{"01-01 03:00", "01-02 09:00", "01-03 09:01"}},
		"on time, less than a day after a late one": {[]time.Time{day(1, 2, 9, 0), day(1, 3, 3, 0)}, []string{"01-01 03:00", "01-02 09:00", "01-03 03:00"}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.at(day(1, 1, 3, 0))
			w.wake()
			for _, moment := range c.wakes {
				w.at(moment)
				w.wake()
			}
			if got := w.scheduled(time.UTC); !slices.Equal(got, c.want) {
				t.Fatal(got)
			}
		})
	}
}

func TestFR_BACKUP_03_WhenNothingIsScheduled(t *testing.T) {
	for name, c := range map[string]struct {
		change string
		args   []any
		runs   int
	}{
		"switched off":                    {"UPDATE backup_settings SET enabled = 0", nil, 0},
		"not set up":                      {"UPDATE hub_settings SET setup_completed_at = NULL", nil, 0},
		"set up after today's time":       {"UPDATE hub_settings SET setup_completed_at = ?", []any{day(1, 2, 3, 30).Unix()}, 0},
		"set up before today's time":      {"UPDATE hub_settings SET setup_completed_at = ?", []any{day(1, 2, 2, 30).Unix()}, 1},
		"set up with a clock years ahead": {"UPDATE hub_settings SET setup_completed_at = ?", []any{day(1, 2, 3, 30).Add(1e4 * time.Hour).Unix()}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.exec(c.change, c.args...)
			w.at(day(1, 2, 4, 0))
			w.wake()
			if got := len(w.runs()); got != c.runs {
				t.Fatal(got)
			}
		})
	}
}

func TestFR_BACKUP_03_ALateStartWaitsWhenABackupIsLessThanADayOld(t *testing.T) {
	w := newWorld(t)
	w.at(day(1, 1, 20, 0))
	w.must(w.backup())
	for _, moment := range []time.Time{day(1, 2, 9, 0), day(1, 2, 19, 59)} {
		w.at(moment)
		w.wake()
		if got := w.scheduled(time.UTC); got != nil {
			t.Fatal(got)
		}
	}
	w.at(day(1, 2, 20, 1))
	w.wake()
	if got := w.scheduled(time.UTC); !slices.Equal(got, []string{"01-02 20:01"}) {
		t.Fatal(got)
	}
}

func TestFR_HUB_13_1_TheDailyBackupRunsOnceOnTheDayTheClocksChange(t *testing.T) {
	l := zone(t, "America/New_York")
	for name, c := range map[string]struct {
		at    string
		from  time.Time
		hours int
	}{
		"spring forward, a time that does not exist": {"02:30", time.Date(2027, 3, 12, 12, 0, 0, 0, l), 96},
		"fall back, a time that comes twice":         {"01:30", time.Date(2027, 11, 5, 12, 0, 0, 0, l), 96},
		"spring forward, the usual 03:00":            {"03:00", time.Date(2027, 3, 12, 12, 0, 0, 0, l), 96},
		"fall back, the usual 03:00":                 {"03:00", time.Date(2027, 11, 5, 12, 0, 0, 0, l), 96},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.exec("UPDATE hub_settings SET timezone = 'America/New_York'")
			w.exec("UPDATE backup_settings SET schedule_time = ?, keep_count = 90", c.at)
			w.at(c.from)
			w.must(w.backup())
			for range c.hours * 6 {
				w.clock.Advance(10 * time.Minute)
				w.wake()
			}
			days := map[string]int{}
			for _, ran := range w.scheduled(l) {
				days[ran[:5]]++
			}
			if len(days) != 4 {
				t.Fatal(w.scheduled(l))
			}
			for d, n := range days {
				if n != 1 {
					t.Fatal(d, w.scheduled(l))
				}
			}
		})
	}
}

func TestFR_BACKUP_03_AClockThatWasWrongStopsNothing(t *testing.T) {
	w := newWorld(t)
	w.at(day(1, 2, 3, 0))
	w.wake()
	w.at(day(1, 2, 3, 0).Add(365 * 24 * time.Hour))
	w.wake()
	for _, moment := range []time.Time{day(1, 2, 12, 0), day(1, 3, 3, 0), day(1, 4, 3, 0)} {
		w.at(moment)
		w.wake()
	}
	if got := w.scheduled(time.UTC); !slices.Equal(got, []string{"01-02 03:00", "01-02 03:00", "01-03 03:00", "01-04 03:00"}) {
		t.Fatal(got)
	}
	w.at(day(1, 4, 1, 0))
	w.wake()
	w.at(day(1, 4, 3, 0))
	w.wake()
	if got := len(w.scheduled(time.UTC)); got != 4 {
		t.Fatal("a clock set back two hours made a second backup of the day", w.scheduled(time.UTC))
	}
}

func TestFR_BACKUP_03_ABackupDatedInTheFutureDoesNotPutOffALateOne(t *testing.T) {
	w := newWorld(t)
	w.at(day(1, 2, 9, 0).Add(365 * 24 * time.Hour))
	w.must(w.backup())
	w.at(day(1, 2, 9, 0))
	w.wake()
	if got := w.scheduled(time.UTC); !slices.Equal(got, []string{"01-02 09:00"}) {
		t.Fatal(got)
	}
}

func TestFR_BACKUP_03_AFailedOrInterruptedRunIsMadeAgainThreeTimesAtMost(t *testing.T) {
	w := newWorld(t)
	w.exec("UPDATE backup_settings SET local_dir = '/nowhere/at/all'")
	w.at(day(1, 2, 3, 0))
	if err := w.s.scheduled(context.Background()); err == nil {
		t.Fatal("no error")
	}
	w.exec("UPDATE backup_settings SET local_dir = 'backups'")
	w.at(day(1, 2, 3, 10))
	w.wake()
	if len(w.runs()) != 2 || w.last().Status != "ok" {
		t.Fatal("the disk is back, the backup is not", w.runs())
	}
	for i := range 3 {
		w.at(day(1, 3, 3, i))
		run, err := w.s.begin(context.Background(), "scheduled", nil, nil)
		w.must(err)
		cancelled, cancel := context.WithCancel(context.Background())
		cancel()
		if err := w.s.finish(cancelled, run); err == nil {
			t.Fatal("no error")
		}
	}
	w.at(day(1, 3, 4, 0))
	w.wake()
	if len(w.runs()) != 5 {
		t.Fatal("a backup that was interrupted three times is tried again the same day", len(w.runs()))
	}
	w.at(day(1, 4, 3, 0))
	run, err := w.s.begin(context.Background(), "scheduled", nil, nil)
	w.must(err)
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	w.s.finish(cancelled, run)
	w.at(day(1, 4, 3, 10))
	w.wake()
	if w.last().Status != "ok" || len(w.runs()) != 7 {
		t.Fatal("an interrupted backup was not made again", w.last().Status, len(w.runs()))
	}
}

func TestFR_BACKUP_03_B1_05_ExactlyOneBackupADayThroughSleepRestartsAndClockJumps(t *testing.T) {
	for _, name := range []string{"UTC", "Europe/Berlin", "Australia/Lord_Howe"} {
		t.Run(name, func(t *testing.T) {
			seed := rand.Uint64()
			random := rand.New(rand.NewPCG(seed, 0))
			l := zone(t, name)
			w := newWorld(t)
			w.exec("UPDATE hub_settings SET timezone = ?", name)
			w.exec("UPDATE backup_settings SET keep_count = 2")
			w.at(time.Date(2027, 3, 20, 12, 0, 0, 0, l))
			w.wake()
			for w.clock.Now().Before(time.Date(2027, 4, 12, 0, 0, 0, 0, l)) {
				switch random.IntN(12) {
				case 0:
					w.clock.Advance(time.Duration(random.IntN(20)) * time.Hour)
					w.restart()
				case 1:
					w.clock.Jump(time.Duration(random.IntN(20)) * time.Hour)
				case 2:
					back := time.Duration(random.IntN(180)) * time.Minute
					w.clock.Jump(-back)
					w.wake()
					w.clock.Jump(back)
				default:
					w.clock.Advance(time.Duration(10+random.IntN(50)) * time.Minute)
				}
				w.wake()
				if age := w.clock.Now().Unix() - scalar[int64](w, "SELECT last_success_at FROM backup_settings"); age > 25*3600 {
					t.Fatalf("seed %d: awake at %v with a backup %d hours old: %v", seed, w.clock.Now().In(l), age/3600, w.scheduled(l))
				}
			}
			windows := map[string]int{}
			for _, r := range w.runs() {
				ran := time.Unix(r.StartedAt, 0).In(l)
				if ran.Hour() < 3 {
					ran = ran.AddDate(0, 0, -1)
				}
				windows[ran.Format("01-02")]++
			}
			for d, n := range windows {
				if n != 1 {
					t.Errorf("seed %d: %d backups for the day %s: %v", seed, n, d, w.scheduled(l))
				}
			}
			if got := fmt.Sprint(len(files(t, w.folder()))); got != "2" {
				t.Errorf("seed %d: %s archives for keep_count 2", seed, got)
			}
			w.laws()
		})
	}
}

func TestFR_BACKUP_03_AScheduleThatCannotBeReadIsNotTriedOnEveryTick(t *testing.T) {
	w := newWorld(t)
	w.exec("UPDATE backup_settings SET schedule_time = '29:59'")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); w.s.Run(ctx, w.clock) }()
	failures := func() int { return strings.Count(w.log.String(), "scheduled backup failed") }
	for passed := time.Duration(0); passed < 25*time.Minute; passed += tick {
		w.clock.Advance(tick)
		time.Sleep(2 * time.Millisecond)
	}
	cancel()
	<-done
	if got := failures(); got < 1 || got > 3 {
		t.Fatal(got, "failures in 25 minutes")
	}
}
