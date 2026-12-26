package alert

import (
	"context"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/proto"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func (w *world) history(h *simHost, mount string, minutes int, pct func(ago float64) float64) {
	w.t.Helper()
	w.fitting = true
	if mount != "/var" {
		h.extra[mount] = pct(0)
	}
	if err := w.db.Metrics.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
		for i := minutes; i > 0; i-- {
			used := int64(pct(float64(i)/60) * 100)
			if err := storemetrics.InsertDisks(context.Background(), tx, h.id, w.clock.Now().Unix()-int64(i)*60,
				[]proto.Disk{{Mount: mount, TotalBytes: 10000, UsedBytes: &used}}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) heard(h *simHost) { w.engine.Poke(h.id, w.reading(h)) }

func (w *world) filling(name string, pct, perHour float64) *simHost {
	w.t.Helper()
	h := w.host(name)
	h.up, h.disk = true, pct
	w.history(h, "/var", 360, func(ago float64) float64 { return pct - perHour*ago })
	return h
}

func (w *world) follow(h *simHost, long time.Duration, pct func(minute int) float64) {
	w.t.Helper()
	for i := range int(long / time.Minute) {
		h.disk = pct(i + 1)
		w.wait(time.Minute)
	}
}

func (w *world) grow(h *simHost, long time.Duration, perHour float64) {
	w.t.Helper()
	from := h.disk
	w.follow(h, long, func(m int) float64 { return min(from+perHour*float64(m)/60, 100) })
}

func (w *world) later(h *simHost, pct func(ago float64) float64) {
	w.t.Helper()
	w.metric("DELETE FROM host_disks_1m WHERE host_id = ?", h.id)
	w.history(h, "/var", 360, pct)
	h.disk = pct(0)
	w.wait(10 * time.Minute)
}

const forecastIncidents = "SELECT status FROM incidents WHERE rule_kind = 'disk_forecast' ORDER BY opened_at, id"

func (w *world) noData() bool {
	_, noData := w.engine.Condition(w.rule("disk_will_fill"))
	return noData
}

func TestFR_ALERT_05_L8_8_ADiskThatWillFillOpensOneIncidentThatNamesTheMount(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.only("disk_will_fill")
	h := w.filling("web", 76, 6)
	w.grow(h, 4*time.Minute, 6)
	w.want(forecastIncidents)
	w.grow(h, 4*time.Minute, 6)
	w.want(forecastIncidents, "open")
	w.want(`SELECT title || ' | ' || lede || ' | ' || metric_key || ' | ' || metric_label || ' | ' || note || ' | ' || coalesce(threshold, 'none') || ' | ' || severity
		FROM incidents`, "web disk is filling up | /var on web is 76.6% used, and will be full in about 4 hours at the current rate. | disk | Fullest disk used % | Mount: /var | none | crit")
	if v := number(t, w.column("SELECT observed_value FROM incidents")[0]); v < 76 || v > 77 {
		t.Error("observed", v)
	}
	w.grow(h, 30*time.Minute, 6)
	w.want(forecastIncidents, "open")
}

func TestFR_METRIC_08_L8_3_OnlyAboveSeventyPercent(t *testing.T) {
	t.Parallel()
	for pct, opened := range map[float64][]string{69: nil, 70: nil, 71: {"open"}} {
		w := newWorld(t)
		w.only("disk_will_fill")
		w.filling("a", pct, (100-pct)/3)
		w.wait(9 * time.Minute)
		if got := w.column(forecastIncidents); !slices.Equal(got, opened) {
			t.Error(pct, "percent:", got, "want", opened)
		}
	}
}

func TestFR_ALERT_04_L8_4_ItRecoversWhenTheSpaceComesBackOrGrowthStopsAndDoesNotFlicker(t *testing.T) {
	t.Parallel()
	open := func() (*world, *simHost) {
		w := newWorld(t)
		w.only("disk_will_fill")
		h := w.filling("a", 80, 6)
		w.grow(h, 8*time.Minute, 6)
		w.want(forecastIncidents, "open")
		return w, h
	}
	t.Run("files removed to below the floor", func(t *testing.T) {
		w, h := open()
		h.disk = 40
		w.wait(4 * time.Minute)
		w.want(forecastIncidents, "open")
		w.wait(3 * time.Minute)
		w.want("SELECT status || ' ' || resolve_reason FROM incidents", "resolved recovered")
		w.wait(30 * time.Minute)
		w.want(forecastIncidents, "resolved")
	})
	t.Run("a short dip is not a recovery, whatever for_seconds is", func(t *testing.T) {
		for _, held := range []int{0, 300} {
			w := newWorld(t)
			w.only("disk_will_fill")
			w.exec("UPDATE alert_rules SET for_seconds = ?", held)
			h := w.filling("a", 74, 8)
			w.grow(h, 7*time.Minute, 8)
			w.want(forecastIncidents, "open")
			at := h.disk
			for range 4 {
				h.disk = 40
				w.wait(3 * time.Minute)
				h.disk = at
				w.wait(10 * time.Minute)
			}
			w.want("SELECT count(*) FROM incident_events WHERE type IN ('opened', 'recovered')", "1")
		}
	})
	t.Run("usage has to fall five points below the floor", func(t *testing.T) {
		w := newWorld(t)
		w.only("disk_will_fill")
		h := w.filling("a", 71, 8)
		w.grow(h, 7*time.Minute, 8)
		w.want(forecastIncidents, "open")
		for _, near := range []float64{69.8, 65} {
			h.disk = near
			w.wait(8 * time.Minute)
			w.want(forecastIncidents, "open")
		}
		h.disk = 64.9
		w.wait(8 * time.Minute)
		w.want(forecastIncidents, "resolved")
	})
	t.Run("files removed but still above the floor", func(t *testing.T) {
		w, h := open()
		h.disk = 71
		w.wait(30 * time.Minute)
		w.want(forecastIncidents, "resolved")
		w.wait(2 * time.Hour)
		w.want(forecastIncidents, "resolved")
	})
	t.Run("growth slows to between four and eight hours", func(t *testing.T) {
		w, h := open()
		w.grow(h, 30*time.Minute, 2.8)
		w.want(forecastIncidents, "open")
		w.grow(h, 90*time.Minute, 1.8)
		w.want(forecastIncidents, "open")
		w.want("SELECT count(*) FROM incident_events WHERE type IN ('opened', 'recovered')", "1")
	})
	t.Run("growth stops", func(t *testing.T) {
		w, h := open()
		at := h.disk
		w.later(h, func(float64) float64 { return at })
		w.want(forecastIncidents, "resolved")
		w.want("SELECT count(*) FROM incident_events WHERE type IN ('opened', 'recovered')", "2")
	})
}

func TestFR_ALERT_04_L8_4_AFullDiskThatStopsGrowingDoesNotRecover(t *testing.T) {
	t.Parallel()
	for name, disk := range map[string]struct {
		reserved float64
		noFree   bool
		full     float64
	}{
		"ext4 with five percent reserved": {5, false, 95},
		"xfs":                             {0, false, 100},
		"an agent that sends no free":     {0, true, 100},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.only("disk_will_fill")
			h := w.filling("a", disk.full-15, 6)
			h.reserved, h.noFree = disk.reserved, disk.noFree
			w.grow(h, 8*time.Minute, 6)
			w.want(forecastIncidents, "open")
			w.later(h, func(ago float64) float64 { return min(disk.full-6*(ago-4), disk.full) })
			w.want(forecastIncidents, "open")
			w.later(h, func(float64) float64 { return disk.full })
			w.want(forecastIncidents, "open")
			w.want("SELECT count(*) FROM incident_events WHERE type IN ('opened', 'recovered')", "1")
		})
	}
}

func TestFR_METRIC_08_L8_TheDiskIsFullWhenNothingIsLeftToWriteNotAtItsSize(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		reserved float64
		noFree   bool
		when     string
	}{
		"ext4 with five percent reserved": {5, false, "about 2 hours"},
		"xfs":                             {0, false, "about 3 hours"},
		"an agent that sends no free":     {5, true, "about 3 hours"},
	} {
		w := newWorld(t)
		w.only("disk_will_fill")
		h := w.filling("a", 82, 6)
		h.reserved, h.noFree = c.reserved, c.noFree
		w.wait(7 * time.Minute)
		if got := w.column("SELECT lede FROM incidents"); !slices.Equal(got, []string{"/var on a is 82% used, and will be full in " + c.when + " at the current rate."}) {
			t.Error(name, got)
		}
		left := w.engine.FullIn(h.id, "/var")
		want := (100 - 82 - h.reserved*boolean(!c.noFree)) / 6 * 3600
		if left == nil || math.Abs(float64(*left)-want) > 600 {
			t.Error(name, "full in", left, "want", want)
		}
	}
}

func boolean(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

func TestFR_ALERT_05_L8_8_ADiskAlreadyFullIsReportedAsFull(t *testing.T) {
	t.Parallel()
	full := func(pct string) []string {
		return []string{"a disk full | /var on a has almost no space left (" + pct + " used). | Mount: /var"}
	}
	for name, c := range map[string]struct {
		pct, reserved float64
		noFree        bool
		want          []string
	}{
		"ext4 at its reserve":               {95, 5, false, full("95%")},
		"ext4 with just over one percent":   {93.9, 5, false, nil},
		"ext4 with just under one percent":  {94.1, 5, false, full("94.1%")},
		"xfs just over one percent":         {98.9, 0, false, nil},
		"xfs one percent":                   {99, 0, false, full("99%")},
		"no free just below 99":             {98.9, 0, true, nil},
		"no free at 99":                     {99, 0, true, full("99%")},
		"no free on a full ext4 looks used": {95, 5, true, nil},
		"an empty volume with no room":      {0, 100, false, nil},
	} {
		w := newWorld(t)
		w.only("disk_will_fill")
		h := w.filling("a", c.pct, 0)
		h.reserved, h.noFree = c.reserved, c.noFree
		w.wait(7 * time.Minute)
		if got := w.column("SELECT title || ' | ' || lede || ' | ' || note FROM incidents"); !slices.Equal(got, c.want) {
			t.Error(name, got)
		}
		if left := w.engine.FullIn(h.id, "/var"); (left != nil) != (c.want != nil) || left != nil && *left != 0 {
			t.Error(name, "the card is told", left)
		}
	}
}

func TestFR_ALERT_05_L8_APushWithoutValuesKeepsTheLastRoomAndAnOldOneIsDropped(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.only("disk_will_fill")
	h := w.filling("a", 80, 6)
	h.reserved = 5
	w.wait(90 * time.Second)
	near := func(want int64) {
		t.Helper()
		if left := w.engine.FullIn(h.id, "/var"); left == nil || math.Abs(float64(*left-want)) > 600 {
			t.Error("full in", left, "want", want)
		}
	}
	near(9000)
	h.up = false
	w.engine.Poke(h.id, nil)
	near(9000)
	w.wait(11 * time.Minute)
	w.metric("DELETE FROM host_disks_1m")
	w.history(h, "/var", 360, func(ago float64) float64 { return 80 - 6*ago })
	w.forecast()
	near(12000)
}

func TestFR_METRIC_08_L8_7_ALineThatIsNotTrustedOrNeverFillsIsNotShown(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.only("disk_will_fill")
	h := w.host("a")
	h.up, h.disk = true, 80
	w.history(h, "/burst", 360, func(ago float64) float64 {
		if ago > 1 {
			return 50
		}
		return 80
	})
	w.history(h, "/stopped", 360, func(ago float64) float64 { return 62 - 4*max(ago-3, 0) })
	w.history(h, "/var", 360, func(ago float64) float64 { return 80 - 6*ago })
	w.wait(90 * time.Second)
	for mount, shown := range map[string]bool{"/burst": false, "/stopped": false, "/var": true} {
		if got := w.engine.FullIn(h.id, mount); (got != nil) != shown {
			t.Error(mount, got)
		}
	}
}

func TestFR_METRIC_08_L8_1_SawtoothBackupAndBurstNeverOpenAnIncident(t *testing.T) {
	t.Parallel()
	rotated := func(every int) func(int) float64 {
		return func(m int) float64 { return 72 + 26*float64((m%every+every)%every)/float64(every) }
	}
	once := func(start, long int) func(int) float64 {
		return func(m int) float64 { return 72 + 26*min(float64(max(m-start, 0))/float64(long), 1) }
	}
	for name, pct := range map[string]func(minute int) float64{
		"a log rotated every hour":      rotated(60),
		"a log rotated every two hours": rotated(120),
		"a backup removed after it was written": func(m int) float64 {
			if at := (m%300 + 300) % 300; m > 0 && at < 35 {
				return once(0, 30)(at)
			}
			return 72
		},
		"a burst and then nothing": once(60, 30),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.only("disk_will_fill")
			h := w.host("a")
			h.up, h.disk = true, pct(0)
			w.history(h, "/var", 360, func(ago float64) float64 { return pct(-int(ago * 60)) })
			w.follow(h, 150*time.Minute, pct)
			w.want("SELECT title FROM incidents")
		})
	}
}

func TestFR_METRIC_08_L8_1_GrowthFromAQuietDiskOpensBeforeItIsFull(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.only("disk_will_fill")
	h := w.host("a")
	h.up, h.disk = true, 70
	w.history(h, "/var", 360, func(ago float64) float64 { return 50 + 10*max(2-ago, 0) })
	for range 180 {
		w.grow(h, time.Minute, 10)
		if len(w.column(forecastIncidents)) > 0 {
			break
		}
	}
	w.want(forecastIncidents, "open")
	if h.disk > 85 {
		t.Errorf("opened at %.1f%%, later than 85%%", h.disk)
	}
	t.Logf("10%%/h from a quiet disk at 50%%: opened at %.1f%%", h.disk)
}

func TestFR_ALERT_05_L8_2_FewerThanSixtyPointsIsNoDataAndNotFiring(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.only("disk_will_fill")
	h := w.host("a")
	h.up, h.disk, w.fitting = true, 72, true
	w.grow(h, 58*time.Minute, 8)
	w.want(forecastIncidents)
	if !w.noData() || w.engine.FullIn(h.id, "/var") != nil {
		t.Error("59 points is not no data")
	}
	w.grow(h, 3*time.Minute, 8)
	if w.noData() {
		t.Error("61 points is still no data")
	}
	w.grow(h, 6*time.Minute, 8)
	w.want(forecastIncidents, "open")
}

func TestFR_ALERT_05_L8_2_AnAgentClockThatWentBackGivesNoDataNotANumber(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.only("disk_will_fill")
	h := w.filling("a", 80, 6)
	w.grow(h, 8*time.Minute, 6)
	w.want(forecastIncidents, "open")
	h.behind, h.disk = 3*time.Hour, 30
	w.wait(30 * time.Minute)
	w.want(forecastIncidents, "open")
	if !w.noData() || w.engine.FullIn(h.id, "/var") != nil {
		t.Error("points that stopped arriving are still a forecast", w.noData(), w.engine.FullIn(h.id, "/var"))
	}
}

func TestFR_ALERT_05_L8_NoDataNeitherOpensNorRecovers(t *testing.T) {
	t.Parallel()
	open := func() (*world, *simHost) {
		w := newWorld(t)
		w.only("disk_will_fill")
		h := w.filling("a", 80, 6)
		w.grow(h, 8*time.Minute, 6)
		w.want(forecastIncidents, "open")
		return w, h
	}
	t.Run("the host stops reporting", func(t *testing.T) {
		w, h := open()
		h.up = false
		w.wait(time.Minute)
		w.later(h, func(float64) float64 { return 30 })
		w.wait(20 * time.Minute)
		w.want(forecastIncidents, "open")
		if !w.noData() {
			t.Error("not no data")
		}
	})
	t.Run("the forecast job stops", func(t *testing.T) {
		w, h := open()
		w.nextFit = 1 << 62
		w.wait(2 * time.Minute)
		if w.noData() {
			t.Error("a forecast of two minutes ago is already dropped")
		}
		w.wait(2 * time.Minute)
		h.disk = 30
		w.wait(10 * time.Minute)
		w.want(forecastIncidents, "open")
		if !w.noData() {
			t.Error("a stale forecast is still judged")
		}
	})
	for name, jump := range map[string]time.Duration{"the hub clock jumps ahead": 9 * time.Hour, "the hub clock jumps back": -9 * time.Hour} {
		t.Run(name, func(t *testing.T) {
			w, h := open()
			h.up = false
			w.clock.Jump(jump)
			w.wait(10 * time.Minute)
			w.want(forecastIncidents, "open")
			h.up, h.due = true, w.clock.Elapsed()
			w.wait(10 * time.Minute)
			w.want(forecastIncidents, "open")
			w.clock.Jump(-jump)
			w.wait(10 * time.Minute)
			w.want("SELECT count(*) FROM incident_events WHERE type = 'opened'", "1")
		})
	}
	t.Run("the hub restarts", func(t *testing.T) {
		w, h := open()
		w.restart()
		w.evaluate(true)
		if !w.noData() {
			t.Error("a new engine has a forecast it never made")
		}
		w.grow(h, 20*time.Minute, 6)
		w.want(forecastIncidents, "open")
		w.want("SELECT count(*) FROM incident_events WHERE type IN ('opened', 'recovered')", "1")
	})
}

func TestFR_ALERT_05_L8_TheForecastStartsAgainAfterTheClockMoved(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.only("disk_will_fill")
	h := w.filling("a", 80, 6)
	w.wait(90 * time.Second)
	if w.engine.FullIn(h.id, "/var") == nil {
		t.Fatal("no forecast")
	}
	w.clock.Jump(time.Hour)
	w.evaluate(true)
	if got := w.engine.FullIn(h.id, "/var"); got != nil {
		t.Error("a forecast made before the jump is still shown", *got)
	}
}

func TestFR_ALERT_03_L8_TheRuleSettingsAreTheOnesJudged(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.only()
	id := w.newRule("disk_forecast", "today", `{"horizon_seconds":36000,"min_used_pct":40,"clear_horizon_seconds":72000}`, 0)
	h := w.filling("a", 50, 6)
	other := w.filling("b", 30, 8)
	w.grow(h, 2*time.Minute, 6)
	w.grow(other, 0, 0)
	w.want("SELECT host_name || ' ' || urgency FROM incidents WHERE rule_id = '"+id+"'", "a today")
}

func TestFR_METRIC_08_L8_TheMountThatFillsFirstIsTheOneNamed(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.only("disk_will_fill")
	h := w.host("a")
	h.up = true
	w.history(h, "/", 360, func(ago float64) float64 { return 75 - 1*ago })
	w.history(h, "/data", 360, func(ago float64) float64 { return 90 - 9*ago })
	w.history(h, "/srv", 360, func(ago float64) float64 { return 80 - 6*ago })
	w.wait(6 * time.Minute)
	w.want("SELECT note FROM incidents", "Mount: /data")

	full := newWorld(t)
	full.only("disk_will_fill")
	b := full.host("b")
	b.up = true
	full.history(b, "/data", 360, func(ago float64) float64 { return 90 - 9*ago })
	full.history(b, "/srv", 360, func(float64) float64 { return 99.5 })
	full.wait(6 * time.Minute)
	full.want("SELECT note FROM incidents", "Mount: /srv")
}

func TestFR_ALERT_04_L8_4_ADiskThatHoversAroundFullIsOneIncident(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.only("disk_will_fill")
	h := w.filling("a", 98.5, 0)
	w.follow(h, 100*time.Minute, func(m int) float64 { return 98.85 + 0.35*math.Sin(float64(m)/40*2*math.Pi) })
	w.want("SELECT count(*) FROM incidents", "1")
	w.follow(h, 10*time.Minute, func(int) float64 { return 90 })
	w.want(forecastIncidents, "resolved")
}

func TestFR_ALERT_05_L8_8_TheTimeLeftFollowsTheLastHourWhenGrowthIsNew(t *testing.T) {
	t.Parallel()
	for perHour, started := range map[float64]float64{10: 2.9, 20: 1.6, 40: 0.9} {
		w := newWorld(t)
		w.only("disk_will_fill")
		h := w.host("a")
		h.up, h.disk = true, 50+perHour*started
		w.history(h, "/var", 360, func(ago float64) float64 { return 50 + perHour*max(started-ago, 0) })
		for len(w.column(forecastIncidents)) == 0 && h.disk < 100 {
			w.grow(h, time.Minute, perHour)
		}
		left, want := w.engine.FullIn(h.id, "/var"), (100-h.disk)/perHour*3600
		if left == nil {
			t.Fatalf("%.0f%% per hour at %.1f%%: no forecast", perHour, h.disk)
		}
		if math.Abs(float64(*left)-want) > 120 {
			t.Errorf("%.0f%% per hour at %.1f%%: full in %d s, want %.0f", perHour, h.disk, *left, want)
		}
		said := "full in " + roughly(time.Duration(want)*time.Second) + " "
		if lede := w.column("SELECT lede FROM incidents"); len(lede) != 1 || !strings.Contains(lede[0], said) {
			t.Errorf("%.0f%% per hour: %q does not say %q", perHour, lede, said)
		}
	}
}

func TestFR_METRIC_08_L8_1_ACopyThatFinishedDoesNotOpenAnIncident(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.only("disk_will_fill")
	h := w.host("a")
	h.up, h.disk = true, 80
	w.history(h, "/var", 360, func(ago float64) float64 { return 60 + 30*max(40.0/60-ago, 0) })
	w.follow(h, 75*time.Minute, func(m int) float64 { return min(80+float64(m)/2, 85) })
	w.want(forecastIncidents)
}

func TestFR_ALERT_04_L8_AMountThatStopsReportingIsNotARecovery(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.only("disk_will_fill")
	h := w.filling("a", 30, 0)
	w.history(h, "/data", 360, func(ago float64) float64 { return 92 - 6*ago })
	w.wait(7 * time.Minute)
	w.want("SELECT status || ' ' || note FROM incidents", "open Mount: /data")
	delete(h.extra, "/data")
	w.wait(20 * time.Minute)
	w.want(forecastIncidents, "open")
	if !w.noData() || w.engine.FullIn(h.id, "/data") != nil {
		t.Error("a mount without readings is judged", w.noData())
	}
	w.metric("DELETE FROM host_disks_1m WHERE mount = '/data'")
	w.wait(20 * time.Minute)
	w.want(forecastIncidents, "open")
	w.restart()
	w.wait(20 * time.Minute)
	w.want(forecastIncidents, "open")
	if !w.noData() {
		t.Error("a mount that is gone is judged again")
	}
	w.resolve("disk_will_fill", "a")
	w.wait(8 * time.Minute)
	w.history(h, "/srv", 360, func(ago float64) float64 { return 92 - 6*ago })
	w.wait(8 * time.Minute)
	w.want("SELECT status || ' ' || note FROM incidents ORDER BY rowid", "resolved Mount: /data", "open Mount: /srv")
}

func TestFR_ALERT_05_L8_8_ANewHostWithAFullDiskIsReportedBeforeItHasSixtyPoints(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		pct, reserved float64
		noFree        bool
		want          []string
	}{
		"ext4 at its reserve":   {95, 5, false, []string{"a disk full"}},
		"an agent with no free": {99.5, 0, true, []string{"a disk full"}},
		"nearly full":           {98.5, 0, false, nil},
		"quiet and half empty":  {20, 0, false, nil},
	} {
		w := newWorld(t)
		w.only("disk_will_fill")
		h := w.host("a")
		h.up, h.disk, h.reserved, h.noFree, w.fitting = true, c.pct, c.reserved, c.noFree, true
		w.wait(8 * time.Minute)
		if got := w.column("SELECT title FROM incidents"); !slices.Equal(got, c.want) {
			t.Error(name, got)
		}
		if c.want == nil && !w.noData() {
			t.Error(name, "eight points are a forecast")
		}
	}
}

func TestFR_METRIC_08_L8_2_PointsOfAnAgentAFewMinutesAheadCount(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.only("disk_will_fill")
	h := w.host("a")
	for i := range 60 {
		used := int64(5000 + i*10)
		w.metric("INSERT INTO host_disks_1m (host_id, mount, ts, used_bytes, total_bytes) VALUES (?, '/var', ?, ?, 10000)",
			h.id, w.clock.Now().Unix()+int64(i-54)*60, used)
	}
	h.disk = 55.9
	w.heard(h)
	w.forecast()
	if w.engine.FullIn(h.id, "/var") == nil {
		t.Error("six of sixty points are ahead of the hub clock and were dropped")
	}
}

func TestFR_ALERT_05_L8_AForecastThatCannotBeReadKeepsTheLastOne(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.only("disk_will_fill")
	h := w.filling("a", 80, 6)
	w.heard(h)
	w.forecast()
	w.metric("ALTER TABLE host_disks_1m RENAME TO elsewhere")
	if err := w.engine.Forecast(context.Background()); err == nil {
		t.Fatal("no error")
	}
	if w.engine.FullIn(h.id, "/var") == nil {
		t.Error("one failed read drops the forecast")
	}
}

func TestFR_ALERT_05_L8_NothingIsKeptAboutADeletedHostAndReadersGetTheirOwnCopy(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.only("disk_will_fill")
	h := w.filling("a", 80, 6)
	w.wait(90 * time.Second)
	read := w.engine.fills(h.id)
	read[0].Mount = "changed"
	if got := w.engine.fills(h.id)[0].Mount; got != "/var" {
		t.Error("a reader changed the stored forecast to", got)
	}
	w.deleteHost("a")
	w.forecast()
	w.engine.mu.Lock()
	defer w.engine.mu.Unlock()
	if len(w.engine.spaces) != 0 || len(w.engine.forecasts) != 0 {
		t.Error("kept after the host was deleted", len(w.engine.spaces), len(w.engine.forecasts))
	}
}

func TestFR_METRIC_08_L8_7_TheTimeSaidIsNeverLongerThanTheLineNorTakenFromAQuietHour(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.only("disk_will_fill")
	h := w.host("a")
	h.up, h.disk = true, 80
	w.history(h, "/var", 360, func(ago float64) float64 { return 80 - 8*max(ago-1, 0) - 4*min(ago, 1) })
	w.history(h, "/slow", 360, func(ago float64) float64 { return 80 - 0.5*max(ago-1, 0) - 1.5*min(ago, 1) })
	w.heard(h)
	w.forecast()
	if left := w.engine.FullIn(h.id, "/var"); left == nil || *left > 3*3600 {
		t.Error("growth that slows is told the longer time of its last hour", left)
	}
	if left := w.engine.FullIn(h.id, "/slow"); left == nil || *left < 20*3600 {
		t.Error("a disk that is a day from full is told the pace of one hour", left)
	}
}

func TestFR_METRIC_08_L8_7_ADiskThatFillsWithinASecondIsNotCalledFull(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.only("disk_will_fill")
	h := w.host("a")
	const step = int64(200) << 30
	for i := range int64(120) {
		w.metric("INSERT INTO host_disks_1m (host_id, mount, ts, used_bytes, total_bytes) VALUES (?, '/var', ?, ?, ?)",
			h.id, w.clock.Now().Unix()-(119-i)*60, (i+1)*step, 120*step+2<<30)
	}
	used := 120 * step
	w.engine.Poke(h.id, &proto.Sample{TS: w.clock.Now(), Disks: []proto.Disk{{Mount: "/var", TotalBytes: used + 2<<30, UsedBytes: &used}}})
	w.forecast()
	if left := w.engine.FullIn(h.id, "/var"); left == nil || *left != 1 {
		t.Error("two gigabytes left is told as", left)
	}
}

func TestFR_ALERT_05_L8_AnUnreadableMountThatWasWorryingMakesTheRuleSayNoData(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.only("disk_will_fill")
	h := w.filling("a", 30, 0)
	w.history(h, "/data", 360, func(ago float64) float64 { return 80 - 3*ago })
	w.wait(90 * time.Second)
	if w.noData() {
		t.Error("readable mounts are no data")
	}
	delete(h.extra, "/data")
	w.wait(20 * time.Minute)
	if !w.noData() {
		t.Error("an unreadable mount that would be full in seven hours is not missed")
	}
	w.want(forecastIncidents)
}

func TestFR_ALERT_04_L8_AnUnreadableMountKeepsItsIncidentWhateverItsLastLineSaid(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.only("disk_will_fill")
	h := w.filling("a", 30, 0)
	w.history(h, "/data", 360, func(ago float64) float64 { return 92 - 6*ago })
	w.wait(7 * time.Minute)
	w.want(forecastIncidents, "open")
	w.metric("DELETE FROM host_disks_1m WHERE mount = '/data'")
	w.history(h, "/data", 360, func(float64) float64 { return 40 })
	delete(h.extra, "/data")
	w.metric("DELETE FROM host_disks_1m WHERE mount = '/data' AND ts > ?", w.clock.Now().Add(-15*time.Minute).Unix())
	w.wait(8 * time.Minute)
	w.want(forecastIncidents, "open")
	w.history(h, "/srv", 360, func(ago float64) float64 { return 92 - 6*ago })
	w.wait(2 * time.Minute)
	if w.noData() {
		t.Error("another mount that is filling is judged while the named one is unreadable")
	}
}

func TestFR_METRIC_08_L8_7_AFullMountThatCannotBeReadIsNotOnTheCard(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.only("disk_will_fill")
	h := w.filling("a", 30, 0)
	w.history(h, "/data", 360, func(float64) float64 { return 100 })
	w.wait(90 * time.Second)
	delete(h.extra, "/data")
	w.metric("DELETE FROM host_disks_1m WHERE mount = '/data' AND ts > ?", w.clock.Now().Add(-15*time.Minute).Unix())
	w.wait(90 * time.Second)
	if left := w.engine.FullIn(h.id, "/data"); left != nil {
		t.Error("a mount nobody can read is told as", *left)
	}
}

func TestFR_ALERT_04_L8_AFullDiskWithSpaceKeptForRootThatCannotBeReadIsStillFull(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.only("disk_will_fill")
	h := w.filling("a", 95, 0)
	h.reserved = 5
	w.history(h, "/home", 360, func(float64) float64 { return 30 })
	w.wait(7 * time.Minute)
	w.want(forecastIncidents, "open")
	h.hung = true
	w.wait(30 * time.Minute)
	w.want(forecastIncidents, "open")
	h.hung, h.disk = false, 40
	w.wait(4 * time.Minute)
	h.hung = true
	w.wait(5 * time.Minute)
	w.want(forecastIncidents, "open")
	h.hung = false
	w.wait(8 * time.Minute)
	w.want(forecastIncidents, "resolved")
	w.metric("DELETE FROM host_disks_1m")
	h.hung = true
	w.wait(2 * time.Minute)
	if left := w.engine.spaces[h.id].mounts; len(left) != 0 {
		t.Error("a mount that is no longer in any forecast is kept", left)
	}
}

func TestFR_ALERT_05_L8_AMountRemovedBeforeTheAlertIsDueOpensNothing(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ pct, perHour, reserved float64 }{
		"filling": {80, 6, 0}, "full": {100, 0, 0}, "full with space kept for root": {95, 0, 5},
	} {
		w := newWorld(t)
		w.only("disk_will_fill")
		h := w.filling("a", c.pct, c.perHour)
		h.reserved = c.reserved
		w.history(h, "/home", 360, func(float64) float64 { return 30 })
		w.wait(4 * time.Minute)
		h.hung = true
		w.wait(15 * time.Minute)
		if got := w.column(forecastIncidents); len(got) != 0 {
			t.Error(name, got)
		}
	}
}

func TestFR_ALERT_04_L8_AFullDiskThatIsGoneAfterTheHubRestartsDoesNotRecover(t *testing.T) {
	t.Parallel()
	for name, disk := range map[string]struct {
		full, reserved float64
		noFree         bool
	}{
		"ext4 with five percent reserved": {95, 5, false},
		"an agent that sends no free":     {100, 0, true},
	} {
		for _, after := range []time.Duration{time.Minute, 4 * time.Minute} {
			w := newWorld(t)
			w.only("disk_will_fill")
			h := w.filling("a", 30, 0)
			h.reserved, h.noFree = disk.reserved, disk.noFree
			w.history(h, "/data", 360, func(float64) float64 { return disk.full })
			w.wait(7 * time.Minute)
			w.want("SELECT status || ' ' || note FROM incidents", "open Mount: /data")
			delete(h.extra, "/data")
			w.wait(after)
			w.restart()
			w.wait(30 * time.Minute)
			if got := w.column("SELECT status || ' ' || coalesce(resolve_reason, '') FROM incidents"); !slices.Equal(got, []string{"open "}) {
				t.Error(name, "restarted", after, got)
			}
			w.metric("DELETE FROM host_disks_1m WHERE mount = '/data'")
			w.history(h, "/data", 360, func(float64) float64 { return 40 })
			w.wait(8 * time.Minute)
			if got := w.column("SELECT status FROM incidents"); !slices.Equal(got, []string{"resolved"}) {
				t.Error(name, "back and cleaned", got)
			}
		}
	}
}

func TestFR_ALERT_04_L8_AnotherFullDiskThatIsGoneAfterTheHubRestartsStillHoldsTheAlert(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.only("disk_will_fill")
	h := w.filling("a", 30, 0)
	h.reserved = 5
	w.history(h, "/data", 360, func(float64) float64 { return 95 })
	w.history(h, "/srv", 360, func(float64) float64 { return 95 })
	w.wait(7 * time.Minute)
	w.want("SELECT status || ' ' || note FROM incidents", "open Mount: /data")
	delete(h.extra, "/srv")
	w.restart()
	w.metric("DELETE FROM host_disks_1m WHERE mount = '/data'")
	w.history(h, "/data", 360, func(float64) float64 { return 40 })
	w.wait(30 * time.Minute)
	w.want(forecastIncidents, "open")
	if !w.noData() {
		t.Error("a mount not heard of since the restart is judged")
	}
}

func TestFR_ALERT_04_L8_AnotherFullDiskThatIsGoneKeepsTheRoomItLastReported(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.only("disk_will_fill")
	h := w.filling("a", 30, 0)
	h.reserved = 5
	w.history(h, "/data", 360, func(float64) float64 { return 95 })
	w.history(h, "/srv", 360, func(float64) float64 { return 95 })
	w.wait(7 * time.Minute)
	w.want("SELECT status || ' ' || note FROM incidents", "open Mount: /data")
	delete(h.extra, "/srv")
	w.wait(2 * time.Minute)
	w.metric("DELETE FROM host_disks_1m WHERE mount = '/data'")
	w.history(h, "/data", 360, func(float64) float64 { return 40 })
	w.wait(30 * time.Minute)
	w.want(forecastIncidents, "open")
	if !w.noData() {
		t.Error("a full disk that is gone is judged safe")
	}
}

func TestFR_ALERT_04_L8_ADiskThatIsGoneWithRoomToSpareDoesNotHoldTheAlert(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.only("disk_will_fill")
	h := w.filling("a", 30, 0)
	w.history(h, "/data", 360, func(float64) float64 { return 100 })
	w.history(h, "/srv", 360, func(float64) float64 { return 80 })
	w.wait(7 * time.Minute)
	w.want("SELECT status || ' ' || note FROM incidents", "open Mount: /data")
	delete(h.extra, "/srv")
	w.wait(2 * time.Minute)
	w.metric("DELETE FROM host_disks_1m WHERE mount = '/data'")
	w.history(h, "/data", 360, func(float64) float64 { return 40 })
	w.wait(8 * time.Minute)
	w.want(forecastIncidents, "resolved")
}

func (w *world) smallMountGoneBeforeARestart() *simHost {
	w.t.Helper()
	w.only("disk_will_fill")
	h := w.filling("a", 30, 0)
	w.history(h, "/data", 360, func(float64) float64 { return 100 })
	w.wait(8 * time.Minute)
	w.want("SELECT status || ' ' || note FROM incidents", "open Mount: /data")
	w.history(h, "/usb", 360, func(float64) float64 { return 1 })
	w.wait(3 * time.Minute)
	delete(h.extra, "/usb")
	w.wait(20 * time.Minute)
	w.restart()
	w.wait(3 * time.Minute)
	return h
}

func TestFR_ALERT_04_L8_ASmallMountGoneAcrossARestartDoesNotHoldTheAlert(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	h := w.smallMountGoneBeforeARestart()
	h.extra["/data"] = 40
	w.wait(10 * time.Minute)
	w.want(forecastIncidents, "resolved")
}

func TestFR_ALERT_05_L8_AfterMarkResolvedASmallMountGoneDoesNotSilenceTheNextFullDisk(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	h := w.smallMountGoneBeforeARestart()
	w.resolve("disk_will_fill", "a")
	h.extra["/data"] = 40
	w.wait(10 * time.Minute)
	h.disk = 100
	w.wait(10 * time.Minute)
	w.want("SELECT status || ' ' || note FROM incidents ORDER BY rowid", "resolved Mount: /data", "open Mount: /var")
}

func TestFR_ALERT_04_L8_FR_BACKUP_11_V1_ADiskCleanedWhileTheHistoryIsGoneRecoversBeforeSixtyPoints(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		change func(*simHost)
		status string
	}{
		"cleaned":                  {func(h *simHost) { h.extra["/data"] = 40 }, "resolved"},
		"just under the margin":    {func(h *simHost) { h.extra["/data"] = 64 }, "resolved"},
		"at the margin":            {func(h *simHost) { h.extra["/data"] = 65 }, "open"},
		"still filling":            {func(h *simHost) { h.extra["/data"] = 88 }, "open"},
		"not in the report":        {func(h *simHost) { delete(h.extra, "/data") }, "open"},
		"another mount near full":  {func(h *simHost) { h.extra["/data"], h.extra["/srv"] = 40, 97 }, "open"},
		"another mount with room":  {func(h *simHost) { h.extra["/data"], h.extra["/srv"] = 40, 50 }, "resolved"},
		"only the other is silent": {func(h *simHost) { h.extra["/data"] = 40; delete(h.extra, "/srv") }, "resolved"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.only("disk_will_fill")
			h := w.filling("a", 30, 0)
			w.history(h, "/data", 360, func(ago float64) float64 { return 92 - 6*ago })
			w.wait(7 * time.Minute)
			w.want("SELECT status || ' ' || note FROM incidents", "open Mount: /data")
			w.metric("DELETE FROM host_disks_1m")
			w.restart()
			c.change(h)
			w.wait(4 * time.Minute)
			w.want(forecastIncidents, "open")
			w.wait(6 * time.Minute)
			w.want(forecastIncidents, c.status)
			h.extra["/data"] = 88
			w.wait(20 * time.Minute)
			w.want(forecastIncidents, c.status)
		})
	}
}

func TestFR_ALERT_04_L8_TheUsedPercentComesFromTheReportThatIsJudged(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.only("disk_will_fill")
	w.exec("UPDATE alert_rules SET for_seconds = 0 WHERE preset_key = 'disk_will_fill'")
	h := w.filling("a", 30, 0)
	w.history(h, "/data", 360, func(float64) float64 { return 85 })
	w.wait(3 * time.Minute)
	delete(h.extra, "/data")
	w.wait(30 * time.Minute)
	h.extra["/data"] = 100
	w.wait(3 * time.Minute)
	w.want("SELECT lede || ' ' || observed_value FROM incidents", "/data on a has almost no space left (100% used). 100.0")
}

func TestFR_ALERT_04_L8_V1_AFilledDiskDoesNotRecoverByAnOlderReadingWhenTheHubClockIsSetBack(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.only("disk_will_fill")
	h := w.filling("a", 30, 0)
	w.history(h, "/data", 360, func(ago float64) float64 { return 92 - 6*ago })
	w.wait(7 * time.Minute)
	w.want(forecastIncidents, "open")
	w.metric("DELETE FROM host_disks_1m")
	w.restart()
	h.extra["/data"] = 40
	w.wait(3 * time.Minute)
	w.clock.Jump(-9 * time.Minute)
	h.extra["/data"] = 88
	w.wait(15 * time.Minute)
	w.want(forecastIncidents, "open")
}

func TestFR_ALERT_08_S3_AForecastThatCannotYetBeMadeAfterAStopConfirmsNothingForTwoHours(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.only("disk_will_fill")
	h := w.filling("web", 76, 6)
	w.grow(h, 10*time.Minute, 6)
	id := w.column("SELECT id FROM incidents WHERE rule_kind = 'disk_forecast'")[0]
	if !w.engine.Firing(id) {
		t.Fatal("firing while it grows")
	}
	w.clock.Advance(8 * time.Hour)
	w.restart()
	h.due = w.clock.Elapsed()
	w.wait(10 * time.Minute)
	if w.engine.Firing(id) {
		t.Error("confirmed without a forecast", w.noData())
	}
	h.up = false
	w.wait(115 * time.Minute)
	if !w.engine.Firing(id) {
		t.Error("an alert that can never be judged again is still said", w.noData())
	}
}

func TestFR_ALERT_08_S3_AHostThatIsBackLateAfterAStopIsNotSaidToFillWhenItStopped(t *testing.T) {
	t.Parallel()
	for _, late := range []time.Duration{90 * time.Second, 4 * time.Minute, 40 * time.Minute} {
		t.Run(late.String(), func(t *testing.T) {
			w := newWorld(t)
			w.only("disk_will_fill")
			h := w.filling("web", 76, 6)
			w.grow(h, 10*time.Minute, 6)
			id := w.column("SELECT id FROM incidents WHERE rule_kind = 'disk_forecast'")[0]
			w.clock.Advance(8 * time.Hour)
			w.restart()
			h.up = false
			w.wait(late)
			h.up, h.due = true, w.clock.Elapsed()
			for range 110 {
				w.wait(time.Minute)
				if w.engine.Firing(id) {
					t.Fatal("confirmed although the disk stopped filling, noData:", w.noData())
				}
			}
			w.want("SELECT status FROM incidents", "resolved")
		})
	}
}
