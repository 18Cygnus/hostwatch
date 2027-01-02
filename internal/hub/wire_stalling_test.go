package hub

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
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

var loops = []string{"alert.(*Engine).Run(", "check.(*Scheduler).Run(", "dispatch.(*Dispatcher).Run(", "notify.(*Outbox).Run(", "heartbeat.(*Sender).Run("}

func TestFR_HUB_14_ARY141_OnlyTheEnginesSilenceIsExplainedByStalls(t *testing.T) {
	uptime := clock.NewFake(testkit.Epoch)
	life, need := newVitals(uptime), time.Duration(0)
	life.calm = func() time.Duration { return need }
	work := func(except ...part) {
		uptime.Advance(3 * time.Minute)
		for _, p := range parts {
			if !slices.Contains(except, p) {
				life.beat(p)()
			}
		}
	}
	says := func(code, text string) {
		t.Helper()
		got, err := life.silent()
		if got != code || (err == nil) != (code == "") || err != nil && !strings.Contains(err.Error(), text) {
			t.Fatal(got, err)
		}
	}
	life.beat(engineBeat)()
	work(engineBeat)
	says("alert_engine_stalled", "from the alert engine")
	need = 7 * time.Minute
	says("hub_stalling", "stalled or started again three times in a row, waiting until it runs 7m0s without either")
	work()
	says("", "")
	work(engineBeat, checkBeat)
	says("check_scheduler_stalled", "from the check scheduler")
}

func TestFR_HUB_14_ARY141_AHubThatKeepsDyingWaitsAsLongAsItsSlowestAlert(t *testing.T) {
	real := newGuard
	newGuard = func(*sqlitex.DB, Options) *netguard.Guard { return testkit.Guard() }
	t.Cleanup(func() { newGuard = real })
	var calls atomic.Int32
	receiver := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	t.Cleanup(receiver.Close)
	o, logs := options(t)
	fake := clock.NewFake(testkit.Epoch)
	o.Clock, o.Timers = fake, fake
	key, err := secrets.Create(t.Context(), o.Config.ConfigDir)
	if err != nil {
		t.Fatal(err)
	}
	db := openAt(t, o.Config.DataDir)
	if err := db.Hostwatch.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
		if _, err := tx.Exec("UPDATE hub_settings SET heartbeat_url_enc = ?, heartbeat_key_id = ?",
			key.Seal(secrets.HeartbeatURL(), []byte(receiver.URL)), key.ID()); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT INTO hosts (id, name, agent_secret_hash, created_at) VALUES (?, 'slow', ?, ?)",
			testkit.HostID(1), strings.Repeat("0", 64), testkit.Epoch.Unix())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	statements(t, db.Metrics.Writer, fmt.Sprintf("INSERT INTO host_presence (host_id, last_seen_at, reported_interval_seconds) VALUES ('%s', %d, 60)",
		testkit.HostID(1), testkit.Epoch.Unix()))
	statements(t, db.Metrics.Writer, "INSERT INTO metrics_meta (key, value, updated_at) VALUES ('hub.starts', '2', 0)")
	db.Close()
	r := serveHub(t, o)
	defer r.shutdown(t)
	pass := func(d time.Duration) {
		t.Helper()
		for range int(d / time.Second) {
			awaitParked(t, loops...)
			fake.Advance(time.Second)
		}
		awaitParked(t, loops...)
	}
	pass(6*time.Minute + 30*time.Second)
	if got := calls.Load(); got != 0 {
		t.Fatalf("%d calls before a server with a 60 s agent can be reported\n%s", got, logs)
	}
	pass(2 * time.Minute)
	if calls.Load() == 0 {
		t.Fatalf("no call after seven minutes without another start\n%s", logs)
	}
}

func TestFR_HUB_14_ARY141_AStallingHubSaysSoWithAndWithoutAHeartbeatURL(t *testing.T) {
	real := newGuard
	newGuard = func(*sqlitex.DB, Options) *netguard.Guard { return testkit.Guard() }
	t.Cleanup(func() { newGuard = real })
	var calls atomic.Int32
	receiver := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	t.Cleanup(receiver.Close)
	for name, heartbeat := range map[string]bool{"with a heartbeat URL": true, "without one": false} {
		t.Run(name, func(t *testing.T) {
			o, logs := options(t)
			fake := clock.NewFake(testkit.Epoch)
			o.Clock, o.Timers = fake, fake
			key, err := secrets.Create(t.Context(), o.Config.ConfigDir)
			if err != nil {
				t.Fatal(err)
			}
			if heartbeat {
				db := openAt(t, o.Config.DataDir)
				if err := db.Hostwatch.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
					_, err := tx.Exec("UPDATE hub_settings SET heartbeat_url_enc = ?, heartbeat_key_id = ?",
						key.Seal(secrets.HeartbeatURL(), []byte(receiver.URL)), key.ID())
					return err
				}); err != nil {
					t.Fatal(err)
				}
				db.Close()
			}
			r := serveHub(t, o)
			admin := setUp(t, r, logs, r.url)
			pass := func(d time.Duration) {
				t.Helper()
				for range int(d / time.Second) {
					awaitParked(t, loops...)
					fake.Advance(time.Second)
				}
				awaitParked(t, loops...)
			}
			said := func() (bool, any) {
				t.Helper()
				got := send(t, r, "GET", "/api/v1/hub/status", "", admin.header())
				warnings, _ := got.body["warnings"].([]any)
				beat, _ := got.body["heartbeat"].(map[string]any)
				if got.status != 200 || beat == nil {
					t.Fatal(got.status, got.raw)
				}
				return slices.Contains(warnings, any("hub_stalling")), beat["skipped_reason"]
			}
			stall := func() { fake.Advance(40 * time.Second); pass(time.Minute) }
			pass(2 * time.Minute)
			stall()
			if warned, _ := said(); warned || strings.Contains(logs.String(), "the hub keeps") || !strings.Contains(logs.String(), "clock_jumped=0s") {
				t.Fatal("one stall is not a pattern\n", logs)
			}
			stall()
			stall()
			stall()
			warned, reason := said()
			if !warned || heartbeat && reason != "hub_stalling" || !heartbeat && reason != nil {
				t.Fatal(warned, reason, "\n", logs)
			}
			if !strings.Contains(logs.String(), "the hub keeps stalling") || strings.Contains(logs.String(), "no sign of work") ||
				heartbeat && !strings.Contains(logs.String(), "waiting until it runs") {
				t.Fatal("the log does not say why\n", logs)
			}
			before := calls.Load()
			pass(12 * time.Minute)
			if warned, reason := said(); warned || reason != nil || heartbeat && calls.Load() == before {
				t.Fatal("calm again: ", warned, reason, calls.Load()-before, "\n", logs)
			}
			r.shutdown(t)
		})
	}
}
