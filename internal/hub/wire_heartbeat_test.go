package hub

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/netguard"
	"github.com/18cygnus/hostwatch/internal/secrets"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

var parts = []part{engineBeat, checkBeat, dispatcherBeat, senderBeat}

func TestFR_HUB_14_EveryPartMustHaveWorkedInTheLastTwoMinutes(t *testing.T) {
	for _, quiet := range parts {
		fake := clock.NewFake(testkit.Epoch)
		life := newVitals(fake)
		for _, part := range parts {
			if part != quiet {
				life.beat(part)()
			}
		}
		if code, err := life.silent(); code != quiet.code || err == nil || !strings.HasSuffix(err.Error(), "from "+quiet.name) {
			t.Fatal("never seen since start: ", quiet, code, err)
		}
		life.beat(quiet)()
		fake.Advance(2 * time.Minute)
		if code, err := life.silent(); code != "" || err != nil {
			t.Fatal(quiet, code, err)
		}
		for _, part := range parts {
			if part != quiet {
				life.beat(part)()
			}
		}
		fake.Advance(time.Nanosecond)
		if _, err := life.silent(); err == nil || !strings.HasSuffix(err.Error(), "from "+quiet.name) {
			t.Fatal("silent too long: ", quiet, err)
		}
		fake.Jump(-time.Hour)
		life.beat(quiet)()
		if _, err := life.silent(); err != nil {
			t.Fatal("the wall clock is not asked: ", err)
		}
	}
}

func healthy(t *testing.T) (*sqlitex.DB, string, func(context.Context) (string, error)) {
	t.Helper()
	dir := t.TempDir()
	db := openAt(t, dir)
	life := newVitals(clock.NewFake(testkit.Epoch))
	for _, part := range parts {
		life.beat(part)()
	}
	return db, dir, life.health(db, dir)
}

func TestFR_HUB_14_B4_03_TheHubWritesBothDatabasesAndItsFolderBeforeItCalls(t *testing.T) {
	db, dir, health := healthy(t)
	for _, w := range []*sqlitex.Writer{db.Hostwatch.Writer, db.Metrics.Writer} {
		statements(t, w, "SELECT 1")
	}
	size := func(name string) int64 {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return info.Size()
	}
	before := []int64{size("hostwatch.db-wal"), size("metrics.db-wal")}
	if code, err := health(t.Context()); code != "" || err != nil {
		t.Fatal(code, err)
	}
	if size("hostwatch.db-wal") <= before[0] || size("metrics.db-wal") <= before[1] {
		t.Fatal("a database was not written: ", before, size("hostwatch.db-wal"), size("metrics.db-wal"))
	}
	if _, err := os.Stat(filepath.Join(dir, ".heartbeat-probe")); !os.IsNotExist(err) {
		t.Fatal("the probe file stays: ", err)
	}
	if os.Getuid() == 0 {
		return
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o700)
	if code, err := health(t.Context()); code != "data_folder_not_writable" || err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Fatal("a read-only data folder: ", code, err)
	}
}

func TestFR_HUB_14_B4_02_AFrozenWriterIsNotHealthy(t *testing.T) {
	for _, frozen := range []string{"hostwatch.db", "metrics.db"} {
		t.Run(frozen, func(t *testing.T) {
			t.Parallel()
			db, _, health := healthy(t)
			w := map[string]*sqlitex.Writer{"hostwatch.db": db.Hostwatch.Writer, "metrics.db": db.Metrics.Writer}[frozen]
			held, release, done := make(chan struct{}), make(chan struct{}), make(chan error)
			go func() {
				done <- w.Do(context.Background(), func(*sqlitex.Tx) error {
					close(held)
					<-release
					return nil
				})
			}()
			<-held
			code, err := health(t.Context())
			close(release)
			if <-done != nil || code != "database_failing" || err == nil || !strings.HasPrefix(err.Error(), frozen+": ") {
				t.Fatal(code, err)
			}
		})
	}
}

func TestFR_HUB_14_ADiskThatCannotBeWrittenIsNamedBeforeThePartsItStopped(t *testing.T) {
	dir := t.TempDir()
	db := openAt(t, dir)
	health := newVitals(clock.NewFake(testkit.Epoch)).health(db, dir)
	if code, err := health(t.Context()); code != engineBeat.code || err == nil {
		t.Fatal("no part has worked: ", code, err)
	}
	if err := os.Rename(dir, dir+"-gone"); err != nil {
		t.Fatal(err)
	}
	defer os.Rename(dir+"-gone", dir)
	if code, err := health(t.Context()); code != "data_folder_not_writable" || err == nil {
		t.Fatal("no part has worked and the folder is gone: ", code, err)
	}
	db.Close()
	if code, err := health(t.Context()); code != "database_failing" || err == nil {
		t.Fatal("no part has worked and nothing can be stored: ", code, err)
	}
}

type failingWriter struct{}

func (failingWriter) Do(context.Context, func(*sqlitex.Tx) error) error { return os.ErrPermission }

func TestFR_HUB_14_TheReasonReadsTheSameEveryTime(t *testing.T) {
	for range 50 {
		err := within(time.Second, map[string]writer{"metrics.db": failingWriter{}, "hostwatch.db": failingWriter{}}, rewrite)
		if want := "hostwatch.db: permission denied\nmetrics.db: permission denied"; err == nil || err.Error() != want {
			t.Fatal(err)
		}
	}
}

func TestFR_HUB_14_B4_07_TheCodesAreThoseOfTheContract(t *testing.T) {
	doc, err := openapi3.NewLoader().LoadFromFile("../../spec/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, code := range doc.Components.Schemas["HubStatus"].Value.Properties["heartbeat"].Value.Properties["skipped_reason"].Value.Enum {
		if code != nil {
			want = append(want, code.(string))
		}
	}
	got := []string{needsReentry, databaseFailing, folderNotWritable, restartedOften, stalledOften}
	for _, part := range parts {
		got = append(got, part.code)
	}
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatal(got, want)
	}
}

func TestFR_HUB_14_AHubThatCanReadNoneOfItsChannelsIsNotHealthy(t *testing.T) {
	db, _, health := healthy(t)
	check := func(want bool, what string) {
		t.Helper()
		code, err := health(t.Context())
		if (err == nil) != want || (code == "channels_need_reentry") == want {
			t.Fatal(what, ": ", code, err)
		}
	}
	add := func(n, enabled, reentry int) string {
		return fmt.Sprintf(`INSERT INTO notification_channels (id, name, type, summary, config_enc, key_id, enabled, needs_reentry)
			VALUES ('chn_%026d', '%d', 'ntfy', 's', x'00', 'k', %d, %d)`, n, n, enabled, reentry)
	}
	check(true, "no channel")
	statements(t, db.Hostwatch.Writer, add(1, 0, 1))
	check(true, "only a channel that is turned off")
	statements(t, db.Hostwatch.Writer, add(2, 1, 1))
	check(false, "the only channel that is on needs its settings")
	statements(t, db.Hostwatch.Writer, add(3, 1, 0))
	check(true, "one of two")
	statements(t, db.Hostwatch.Writer, "UPDATE notification_channels SET last_error = 'timeout'")
	check(true, "a channel that failed last can still be tried")
	statements(t, db.Hostwatch.Writer, "ALTER TABLE notification_channels RENAME TO broken")
	if code, err := health(t.Context()); code != "database_failing" || err == nil {
		t.Fatal("channels that cannot be read: ", code, err)
	}
}

func awaitParked(t *testing.T, loops ...string) {
	t.Helper()
	stacks := make([]byte, 4<<20)
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(100 * time.Microsecond) {
		all := string(stacks[:runtime.Stack(stacks, true)])
		busy := slices.DeleteFunc(slices.Clone(loops), func(loop string) bool {
			for stack := range strings.SplitSeq(all, "\n\n") {
				header, frames, _ := strings.Cut(stack, "\n")
				top, _, _ := strings.Cut(frames, "\n")
				if strings.Contains(header, "[select") && strings.Contains(top, loop) {
					return true
				}
			}
			return false
		})
		if len(busy) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%v did not come back to wait\n%s", busy, all)
		}
	}
}

type stoppable struct {
	*clock.Fake
	stopped atomic.Int64
}

func (s *stoppable) After(d time.Duration) <-chan time.Time {
	if time.Duration(s.stopped.Load()) == d {
		return nil
	}
	return s.Fake.After(d)
}

func TestAC_SEC_17_FR_HUB_14_TheCallsStopWithinTwoMinutesOfAFrozenEvaluator(t *testing.T) {
	real := newGuard
	newGuard = func(*sqlitex.DB, Options) *netguard.Guard { return testkit.Guard() }
	t.Cleanup(func() { newGuard = real })
	var calls atomic.Int32
	receiver := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	t.Cleanup(receiver.Close)

	o, logs := options(t)
	fake := &stoppable{Fake: clock.NewFake(testkit.Epoch)}
	o.Clock, o.Timers = fake.Fake, fake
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
	r := serveHub(t, o)
	admin := setUp(t, r, logs, r.url)
	held := func() any {
		t.Helper()
		got := send(t, r, "GET", "/api/v1/hub/status", "", admin.header())
		beat, _ := got.body["heartbeat"].(map[string]any)
		if got.status != 200 || beat == nil {
			t.Fatal(got.status, got.raw)
		}
		return beat["skipped_reason"]
	}
	pass := func(d time.Duration) {
		t.Helper()
		for range int(d / time.Second) {
			awaitParked(t, "alert.(*Engine).Run(", "check.(*Scheduler).Run(", "dispatch.(*Dispatcher).Run(", "notify.(*Outbox).Run(", "heartbeat.(*Sender).Run(")
			fake.Advance(time.Second)
		}
		awaitParked(t, "alert.(*Engine).Run(", "check.(*Scheduler).Run(", "dispatch.(*Dispatcher).Run(", "notify.(*Outbox).Run(", "heartbeat.(*Sender).Run(")
	}
	until := func(done func() bool, what string) {
		t.Helper()
		for range 600 {
			if done() {
				return
			}
			pass(time.Second)
		}
		t.Fatalf("%s: %d calls, the status says %v\n%s", what, calls.Load(), held(), logs)
	}
	stream := openStream(t, r, admin, "")
	until(func() bool { return calls.Load() >= 3 }, "a healthy hub does not call")
	stream.until(t, "event: hub.status_changed", time.Minute)
	stream.body.Body.Close()
	if os.Getuid() != 0 {
		if err := os.Chmod(o.Config.DataDir, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(o.Config.DataDir, 0o700) })
		pass(time.Minute)
		sick := calls.Load()
		pass(3 * time.Minute)
		if got := calls.Load(); got != sick || !strings.Contains(logs.String(), "permission denied") || held() != "data_folder_not_writable" {
			t.Fatalf("%d calls from a read-only folder, the status says %v\n%s", got-sick, held(), logs)
		}
		if err := os.Chmod(o.Config.DataDir, 0o700); err != nil {
			t.Fatal(err)
		}
		until(func() bool { return calls.Load() > sick && held() == nil }, "no call after the folder can be written again")
	}
	fake.stopped.Store(int64(15 * time.Second))
	pass(150 * time.Second)
	after := calls.Load()
	pass(5 * time.Minute)
	if got := calls.Load(); got != after {
		t.Fatalf("%d calls although the evaluator is frozen\n%s", got-after, logs)
	}
	if got := held(); got != "alert_engine_stalled" {
		t.Fatal("the status says ", got)
	}
	if res, body := get(t, r.url+"/healthz"); res.StatusCode != 200 {
		t.Fatal(res.StatusCode, body)
	}
	if want := "from the alert engine, the alert dispatcher"; !strings.Contains(logs.String(), want) {
		t.Fatalf("the log does not say %q\n%s", want, logs)
	}
	r.shutdown(t)
}
