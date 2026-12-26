package hub

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/netguard"
	"github.com/18cygnus/hostwatch/internal/secrets"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

func TestFR_HUB_14_B4_04_AHubThatKeepsDyingStopsCallingFromItsThirdStart(t *testing.T) {
	real := newGuard
	newGuard = func(*sqlitex.DB, Options) *netguard.Guard { return testkit.Guard() }
	t.Cleanup(func() { newGuard = real })
	var calls atomic.Int32
	receiver := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	t.Cleanup(receiver.Close)

	o, logs := options(t)
	wall := clock.NewFake(testkit.Epoch)
	o.Clock = wall
	key, err := secrets.Create(t.Context(), o.Config.ConfigDir)
	if err != nil {
		t.Fatal(err)
	}
	db := openAt(t, o.Config.DataDir)
	if err := db.Hostwatch.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
		_, err := tx.Exec("UPDATE hub_settings SET heartbeat_url_enc = ?, heartbeat_key_id = ?",
			key.Seal(secrets.HeartbeatURL(), []byte(receiver.URL)), key.ID())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	db.Close()

	live := func(seconds int, calling bool, during func(second int)) int32 {
		t.Helper()
		uptime := clock.NewFake(testkit.Epoch)
		o.Timers = uptime
		before := calls.Load()
		r := serveHub(t, o)
		time.Sleep(100 * time.Millisecond)
		for second := range seconds {
			if during != nil {
				during(second)
			}
			wall.Advance(time.Second)
			uptime.Advance(time.Second)
			time.Sleep(3 * time.Millisecond)
		}
		for until := time.Now().Add(10 * time.Second); calling && calls.Load() == before && time.Now().Before(until); {
			uptime.Advance(time.Second)
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(100 * time.Millisecond)
		r.shutdown(t)
		return calls.Load() - before
	}

	for i, seconds := range []int{70, 200, 100, 150, 70, 200, 180, 90, 200, 130, 170, 200, 70, 200} {
		two := i < 2
		got := live(seconds, two, nil)
		if two != (got > 0) {
			t.Fatalf("start %d, which lived %d s, made %d calls\n%s", i+1, seconds, got, logs)
		}
	}
	if !strings.Contains(logs.String(), "started three times within 15 minutes") {
		t.Fatal("the log does not say why", logs)
	}

	early := int32(0)
	started := calls.Load()
	got := live(430, true, func(second int) {
		switch second {
		case 30:
			wall.Jump(-10 * time.Hour)
		case 290:
			early = calls.Load() - started
		}
	})
	if early != 0 || got == 0 {
		t.Fatalf("five minutes without a restart, with the clock ten hours back: %d calls before, %d in all\n%s", early, got, logs)
	}
	wall.Jump(20 * time.Hour)
	if got := live(100, true, nil); got == 0 {
		t.Fatalf("a start long after the others is held\n%s", logs)
	}
}

func TestFR_HUB_14_B4_04_TwoStartsHoldNothingAndOnlyRecentOnesCount(t *testing.T) {
	db := openAt(t, t.TempDir())
	now := testkit.Epoch
	start := func(want bool, after time.Duration, what string) {
		t.Helper()
		now = now.Add(after)
		if got := startedOften(t.Context(), db, now, slog.New(slog.DiscardHandler)); got != want {
			t.Fatal(what, ": held ", got, dump(t, db.Metrics.Reader, "SELECT value FROM metrics_meta WHERE key = 'hub.starts'"))
		}
	}
	start(false, 0, "the first start")
	start(false, time.Minute, "an upgrade")
	start(true, 14*time.Minute, "the third within 15 minutes")
	start(true, time.Second, "and the next")
	start(false, 16*time.Minute, "after a quiet quarter of an hour")
	start(false, time.Minute, "one recent start")
	start(false, 14*time.Minute+time.Second, "the older of the two is too old")
	start(false, 10*time.Hour, "a clock that jumped ahead")
	start(false, -10*time.Hour, "and back again")
	start(false, 10*time.Hour, "starts from another clock do not count")
	for _, unreadable := range []string{"", "nonsense", `"text"`, `[1,"x"]`, `null`, `[9223372036854775807,-9223372036854775808]`} {
		statements(t, db.Metrics.Writer, "UPDATE metrics_meta SET value = '"+unreadable+"' WHERE key = 'hub.starts'")
		start(false, time.Second, "a value of "+unreadable)
	}
	statements(t, db.Metrics.Writer, fmt.Sprintf(`UPDATE metrics_meta SET value = '[%d,%d,"x"]' WHERE key = 'hub.starts'`, now.Unix(), now.Unix()))
	start(false, time.Second, "recent starts in a value that is not a list of times")
	start(false, time.Second, "one good start since")
	start(true, time.Second, "two good starts since")
	statements(t, db.Metrics.Writer, "ALTER TABLE metrics_meta RENAME TO broken")
	start(false, time.Second, "starts that cannot be read")
}

func TestFR_HUB_14_B4_04_AfterFiveMinutesWithoutARestartTheCallsReturn(t *testing.T) {
	db := openAt(t, t.TempDir())
	uptime := clock.NewFake(testkit.Epoch)
	life := newVitals(uptime)
	life.restless = true
	health := life.health(db, t.TempDir())
	check := func(want string, after time.Duration) {
		t.Helper()
		uptime.Advance(after)
		for _, part := range parts {
			life.beat(part)()
		}
		if code, _ := health(t.Context()); code != want {
			t.Fatal(uptime.Elapsed(), ": ", code)
		}
	}
	check("restarted_repeatedly", time.Minute)
	uptime.Jump(-24 * time.Hour)
	check("restarted_repeatedly", 4*time.Minute-time.Second)
	check("", time.Second)
}
