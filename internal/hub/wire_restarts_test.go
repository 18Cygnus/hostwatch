package hub

import (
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
	if !strings.Contains(logs.String(), "started again three times in a row") {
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

func TestFR_HUB_14_ARY160_TheReasonIsTheStartsUntilTheEngineHasBeaten(t *testing.T) {
	db := openAt(t, t.TempDir())
	life := newVitals(clock.NewFake(testkit.Epoch))
	life.calm = func() time.Duration { return 5 * time.Minute }
	health := life.health(db, t.TempDir())
	for _, part := range parts {
		if part != engineBeat {
			life.beat(part)()
		}
	}
	if code, err := health(t.Context()); code != "restarted_repeatedly" || !strings.Contains(err.Error(), "waiting until it runs 5m0s without either") {
		t.Fatal(code, err)
	}
	if !life.stalling() {
		t.Fatal("a hub that keeps starting says nothing without a heartbeat URL")
	}
	life.calm = func() time.Duration { return 0 }
	life.beat(engineBeat)()
	if code, err := health(t.Context()); err != nil {
		t.Fatal(code, err)
	}
}
