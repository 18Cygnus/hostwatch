package alert

import (
	"context"
	"log/slog"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/alert/dispatch"
	"github.com/18cygnus/hostwatch/internal/ids"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func (w *world) diskAlerts(h *simHost, mount string, on bool) {
	w.t.Helper()
	w.admin(func(tx *sqlitex.Tx) ([]storeconfig.IncidentRef, error) {
		_, closed, err := w.engine.SetDiskAlerts(context.Background(), tx, h.id, mount, on, "", "Ada", w.clock.Now())
		return closed, err
	})
}

func (w *world) ringing(rules ...string) *dispatch.Dispatcher {
	w.t.Helper()
	phone := ids.New(ids.Channel, w.clock.Now())
	w.exec("INSERT INTO notification_channels (id, name, type, enabled, key_id, config_enc) VALUES (?, 'phone', 'ntfy', 1, 'test', x'00')", phone)
	for _, preset := range rules {
		w.exec("INSERT INTO alert_rule_channels (rule_id, channel_id) VALUES (?, ?)", w.rule(preset), phone)
	}
	return dispatch.New(w.db, w.clock, Silencer{}, func() {}, func(string, any) {}, slog.New(slog.NewTextHandler(testLog{w.t}, nil)))
}

func (w *world) outbox() []string {
	w.t.Helper()
	return w.metricColumn("SELECT kind || ' ' || payload_json FROM notification_outbox ORDER BY rowid")
}

func TestFR_ALERT_16_ARY125_SwitchingADiskOffClosesItsAlertsOfEveryDiskRuleAndNoOther(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	w := newWorld(t)
	own := w.newRule("metric_threshold", "today", `{"metric":"disk","op":"gt","threshold":50,"recover_for_seconds":120}`, 60)
	w.only("disk_almost_full", own)
	h := w.host("web")
	h.up, h.disk = true, 95
	h.extra["/data"] = 96
	w.wait(3 * time.Minute)
	const rows = "SELECT substr(dedup_key, instr(dedup_key, '|mount:') + 7) || ' ' || (rule_id = '%s') || ' ' || status || ' ' || coalesce(resolve_reason, '-') FROM incidents ORDER BY 1"
	open := strings.Replace(rows, "%s", own, 1)
	w.want(open, "/data 0 open -", "/data 1 open -", "/var 0 open -", "/var 1 open -")
	w.diskAlerts(h, "/data", false)
	closed := []string{"/data 0 resolved out_of_scope", "/data 1 resolved out_of_scope", "/var 0 open -", "/var 1 open -"}
	w.want(open, closed...)
	w.want("SELECT DISTINCT text || ' ' || actor_label FROM incident_events WHERE type = 'resolved'", "Closed because Ada turned off alerts for this disk Ada")
	w.want("SELECT manual_latch FROM incidents WHERE manual_latch = 1")
	w.want("SELECT DISTINCT lede FROM incidents WHERE resolve_reason = 'out_of_scope'", "Closed because Ada turned off alerts for this disk.")
	lines := w.metricColumn("SELECT text FROM hub_events WHERE kind = 'incident_resolved' ORDER BY rowid")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "web disk /data at 96% closed. Ada turned off alerts for this disk.") {
		t.Error(lines)
	}
	h.extra["/data"] = 99
	w.wait(20 * time.Minute)
	delete(h.extra, "/data")
	w.wait(20 * time.Minute)
	w.restart()
	h.extra["/data"] = 99
	w.wait(20 * time.Minute)
	w.want(open, closed...)
	if s := w.described("disk_almost_full"); s.Health == "no_data" || len(s.NoData) > 0 {
		t.Error("a switched off disk counts as silent", s)
	}
	w.diskAlerts(h, "/data", true)
	w.wait(90 * time.Second)
	w.want("SELECT count(*) FROM incidents WHERE status = 'open' AND dedup_key LIKE '%/data' AND rule_id <> '"+own+"'", "0")
	w.wait(time.Minute)
	w.want(open, "/data 0 open -", "/data 0 resolved out_of_scope", "/data 1 open -", "/data 1 resolved out_of_scope", "/var 0 open -", "/var 1 open -")
	w.diskAlerts(h, "/data", false)
	w.diskAlerts(h, "/data", true)
	w.admin(func(tx *sqlitex.Tx) ([]storeconfig.IncidentRef, error) {
		i, err := storeconfig.IncidentByID(context.Background(), tx, w.column("SELECT id FROM incidents WHERE resolve_reason = 'out_of_scope' AND rule_id = '" + own + "' LIMIT 1")[0])
		if err != nil {
			return nil, err
		}
		return nil, storeconfig.ReopenIncident(context.Background(), tx, i, w.clock.Now())
	})
	w.want("SELECT lede FROM incidents WHERE status = 'open' AND dedup_key LIKE '%/data' AND rule_id = '"+own+"'", "/data on web is above 50% used.")
}

func TestFR_ALERT_16_ARY125_ADiskThatIsOffNeverSendsAnything(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	w := newWorld(t)
	w.only("disk_almost_full", "disk_will_fill")
	d := w.ringing("disk_almost_full", "disk_will_fill")
	h := w.host("web")
	h.up, h.disk = true, 30
	h.extra["/data"] = 96
	w.wait(3 * time.Minute)
	w.diskAlerts(h, "/data", false)
	for range 40 {
		w.wait(time.Minute)
		d.Dispatch(t.Context())
	}
	for _, said := range w.outbox() {
		t.Error("told about a disk that is off:", said)
	}
	h.disk = 97
	for range 5 {
		w.wait(time.Minute)
		d.Dispatch(t.Context())
	}
	if got := w.outbox(); len(got) != 1 || !strings.Contains(got[0], "web disk /var at 97%") || strings.Contains(got[0], "/data") {
		t.Error(got)
	}
}

func TestFR_ALERT_04_ARY125_ADiskSwitchedOffWhileItWaitsStartsItsWaitAgain(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	w := newWorld(t)
	w.only("disk_almost_full")
	h := w.host("web")
	h.up, h.disk = true, 30
	h.extra["/data"] = 96
	w.wait(105 * time.Second)
	w.diskAlerts(h, "/data", false)
	w.wait(15 * time.Second)
	if got := w.state("disk_almost_full"); got != "ok" {
		t.Error("a disk that is off is still waiting to alert:", got)
	}
	w.diskAlerts(h, "/data", true)
	w.wait(90 * time.Second)
	w.want("SELECT count(*) FROM incidents", "0")
	w.wait(time.Minute)
	w.want("SELECT status FROM incidents", "open")
}

func TestFR_ALERT_04_ARY125_OffAndOnBetweenTwoEvaluationsWaitsAgain(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	w, h := twoFullDisks(t)
	w.diskAlerts(h, "/data", false)
	w.diskAlerts(h, "/data", true)
	const open = "SELECT count(*) FROM incidents WHERE status = 'open' AND dedup_key LIKE '%|mount:/data'"
	w.wait(90 * time.Second)
	w.want(open, "0")
	w.wait(time.Minute)
	w.want(open, "1")
}

func TestFR_ALERT_16_ARY125_AnEvaluationUnderWayOpensNothingForADiskSwitchedOff(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	w := newWorld(t)
	w.only("disk_almost_full")
	w.exec("UPDATE alert_rules SET for_seconds = 0")
	h := w.host("a")
	h.disk = 99
	w.exec("UPDATE alert_rules SET enabled = 0")
	w.push(h)
	w.changedUnderWay("disk_almost_full", func() { w.diskAlerts(h, "/var", false) })
	w.want("SELECT count(*) FROM incidents", "0")
}

func TestFR_INC_02_ARY125_SwitchingOffForgetsMarkResolvedAndRefusesReopen(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	w, h := twoFullDisks(t)
	w.exec("UPDATE incidents SET status = 'resolved', resolve_reason = 'manual', resolved_at = 1, manual_latch = 1 WHERE dedup_key LIKE '%|mount:/data'")
	w.diskAlerts(h, "/data", false)
	why := func() (why string) {
		if err := w.db.Hostwatch.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
			i, err := storeconfig.IncidentByID(t.Context(), tx, w.column("SELECT id FROM incidents WHERE dedup_key LIKE '%/data'")[0])
			if err != nil {
				return err
			}
			why, err = Unjudged(t.Context(), tx, i)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return why
	}
	if got := why(); got != "Alerts are off for this disk." {
		t.Error(got)
	}
	w.diskAlerts(h, "/data", true)
	if got := why(); got != "" {
		t.Error(got)
	}
	w.wait(3 * time.Minute)
	w.want(diskRows, "/data resolved manual", "/var open -", "/data open -")
}

func TestFR_ALERT_05_ARY125_AServerWithEveryDiskOffIsNotWithoutData(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	w, h := twoFullDisks(t)
	w.diskAlerts(h, "/data", false)
	w.diskAlerts(h, "/var", false)
	w.wait(30 * time.Minute)
	w.want(diskRows, "/data resolved out_of_scope", "/var resolved out_of_scope")
	if s := w.described("disk_almost_full"); s.Health == "no_data" || len(s.NoData) > 0 {
		t.Error(s)
	}
}

type switching struct {
	history []string
	opened  int
}

func switchedWorld(t *testing.T, seed uint64, switches bool) switching {
	t.Helper()
	dice := rand.New(rand.NewPCG(seed, 125))
	flips := rand.New(rand.NewPCG(seed, 126))
	w := newWorld(t)
	w.only("disk_almost_full")
	d := w.ringing("disk_almost_full")
	h := w.host("web")
	h.up, h.disk = true, 20
	h.extra["/a"], h.extra["/b"] = 20, 20
	off, off_since := false, 0
	seen := func() {
		d.Dispatch(t.Context())
		if off {
			for _, said := range w.outbox()[off_since:] {
				if strings.Contains(said, "disk /a ") {
					t.Fatalf("seed %d: told about a disk that is off: %s", seed, said)
				}
			}
			w.want("SELECT count(*) FROM incidents WHERE status <> 'resolved' AND dedup_key LIKE '%|mount:/a'", "0")
		}
		w.want("SELECT count(*) - count(DISTINCT dedup_key) FROM incidents WHERE status <> 'resolved'", "0")
	}
	levels := []float64{20, 85, 96}
	for range 40 {
		switch dice.IntN(8) {
		case 0:
			h.disk = levels[dice.IntN(3)]
		case 1:
			h.extra["/a"] = levels[dice.IntN(3)]
		case 2:
			h.extra["/b"] = levels[dice.IntN(3)]
		case 3:
			w.restart()
		}
		if switches {
			for range flips.IntN(4) {
				off = !off
				w.diskAlerts(h, "/a", !off)
				off_since = len(w.outbox())
			}
		}
		for range 1 + dice.IntN(6) {
			w.wait(time.Duration(20+dice.IntN(60)) * time.Second)
			seen()
		}
	}
	h.disk, h.extra["/a"], h.extra["/b"] = 96, 96, 96
	if off {
		off = false
		w.diskAlerts(h, "/a", true)
	}
	for range 12 {
		w.wait(time.Minute)
		seen()
	}
	w.want("SELECT substr(dedup_key, instr(dedup_key, '|mount:') + 7) FROM incidents WHERE status <> 'resolved' ORDER BY 1", "/a", "/b", "/var")
	messages := strings.Join(w.outbox(), "\n")
	for _, title := range w.column("SELECT title FROM incidents WHERE status <> 'resolved'") {
		if !strings.Contains(messages, title) {
			t.Errorf("seed %d: no message names %q", seed, title)
		}
	}
	return switching{
		history: w.column(`SELECT substr(dedup_key, instr(dedup_key, '|mount:') + 7) || ' ' || opened_at || ' ' || coalesce(resolved_at, 0) || ' ' || status || ' ' || coalesce(resolve_reason, '-')
			FROM incidents WHERE dedup_key NOT LIKE '%|mount:/a' ORDER BY 1`),
		opened: len(w.column("SELECT id FROM incidents WHERE dedup_key LIKE '%|mount:/a'")),
	}
}

func TestFR_ALERT_16_ARY125_RandomSwitchingNeverTellsForADiskThatIsOffNorMovesAnother(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	for seed := range uint64(12) {
		t.Run(strconv.FormatUint(seed, 10), func(t *testing.T) {
			t.Parallel()
			steady, switched := switchedWorld(t, seed, false), switchedWorld(t, seed, true)
			if !slices.Equal(steady.history, switched.history) {
				t.Errorf("seed %d: the other disks moved:\n%s\nwith switching:\n%s", seed, strings.Join(steady.history, "\n"), strings.Join(switched.history, "\n"))
			}
		})
	}
}
