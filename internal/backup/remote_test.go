package backup

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/netguard"
	"github.com/18cygnus/hostwatch/internal/secrets"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

type counting struct {
	*clock.Fake
	calls atomic.Int64
}

func (c *counting) After(d time.Duration) <-chan time.Time {
	defer c.calls.Add(1)
	return c.Fake.After(d)
}

type remoteWorld struct {
	*world
	fake *testkit.S3
}

func newRemote(t *testing.T) *remoteWorld {
	t.Helper()
	w := &remoteWorld{world: newWorld(t)}
	key, err := secrets.Create(t.Context(), t.TempDir())
	w.must(err)
	w.fake = testkit.NewS3(t, w.clock.Now)
	w.s.Key, w.s.Outbound = key, testkit.Guard()
	w.exec(`UPDATE backup_settings SET s3_enabled = 1, s3_endpoint = ?, s3_bucket = ?, s3_region = ?, s3_prefix = 'hw', s3_path_style = 1,
		s3_access_key = ?, s3_secret_enc = ?, s3_key_id = ?`, w.fake.URL, w.fake.Bucket, testkit.S3Region, testkit.S3AccessKey,
		key.Seal(secrets.S3Secret(), []byte(testkit.S3SecretKey)), key.ID())
	return w
}

func (w *remoteWorld) ship() error {
	w.t.Helper()
	_, err := w.s.ship(context.Background())
	return err
}

func (w *remoteWorld) made() storeconfig.BackupRun {
	w.t.Helper()
	w.clock.Advance(time.Hour)
	w.must(w.backup())
	return w.last()
}

func (w *remoteWorld) sent() storeconfig.BackupRun {
	w.t.Helper()
	run := w.made()
	w.must(w.ship())
	return run
}

func (w *remoteWorld) remote(id string) (status, key, failure string) {
	w.t.Helper()
	got := strings.Split(scalar[string](w.world, "SELECT s3_status || '|' || coalesce(s3_key, '') || '|' || coalesce(error, '') FROM backup_runs WHERE id = ?", id), "|")
	return got[0], got[1], got[2]
}

func (w *remoteWorld) keyOf(run storeconfig.BackupRun) string {
	return "hw/" + filepath.Base(*run.LocalPath)
}

func (w *remoteWorld) deletes() (keys []string) {
	for _, request := range w.fake.Requests() {
		if key, ok := strings.CutPrefix(request, "DELETE /"+w.fake.Bucket+"/"); ok {
			keys = append(keys, key)
		}
	}
	return keys
}

func TestFR_BACKUP_05_1_TheSameArchiveIsCopiedAndRecorded(t *testing.T) {
	w := newRemote(t)
	changed := 0
	w.s.Changed = func() { changed++ }
	run := w.made()
	changed = 0
	w.must(w.ship())
	status, key, failure := w.remote(run.ID)
	if status != "ok" || key != w.keyOf(run) || failure != "" || changed != 1 {
		t.Fatal(status, key, failure, changed)
	}
	local, err := os.ReadFile(w.s.resolve(*run.LocalPath))
	w.must(err)
	if got, ok := w.fake.Object(key); !ok || !bytes.Equal(got, local) {
		t.Fatal("the object is not the archive", len(got), len(local))
	}
	before := len(w.fake.Requests())
	w.must(w.ship())
	if len(w.fake.Requests()) != before || changed != 1 {
		t.Fatal("copied twice", w.fake.Requests()[before:])
	}
}

func TestFR_BACKUP_05_NothingIsSentWhenS3IsOff(t *testing.T) {
	w := newRemote(t)
	w.exec("UPDATE backup_settings SET s3_enabled = 0")
	run := w.sent()
	if status, key, _ := w.remote(run.ID); status != "none" || key != "" || len(w.fake.Requests()) != 0 {
		t.Fatal(status, key, w.fake.Requests())
	}
}

func TestFR_BACKUP_05_NothingToSendIsNotAnError(t *testing.T) {
	w := newRemote(t)
	w.must(w.ship())
	run := w.made()
	w.must(os.Remove(w.s.resolve(*run.LocalPath)))
	w.must(w.ship())
	if status, _, _ := w.remote(run.ID); status != "none" || len(w.fake.Requests()) != 0 {
		t.Fatal(status, w.fake.Requests())
	}
}

func TestFR_BACKUP_05_2_AFailedCopyLeavesTheLocalBackupAndAFixedCode(t *testing.T) {
	cut := func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
		conn, _, err := http.NewResponseController(w).Hijack()
		if err == nil {
			conn.Close()
		}
		return true
	}
	on := func(method string, then func(http.ResponseWriter)) func(http.ResponseWriter, *http.Request, []byte) bool {
		return func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
			if r.Method != method {
				return false
			}
			then(w)
			return true
		}
	}
	for name, tt := range map[string]struct {
		code  string
		fault func(*remoteWorld)
	}{
		"wrong secret": {"s3_access_denied", func(w *remoteWorld) {
			w.exec("UPDATE backup_settings SET s3_secret_enc = ?", w.s.Key.Seal(secrets.S3Secret(), []byte("WRONGSECRET")))
		}},
		"forbidden": {"s3_access_denied", func(w *remoteWorld) {
			w.fake.SetFault(on("PUT", func(w http.ResponseWriter) { w.WriteHeader(403) }))
		}},
		"no bucket": {"s3_bucket_not_found", func(w *remoteWorld) { w.exec("UPDATE backup_settings SET s3_bucket = 'nothing-here'") }},
		"the hub clock is 20 minutes off": {"s3_clock_skew", func(w *remoteWorld) {
			w.fake.Now = func() time.Time { return w.clock.Now().Add(20 * time.Minute) }
		}},
		"busy": {"s3_http_5xx", func(w *remoteWorld) {
			w.fake.SetFault(on("PUT", func(w http.ResponseWriter) { testkit.S3Error(w, 503, "SlowDown") }))
		}},
		"the connection drops": {"s3_connect_failed", func(w *remoteWorld) { w.fake.SetFault(cut) }},
		"says ok and keeps nothing": {"s3_not_stored", func(w *remoteWorld) {
			w.fake.SetFault(on("PUT", func(w http.ResponseWriter) {}))
		}},
		"says ok and keeps a part": {"s3_not_stored", func(w *remoteWorld) {
			w.fake.SetFault(func(_ http.ResponseWriter, r *http.Request, body []byte) bool {
				if r.Method != "PUT" {
					return false
				}
				w.fake.Put(strings.TrimPrefix(r.URL.Path, "/"+w.fake.Bucket+"/"), body[:len(body)/2])
				return true
			})
		}},
		"a login page for every answer": {"s3_bad_response", func(w *remoteWorld) {
			w.fake.SetFault(func(w http.ResponseWriter, _ *http.Request, _ []byte) bool {
				io.WriteString(w, "<html>sign in</html>")
				return true
			})
		}},
		"nothing listens": {"s3_connect_failed", func(w *remoteWorld) { w.exec("UPDATE backup_settings SET s3_endpoint = 'http://127.0.0.1:1'") }},
		"a metadata address": {"s3_blocked_target", func(w *remoteWorld) {
			w.exec("UPDATE backup_settings SET s3_endpoint = 'http://169.254.169.254'")
		}},
		"the key is for another master key": {"s3_secret_needs_reentry", func(w *remoteWorld) {
			other, err := secrets.Create(context.Background(), w.t.TempDir())
			w.must(err)
			w.s.Key = other
		}},
		"marked for re-entry": {"s3_secret_needs_reentry", func(w *remoteWorld) { w.exec("UPDATE backup_settings SET s3_needs_reentry = 1") }},
	} {
		t.Run(name, func(t *testing.T) {
			w := newRemote(t)
			good := w.made()
			tt.fault(w)
			before := w.fake.Keys()
			if err := w.ship(); err == nil {
				t.Fatal("no error")
			}
			status, _, failure := w.remote(good.ID)
			if status != "failed" || failure != tt.code {
				t.Fatalf("%s %s, want %s", status, failure, tt.code)
			}
			if got := scalar[string](w.world, "SELECT last_error FROM backup_settings"); got != tt.code {
				t.Fatal("last_error", got)
			}
			if w.last().Status != "ok" {
				t.Fatal("the local backup", w.last().Status)
			}
			w.laws()
			if len(w.deletes()) != 0 || name != "says ok and keeps a part" && !slices.Equal(w.fake.Keys(), before) {
				t.Fatal(w.fake.Keys())
			}
			for _, secret := range []string{testkit.S3SecretKey, "WRONGSECRET", "AWS4-HMAC"} {
				if strings.Contains(w.log.String(), secret) {
					t.Fatal("logged", w.log.String())
				}
			}
		})
	}
}

func TestFR_BACKUP_05_TheNextGoodTryClearsTheError(t *testing.T) {
	w := newRemote(t)
	run := w.made()
	w.fake.SetFault(func(w http.ResponseWriter, _ *http.Request, _ []byte) bool { w.WriteHeader(500); return true })
	if w.ship() == nil {
		t.Fatal("no error")
	}
	w.fake.SetFault(nil)
	w.must(w.ship())
	if status, key, failure := w.remote(run.ID); status != "ok" || key == "" || failure != "" {
		t.Fatal(status, key, failure)
	}
	if got := scalar[string](w.world, "SELECT coalesce(last_error, '') || coalesce(last_error_at, '') FROM backup_settings"); got != "" {
		t.Fatal("still shown:", got)
	}
	w.exec("UPDATE backup_settings SET last_error = 'disk_full', last_error_at = 1")
	w.sent()
	if got := scalar[string](w.world, "SELECT last_error FROM backup_settings"); got != "disk_full" {
		t.Fatal("a copy that works says nothing about the backup folder:", got)
	}
}

func onlyPut(then func(http.ResponseWriter)) func(http.ResponseWriter, *http.Request, []byte) bool {
	return func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
		if r.Method != http.MethodPut {
			return false
		}
		then(w)
		return true
	}
}

func TestFR_BACKUP_05_ACopyThatIsAlreadyThereIsNotSentAgain(t *testing.T) {
	w := newRemote(t)
	run := w.sent()
	w.exec("UPDATE backup_runs SET s3_status = 'failed'")
	w.must(w.ship())
	if status, _, _ := w.remote(run.ID); status != "ok" || w.puts() != 1 {
		t.Fatal(status, w.puts())
	}
}

func TestFR_BACKUP_05_ARefusedKeyIsFoundBeforeTheArchiveIsSent(t *testing.T) {
	w := newRemote(t)
	w.made()
	w.exec("UPDATE backup_settings SET s3_secret_enc = ?", w.s.Key.Seal(secrets.S3Secret(), []byte("WRONGSECRET")))
	if err := w.ship(); err == nil || w.puts() != 0 {
		t.Fatal(err, w.puts())
	}
}

func TestFR_BACKUP_05_ChangingTheTargetStopsTheUploadThatIsGoing(t *testing.T) {
	w := newRemote(t)
	run := w.made()
	started := make(chan struct{})
	w.fake.SetFault(func(_ http.ResponseWriter, r *http.Request, _ []byte) bool {
		if r.Method != http.MethodPut {
			return false
		}
		close(started)
		select {
		case <-r.Context().Done():
		case <-time.After(15 * time.Second):
		}
		return true
	})
	done := make(chan error, 1)
	go func() { done <- w.ship() }()
	<-started
	w.exec("UPDATE backup_settings SET s3_enabled = 0")
	w.s.Redirect()
	select {
	case err := <-done:
		w.must(err)
	case <-time.After(10 * time.Second):
		t.Fatal("the upload goes on")
	}
	if status, _, failure := w.remote(run.ID); status != "none" || failure != "" || len(w.fake.Keys()) != 0 {
		t.Fatal(status, failure, w.fake.Keys())
	}
}

func TestFR_BACKUP_05_ACopyThatEndsAfterTheDestinationMovedSaysNothingAboutTheNewOne(t *testing.T) {
	for name, ends := range map[string]string{"in success": "GET", "in failure": "PUT"} {
		t.Run(name, func(t *testing.T) {
			w := newRemote(t)
			w.exec("UPDATE backup_settings SET keep_count = 1")
			w.sent()
			run := w.made()
			lists := 0
			w.fake.SetFault(func(rw http.ResponseWriter, r *http.Request, _ []byte) bool {
				if r.Method == "GET" {
					lists++
				}
				if r.Method != ends || r.Method == "GET" && lists < 2 {
					return false
				}
				w.exec("UPDATE backup_settings SET s3_prefix = 'new'")
				if ends == "PUT" {
					rw.WriteHeader(500)
					return true
				}
				return false
			})
			w.ship()
			if status, _, failure := w.remote(run.ID); status != "none" || failure != "" {
				t.Fatal(status, failure)
			}
			if got := w.deletes(); len(got) != 0 {
				t.Fatal("the old place lost a copy", got)
			}
			if got := scalar[string](w.world, "SELECT coalesce(last_error, '') FROM backup_settings"); got != "" {
				t.Fatal(got)
			}
			w.fake.SetFault(nil)
			w.must(w.ship())
			if status, key, _ := w.remote(run.ID); status != "ok" || !strings.HasPrefix(key, "new/") {
				t.Fatal(status, key)
			}
		})
	}
}

func TestFR_BACKUP_05_StoppingAnUploadStopsTheReadingOfTheArchiveToo(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	body := rewindable(ctx, strings.NewReader("archive"))
	if got, err := io.ReadAll(body); err != nil || string(got) != "archive" {
		t.Fatal(string(got), err)
	}
	if _, err := body.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	cancel()
	if n, err := body.Read(make([]byte, 1)); n != 0 || !errors.Is(err, context.Canceled) {
		t.Fatal(n, err)
	}
}

func TestFR_BACKUP_05_FR_BACKUP_09_AnArchiveThatIsNotWhatWasRecordedIsNotSentAndIsMarkedBad(t *testing.T) {
	for name, damage := range map[string]func([]byte) []byte{
		"cut short":            func(data []byte) []byte { return data[:len(data)/2] },
		"one byte of the same": func(data []byte) []byte { data[len(data)/2] ^= 1; return data },
		"another archive":      func(data []byte) []byte { return bytes.Repeat([]byte("x"), len(data)) },
	} {
		for _, there := range []string{"not yet in the bucket", "with an object of its size already there"} {
			t.Run(name+", "+there, func(t *testing.T) {
				w := newRemote(t)
				good := w.made()
				bad := w.made()
				path := w.s.resolve(*bad.LocalPath)
				data, err := os.ReadFile(path)
				w.must(err)
				data = damage(data)
				w.must(os.WriteFile(path, data, 0o600))
				if there != "not yet in the bucket" {
					if name != "cut short" {
						t.Skip("the size is as recorded")
					}
					w.fake.Put(w.keyOf(bad), data)
				}
				if err := w.ship(); err == nil || w.puts() != 0 {
					t.Fatal(err, w.puts())
				}
				status, _, failure := w.remote(bad.ID)
				if status != "failed" || failure != "verify_failed" {
					t.Fatal(status, failure)
				}
				if got := scalar[string](w.world, "SELECT last_error || coalesce((SELECT verified_at FROM backup_runs WHERE id = ?), '') FROM backup_settings", bad.ID); got != "s3_archive_damaged" {
					t.Fatal(got)
				}
				w.must(w.ship())
				if status, key, _ := w.remote(good.ID); status != "ok" || key != w.keyOf(good) {
					t.Fatal("the last good one was not sent:", status, key)
				}
			})
		}
	}
}

func TestFR_BACKUP_05_AnArchiveTheDiskWillNotGiveIsSaidSoAndNotMarkedBad(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads any file")
	}
	w := newRemote(t)
	run := w.made()
	path := w.s.resolve(*run.LocalPath)
	w.must(os.Chmod(path, 0))
	t.Cleanup(func() { os.Chmod(path, 0o600) })
	if err := w.ship(); err == nil || w.puts() != 0 {
		t.Fatal(err, w.puts())
	}
	if status, _, failure := w.remote(run.ID); status != "failed" || failure != "s3_archive_unreadable" {
		t.Fatal(status, failure)
	}
	if got := scalar[string](w.world, "SELECT last_error FROM backup_settings"); got != "s3_archive_unreadable" {
		t.Fatal(got)
	}
	w.must(os.Chmod(path, 0o600))
	w.must(w.ship())
	if status, _, failure := w.remote(run.ID); status != "ok" || failure != "" {
		t.Fatal(status, failure)
	}
}

func TestFR_BACKUP_05_AnArchiveThatHoldsAnotherDatabaseThanRecordedIsNotSent(t *testing.T) {
	w := newRemote(t)
	run := w.made()
	w.exec("UPDATE backup_runs SET sha256 = ? WHERE id = ?", strings.Repeat("a", 64), run.ID)
	if err := w.ship(); err == nil || w.puts() != 0 {
		t.Fatal(err, w.puts())
	}
	if status, _, failure := w.remote(run.ID); status != "failed" || failure != "verify_failed" {
		t.Fatal(status, failure)
	}
}

func (w *remoteWorld) waitFor(what string, done func() bool) {
	w.t.Helper()
	for limit := time.Now().Add(10 * time.Second); !done(); time.Sleep(time.Millisecond) {
		if time.Now().After(limit) {
			w.t.Fatal("never:", what, w.fake.Requests(), w.log.String())
		}
	}
}

func (w *remoteWorld) puts() (n int) {
	for _, request := range w.fake.Requests() {
		if strings.HasPrefix(request, "PUT ") {
			n++
		}
	}
	return n
}

func (w *remoteWorld) running() (step func(time.Duration)) {
	w.t.Helper()
	select {
	case <-w.s.again:
	default:
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	timers := &counting{Fake: w.clock}
	go func() { defer close(done); w.s.upload(ctx, timers) }()
	w.t.Cleanup(func() { cancel(); <-done })
	armed := func(n int64) { w.waitFor("the upload loop to wait", func() bool { return timers.calls.Load() >= n }) }
	armed(1)
	return func(d time.Duration) {
		w.t.Helper()
		n := timers.calls.Load()
		w.clock.Advance(d)
		armed(n + 1)
	}
}

func TestFR_BACKUP_05_AFailedCopyIsTriedAgainLaterAndLaterAndSoonerAfterAChange(t *testing.T) {
	w := newRemote(t)
	w.made()
	w.fake.SetFault(onlyPut(func(w http.ResponseWriter) { w.WriteHeader(500) }))
	step := w.running()
	step(tick)
	for i, pause := range []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 16 * time.Minute,
		32 * time.Minute, time.Hour, time.Hour} {
		tries := w.puts()
		if tries != i+1 {
			t.Fatal("tries", tries, "want", i+1)
		}
		step(pause - tick)
		if w.puts() != tries {
			t.Fatal("tried before", pause)
		}
		step(tick)
	}
	n := w.puts()
	w.s.Retry()
	w.waitFor("a try right after a change", func() bool { return w.puts() == n+1 })
}

func TestFR_BACKUP_05_RetryAfterIsHonoured(t *testing.T) {
	w := newRemote(t)
	run := w.made()
	w.fake.SetFault(onlyPut(func(w http.ResponseWriter) {
		w.Header().Set("Retry-After", "600")
		testkit.S3Error(w, 503, "SlowDown")
	}))
	step := w.running()
	step(tick)
	w.fake.SetFault(nil)
	step(10*time.Minute - tick)
	if w.puts() != 1 {
		t.Fatal("tried too early", w.puts())
	}
	step(tick)
	if status, _, _ := w.remote(run.ID); status != "ok" || w.puts() != 2 {
		t.Fatal(status, w.puts())
	}
}

func TestFR_BACKUP_05_TheRunningServiceCopiesEachBackupAndTheOneFromBeforeAnUpgrade(t *testing.T) {
	w := newRemote(t)
	w.must(w.s.PreUpgrade(context.Background()))
	pre := w.last()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	timers := &counting{Fake: w.clock}
	go func() { defer close(done); w.s.Run(ctx, timers) }()
	defer func() { cancel(); <-done }()
	w.waitFor("both loops to wait", func() bool { return timers.calls.Load() >= 2 })
	w.clock.Advance(tick)
	w.waitFor("the backup before the upgrade to arrive", func() bool { status, _, _ := w.remote(pre.ID); return status == "ok" })
}

type blocking struct {
	Outbound
	entered, release chan struct{}
}

func (h blocking) Do(req *http.Request, _ netguard.Options) (*http.Response, error) {
	close(h.entered)
	<-h.release
	return nil, req.Context().Err()
}

func TestFR_BACKUP_05_ABackupIsSentWithoutWaitingForATickAndAStopWaitsForTheUpload(t *testing.T) {
	w := newRemote(t)
	w.exec("INSERT INTO users (id, email, display_name, role, created_via) VALUES ('usr_00000000000000000000000000', 'ada@example.test', 'Ada', 'admin', 'cli')")
	h := blocking{w.s.Outbound, make(chan struct{}), make(chan struct{})}
	w.s.Outbound = h
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stopped := make(chan struct{})
	timers := &counting{Fake: w.clock}
	go func() { defer close(stopped); w.s.Run(ctx, timers) }()
	w.waitFor("both loops to wait", func() bool { return timers.calls.Load() >= 2 })
	_, err := w.s.Start(ctx, "usr_00000000000000000000000000", nil)
	w.must(err)
	select {
	case <-h.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the new backup waits for a tick")
	}
	cancel()
	select {
	case <-stopped:
		t.Fatal("stopped while an upload was going")
	case <-time.After(100 * time.Millisecond):
	}
	close(h.release)
	<-stopped
}

func TestFR_BACKUP_05_TheCopyFromBeforeAnUpgradeRemovesNothing(t *testing.T) {
	w := newRemote(t)
	w.exec("UPDATE backup_settings SET keep_count = 1")
	w.sent()
	w.clock.Advance(time.Hour)
	w.must(w.s.PreUpgrade(context.Background()))
	w.exec("UPDATE backup_settings SET keep_count = 2")
	w.sent()
	w.exec("UPDATE backup_settings SET keep_count = 1")
	w.clock.Advance(time.Hour)
	w.must(w.s.PreUpgrade(context.Background()))
	w.must(w.ship())
	if got := w.deletes(); len(got) != 0 {
		t.Fatal("deleted", got)
	}
}

type lookups struct {
	Outbound
	hosts *[]string
}

func (l lookups) Resolve(_ context.Context, host string) ([]netip.Addr, error) {
	*l.hosts = append(*l.hosts, host)
	return nil, nil
}

func (l lookups) Dial(_ context.Context, address string) (net.Conn, error) {
	*l.hosts = append(*l.hosts, address)
	return nil, context.DeadlineExceeded
}

func TestFR_BACKUP_05_TestTargetLooksUpTheHostTheCopyGoesTo(t *testing.T) {
	w := newRemote(t)
	var hosts []string
	w.s.Outbound = lookups{w.s.Outbound, &hosts}
	target := Target{}
	target.Endpoint, target.Name = "https://s3.example.test", "hw-backups"
	w.s.ProbeRemote(context.Background(), target)
	target.PathStyle = true
	w.s.ProbeRemote(context.Background(), target)
	if want := []string{"hw-backups.s3.example.test", "hw-backups.s3.example.test:443", "s3.example.test", "s3.example.test:443"}; !slices.Equal(hosts, want) {
		t.Fatal(hosts)
	}
}

func TestFR_BACKUP_05_StoppedAtAnyRequestTheNextTryFinishesTheJob(t *testing.T) {
	for stop := range 10 {
		w := newRemote(t)
		w.exec("UPDATE backup_settings SET keep_count = 1")
		first := w.sent()
		second := w.made()
		ctx, cancel := context.WithCancel(context.Background())
		seen := 0
		w.fake.SetFault(func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
			if seen++; seen != stop+1 {
				return false
			}
			cancel()
			<-r.Context().Done()
			return true
		})
		w.s.ship(ctx)
		cancel()
		w.fake.SetFault(nil)
		w.must(w.ship())
		third := w.sent()
		if keys := w.fake.Keys(); !slices.Equal(keys, []string{w.keyOf(third)}) {
			t.Fatalf("stopped at request %d: %v (%s %s %s)", stop, keys, first.ID, second.ID, third.ID)
		}
	}
}

func TestFR_BACKUP_05_3_RetentionInTheBucketRemovesOnlyWhatThisHubPutThere(t *testing.T) {
	w := newRemote(t)
	w.exec("UPDATE backup_settings SET keep_count = 2")
	others := []string{
		"hw/backup-20200101T000000Z-ffffffff.tar.gz",
		"hw/backup-20200101T000000Z-00112233.tar.gz",
		"hw/backup-20200101T000000Z-00112233.tar.gz.bak",
		"hw/notes.txt",
		"hw/sub/backup-20200101T000000Z-00112233.tar.gz",
		"backup-20200101T000000Z-00112233.tar.gz",
		"else/backup-20200101T000000Z-00112233.tar.gz",
	}
	for i := range 1200 {
		others = append(others, "hw/backup-20300101T000000Z-ffffffff-"+strings.Repeat("9", 1+i%3)+"-"+time.Duration(i).String()+".tar.gz")
	}
	for _, key := range others {
		w.fake.Put(key, []byte("somebody else"))
	}
	var runs []storeconfig.BackupRun
	for range 5 {
		runs = append(runs, w.sent())
	}
	for _, key := range others {
		if _, ok := w.fake.Object(key); !ok {
			t.Fatal("removed", key)
		}
	}
	want := []string{w.keyOf(runs[0]), w.keyOf(runs[1]), w.keyOf(runs[2])}
	if got := w.deletes(); !slices.Equal(got, want) {
		t.Fatal("deleted", got)
	}
	for i, run := range runs {
		status, key, _ := w.remote(run.ID)
		if status != "ok" || (key == "") != (i < 3) {
			t.Fatal(i, status, key)
		}
	}
}

func TestFR_BACKUP_05_OnlyObjectsThatAreStillWholeCount(t *testing.T) {
	w := newRemote(t)
	w.exec("UPDATE backup_settings SET keep_count = 2")
	a, b := w.sent(), w.sent()
	w.fake.Put(w.keyOf(b), []byte("cut"))
	c := w.sent()
	if got := w.deletes(); len(got) != 0 {
		t.Fatal("deleted", got)
	}
	d := w.sent()
	if got := w.deletes(); !slices.Equal(got, []string{w.keyOf(a)}) {
		t.Fatal("deleted", got, a.ID, b.ID, c.ID, d.ID)
	}
}

func TestFR_BACKUP_05_ARecordWithAKeyThisHubWouldNotWriteIsLeftAlone(t *testing.T) {
	w := newRemote(t)
	w.exec("UPDATE backup_settings SET keep_count = 1")
	a, b, c := w.sent(), w.made(), w.made()
	foreign := "hw/backup-20200101T000000Z-ffffffff.tar.gz"
	elsewhere := "old/" + filepath.Base(*c.LocalPath)
	for id, key := range map[string]string{b.ID: foreign, c.ID: elsewhere} {
		w.exec("UPDATE backup_runs SET s3_key = ?, size_bytes = 1 WHERE id = ?", key, id)
		w.fake.Put(key, []byte("x"))
	}
	w.sent()
	if got := w.deletes(); !slices.Equal(got, []string{w.keyOf(a)}) {
		t.Fatal("deleted", got)
	}
}

func TestFR_BACKUP_05_TwoHubsInOneBucketKeepOutOfEachOthersWay(t *testing.T) {
	a, b := newRemote(t), newRemote(t)
	b.exec("UPDATE hub_settings SET instance_id = 'ffeeddccbbaa99887766554433221100'")
	b.fake = a.fake
	b.exec("UPDATE backup_settings SET s3_endpoint = ?", a.fake.URL)
	for _, w := range []*remoteWorld{a, b} {
		w.exec("UPDATE backup_settings SET keep_count = 1")
	}
	for range 3 {
		for _, w := range []*remoteWorld{a, b} {
			a.fake.Now = w.clock.Now
			w.sent()
		}
	}
	keys := a.fake.Keys()
	if len(keys) != 2 || !strings.Contains(keys[0]+keys[1], "00112233") || !strings.Contains(keys[0]+keys[1], "ffeeddcc") {
		t.Fatal(keys)
	}
}

func TestFR_BACKUP_05_ARefusedDeleteKeepsTheCopyAndSaysSo(t *testing.T) {
	w := newRemote(t)
	w.exec("UPDATE backup_settings SET keep_count = 1")
	a := w.sent()
	w.fake.SetFault(func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
		if r.Method != "DELETE" {
			return false
		}
		testkit.S3Error(w, 403, "AccessDenied")
		return true
	})
	b := w.sent()
	if status, _, failure := w.remote(b.ID); status != "ok" || failure != "" {
		t.Fatal(status, failure)
	}
	if got := scalar[string](w.world, "SELECT last_error FROM backup_settings"); got != "s3_retention_access_denied" {
		t.Fatal(got)
	}
	if _, key, _ := w.remote(a.ID); key == "" || len(w.fake.Keys()) != 2 {
		t.Fatal("forgotten", w.fake.Keys())
	}
	w.fake.SetFault(nil)
	c := w.sent()
	if keys := w.fake.Keys(); !slices.Equal(keys, []string{w.keyOf(c)}) {
		t.Fatal(keys)
	}
}

func TestFR_BACKUP_05_ABackupThatFailedVerifyIsNotSentAndStaysMarked(t *testing.T) {
	w := newRemote(t)
	a, b := w.made(), w.made()
	w.must(w.db.Hostwatch.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
		return storeconfig.RecordVerification(context.Background(), tx, b.ID, false, w.clock.Now().Unix())
	}))
	w.must(w.ship())
	if keys := w.fake.Keys(); !slices.Equal(keys, []string{w.keyOf(a)}) {
		t.Fatal(keys)
	}
	w.must(w.db.Hostwatch.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
		to, err := storeconfig.ReadS3Target(context.Background(), tx)
		if err != nil {
			return err
		}
		if err := storeconfig.S3Failed(context.Background(), tx, b.ID, to, "s3_timeout", 1); err != nil {
			return err
		}
		_, err = storeconfig.S3Sent(context.Background(), tx, b.ID, to)
		return err
	}))
	if _, _, failure := w.remote(b.ID); failure != "verify_failed" {
		t.Fatal(failure)
	}
}

func TestFR_BACKUP_05_AGoodVerifyKeepsTheReasonTheCopyFailed(t *testing.T) {
	w := newRemote(t)
	run := w.made()
	w.exec("UPDATE backup_runs SET s3_status = 'failed', error = 's3_timeout' WHERE id = ?", run.ID)
	verified, err := w.s.Verify(context.Background(), run)
	w.must(err)
	if _, _, failure := w.remote(run.ID); !verified.OK || failure != "s3_timeout" {
		t.Fatal(verified, failure)
	}
}

func TestFR_BACKUP_05_ANameThatIsStillInTheBucketIsNotUsedAgain(t *testing.T) {
	w := newRemote(t)
	a := w.sent()
	w.exec("UPDATE backup_runs SET local_path = NULL")
	w.must(os.Remove(w.s.resolve(*a.LocalPath)))
	w.must(w.backup())
	if b := w.last(); filepath.Base(*b.LocalPath) == filepath.Base(*a.LocalPath) {
		t.Fatal("the name of an object in the bucket was taken again", *b.LocalPath)
	}
}

func codes(steps []Step) string {
	var out []string
	for _, step := range steps {
		out = append(out, step.Name+"="+step.Code)
	}
	return strings.Join(out, " ")
}

func TestFR_BACKUP_05_3_TestTargetSaysWhichStepFails(t *testing.T) {
	only := func(method, query, code string) func(http.ResponseWriter, *http.Request, []byte) bool {
		return func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
			if r.Method != method || (query != "") != r.URL.Query().Has("list-type") {
				return false
			}
			testkit.S3Error(w, 403, code)
			return true
		}
	}
	for name, tt := range map[string]struct {
		want  string
		fault func(http.ResponseWriter, *http.Request, []byte) bool
		edit  func(*Target)
	}{
		"all good":  {"resolve= connect= write= read= delete=", nil, nil},
		"no write":  {"resolve= connect= write=access_denied", only("PUT", "", "AccessDenied"), nil},
		"no read":   {"resolve= connect= write= read=access_denied delete=", only("GET", "", "AccessDenied"), nil},
		"no list":   {"resolve= connect= write= read=access_denied delete=", only("GET", "list", "AccessDenied"), nil},
		"no delete": {"resolve= connect= write= read= delete=access_denied", only("DELETE", "", "AccessDenied"), nil},
		"other bytes": {"resolve= connect= write= read=not_stored delete=", func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
			if r.Method != "GET" || r.URL.Query().Has("list-type") {
				return false
			}
			w.Header().Set("Content-Length", "16")
			io.WriteString(w, "hostwatch PROBE\n")
			return true
		}, nil},
		"not in the list": {"resolve= connect= write= read=not_stored delete=", func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
			if !r.URL.Query().Has("list-type") {
				return false
			}
			io.WriteString(w, "<ListBucketResult></ListBucketResult>")
			return true
		}, nil},
		"no such name":   {"resolve=dns_failed", nil, func(tg *Target) { tg.Endpoint = "http://nothing.invalid" }},
		"nothing there":  {"resolve= connect=connect_failed", nil, func(tg *Target) { tg.Endpoint = "http://127.0.0.1:1" }},
		"metadata":       {"resolve=blocked_target", nil, func(tg *Target) { tg.Endpoint = "http://169.254.169.254" }},
		"broken address": {"resolve=failed", nil, func(tg *Target) { tg.Endpoint = "::" }},
	} {
		t.Run(name, func(t *testing.T) {
			w := newRemote(t)
			w.fake.SetFault(tt.fault)
			target := Target{Prefix: "hw/"}
			target.Endpoint, target.Name, target.Region, target.PathStyle = w.fake.URL, w.fake.Bucket, testkit.S3Region, true
			target.AccessKey, target.SecretKey = testkit.S3AccessKey, testkit.S3SecretKey
			if tt.edit != nil {
				tt.edit(&target)
			}
			if got := codes(w.s.ProbeRemote(context.Background(), target)); got != tt.want {
				t.Fatalf("%s, want %s", got, tt.want)
			}
			if left := w.fake.Keys(); name != "no delete" && len(left) != 0 {
				t.Fatal("left behind", left)
			}
			if name == "all good" && !strings.HasPrefix(w.fake.Requests()[0], "PUT /hw-backups/hw/hostwatch-probe-") {
				t.Fatal(w.fake.Requests())
			}
		})
	}
}

func TestFR_BACKUP_05_TestTargetRemovesItsProbeAlsoWhenReadingItRanOutOfTime(t *testing.T) {
	old := probeBudget
	probeBudget = 2 * time.Second
	t.Cleanup(func() { probeBudget = old })
	w := newRemote(t)
	w.fake.SetFault(func(_ http.ResponseWriter, r *http.Request, _ []byte) bool {
		if r.Method != http.MethodGet {
			return false
		}
		<-r.Context().Done()
		return true
	})
	target := Target{}
	target.Endpoint, target.Name, target.Region, target.PathStyle = w.fake.URL, w.fake.Bucket, testkit.S3Region, true
	target.AccessKey, target.SecretKey = testkit.S3AccessKey, testkit.S3SecretKey
	if got := codes(w.s.ProbeRemote(context.Background(), target)); got != "resolve= connect= write= read=timeout delete=" {
		t.Fatal(got)
	}
	if left := w.fake.Keys(); len(left) != 0 {
		t.Fatal("left behind", left)
	}
}

func TestFR_BACKUP_05_TestTargetRemovesItsProbeAlsoWhenTheAnswerToTheWriteIsLost(t *testing.T) {
	w := newRemote(t)
	w.fake.SetFault(func(rw http.ResponseWriter, r *http.Request, body []byte) bool {
		if r.Method != http.MethodPut {
			return false
		}
		w.fake.Put(strings.TrimPrefix(r.URL.Path, "/"+w.fake.Bucket+"/"), body)
		rw.WriteHeader(500)
		return true
	})
	target := Target{}
	target.Endpoint, target.Name, target.Region, target.PathStyle = w.fake.URL, w.fake.Bucket, testkit.S3Region, true
	target.AccessKey, target.SecretKey = testkit.S3AccessKey, testkit.S3SecretKey
	if got := codes(w.s.ProbeRemote(context.Background(), target)); got != "resolve= connect= write=http_5xx" {
		t.Fatal(got)
	}
	if left := w.fake.Keys(); len(left) != 0 {
		t.Fatal("left behind", left)
	}
}

func TestFR_BACKUP_05_TestTargetForTheLocalFolder(t *testing.T) {
	w := newRemote(t)
	steps, err := w.s.ProbeFolder(context.Background())
	w.must(err)
	if got := codes(steps); got != "write= read= delete=" || len(files(t, w.folder())) != 0 {
		t.Fatal(got, files(t, w.folder()))
	}
	disk := t.TempDir()
	w.exec("UPDATE backup_settings SET local_dir = ?", disk)
	steps, err = w.s.ProbeFolder(context.Background())
	w.must(err)
	if got := codes(steps); got != "write=folder_missing" {
		t.Fatal(got)
	}
	w.exec("UPDATE backup_settings SET local_dir = ?", filepath.Join(disk, "gone"))
	steps, err = w.s.ProbeFolder(context.Background())
	w.must(err)
	if got := codes(steps); got != "write=folder_missing" {
		t.Fatal(got)
	}
}
