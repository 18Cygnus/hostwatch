package alert

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const (
	closedFor = "/data has not been reported for 24 hours, so this alert is closed. If it comes back full, you get a new one."
	ends      = "SELECT status || ' ' || coalesce(resolve_reason, '-') || ' ' || manual_latch FROM incidents ORDER BY rowid"
)

func oneGoneDisk(t *testing.T) (*world, *simHost) {
	t.Helper()
	w := newWorld(t)
	w.only("disk_almost_full")
	h := w.host("web")
	h.up, h.every, h.extra["/data"] = true, time.Minute, 96
	w.wait(5 * time.Minute)
	w.want(diskRows, "/data open -")
	delete(h.extra, "/data")
	return w, h
}

func (w *world) unreported(d time.Duration) {
	w.t.Helper()
	w.wait(saveUnseen)
	for since := range w.engine.unseen {
		w.engine.unseen[since] += d - 2*saveUnseen
	}
	w.wait(saveUnseen)
}

func (w *world) reopenClosed() {
	w.t.Helper()
	w.clock.Advance(time.Second)
	ctx := context.Background()
	id := w.column("SELECT id FROM incidents")[0]
	if err := w.db.Hostwatch.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		i, err := storeconfig.IncidentByID(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := storeconfig.ReopenIncident(ctx, tx, i, w.clock.Now()); err != nil {
			return err
		}
		return storeconfig.AddIncidentEvent(ctx, tx, id, w.closing("", "reopened"))
	}); err != nil {
		w.t.Fatal(err)
	}
}

func TestFR_ALERT_05_L10_6_ADiskNotReportedForADayClosesItsAlertAndAFullOneThatReturnsOpensANewOne(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	w, h := oneGoneDisk(t)
	w.unreported(24*time.Hour - 2*time.Minute)
	w.want(ends, "open - 0")
	w.published()
	woken := 0
	w.engine.Notify = func() { woken++ }
	w.wait(4 * time.Minute)
	w.want(ends, "resolved out_of_scope 0")
	w.want("SELECT lede FROM incidents", closedFor)
	w.want("SELECT text FROM incident_events WHERE type IN ('resolved', 'recovered')", closedFor)
	if got := w.published(); !slices.ContainsFunc(got, func(e string) bool { return strings.Contains(e, `"change":"resolved"`) }) {
		t.Error("the stream does not say that the alert closed", got)
	}
	if woken == 0 {
		t.Error("the dispatcher is not woken for the closed alert")
	}
	if _, noData := w.engine.Condition(w.rule("disk_almost_full")); noData {
		t.Error("a closed alert of a gone disk leaves the rule without data")
	}
	w.wait(30 * time.Minute)
	w.want(ends, "resolved out_of_scope 0")
	h.extra["/data"] = 96
	w.wait(5 * time.Minute)
	w.want(diskRows, "/data resolved out_of_scope", "/data open -")
}

func TestFR_ALERT_05_L10_6_OnlyTimeInWhichTheServerReportsIsCounted(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	w, h := oneGoneDisk(t)
	w.unreported(23 * time.Hour)
	h.up = false
	w.wait(3 * time.Hour)
	w.want(ends, "open - 0")
	w.clock.Advance(30 * time.Hour)
	h.up, h.due = true, w.clock.Elapsed()
	w.wait(time.Minute)
	w.want(ends, "open - 0")
	w.clock.Jump(48 * time.Hour)
	w.wait(30 * time.Minute)
	w.want(ends, "open - 0")
	w.wait(45 * time.Minute)
	w.want(ends, "resolved out_of_scope 0")
}

func TestFR_ALERT_05_L10_6_TheCountOutlivesARestartOfTheHub(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	w, _ := oneGoneDisk(t)
	for range 3 {
		w.unreported(7 * time.Hour)
		w.restart()
	}
	w.want(ends, "open - 0")
	w.unreported(4 * time.Hour)
	w.want(ends, "resolved out_of_scope 0")
}

func TestFR_ALERT_05_L10_6_ADiskThatIsSeenAgainStartsItsDayAnew(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	w, h := oneGoneDisk(t)
	w.unreported(23 * time.Hour)
	h.extra["/data"] = 96
	w.wait(20 * time.Minute)
	delete(h.extra, "/data")
	w.wait(20 * time.Minute)
	w.restart()
	w.unreported(23 * time.Hour)
	w.want(ends, "open - 0")
}

func TestFR_INC_02_L10_6_AManualResolveOfADiskNotReportedForADayIsLetGo(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	w, h := oneGoneDisk(t)
	w.resolve("disk_almost_full", "web")
	w.unreported(23 * time.Hour)
	w.want(ends, "resolved manual 1")
	w.unreported(2 * time.Hour)
	w.want(ends, "resolved manual 0")
	w.want("SELECT count(*) FROM incident_events WHERE type = 'resolved'", "0")
	h.extra["/data"] = 96
	w.wait(5 * time.Minute)
	w.want(diskRows, "/data resolved manual", "/data open -")
}

func TestFR_ALERT_05_L10_6_AReopenedIncidentOfAGoneDiskDoesNotSayThatItIsClosed(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	w, _ := oneGoneDisk(t)
	w.unreported(25 * time.Hour)
	w.reopenClosed()
	w.wait(time.Minute)
	w.want("SELECT status || ' ' || lede FROM incidents", "open /data on web is above 90% used.")
	w.unreported(23 * time.Hour)
	w.want(ends, "open - 0")
	w.unreported(2 * time.Hour)
	w.want(ends, "resolved out_of_scope 0")
}

func TestFR_ALERT_05_L10_6_AReopenedIncidentOfAGoneDiskHasADayOfItsOwn(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	w, _ := oneGoneDisk(t)
	w.unreported(20 * time.Hour)
	w.resolve("disk_almost_full", "web")
	w.unreported(3 * time.Hour)
	w.reopenClosed()
	w.unreported(12 * time.Hour)
	w.restart()
	w.unreported(11 * time.Hour)
	w.want(ends, "open - 0")
	w.unreported(2 * time.Hour)
	w.want(ends, "resolved out_of_scope 0")
}

func TestFR_ALERT_05_L10_6_AReopenedIncidentOfADiskThatIsBackSaysWhatItSaidWhenItOpened(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	w, h := oneGoneDisk(t)
	w.unreported(25 * time.Hour)
	w.reopenClosed()
	h.extra["/data"] = 96
	w.wait(2 * time.Minute)
	w.want("SELECT status || ' ' || lede FROM incidents", "open /data on web is above 90% used.")
}

func TestFR_ALERT_05_L10_6_ADiskSeenJustBeforeARestartStartsItsDayAnew(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	for _, late := range []time.Duration{0, 3 * time.Minute, 6 * time.Minute} {
		t.Run(late.String(), func(t *testing.T) {
			t.Parallel()
			w, h := oneGoneDisk(t)
			w.unreported(23 * time.Hour)
			w.wait(late)
			h.extra["/data"] = 96
			w.wait(2 * time.Minute)
			delete(h.extra, "/data")
			w.wait(2 * time.Minute)
			w.restart()
			w.unreported(23 * time.Hour)
			w.want(ends, "open - 0")
		})
	}
}
