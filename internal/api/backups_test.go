package api

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/backup"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/httpx"
	"github.com/18cygnus/hostwatch/internal/ids"
	"github.com/18cygnus/hostwatch/internal/secrets"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

type backupWorld struct {
	*world
	backups       *backup.Service
	config        string
	key           secrets.Key
	admin, viewer cred
	mu            sync.Mutex
	events        []string
}

type armed struct {
	*clock.Fake
	once  sync.Once
	ready chan struct{}
}

func (a *armed) After(d time.Duration) <-chan time.Time {
	a.once.Do(func() { close(a.ready) })
	return a.Fake.After(d)
}

func newBackupWorld(t *testing.T) *backupWorld {
	t.Helper()
	w := &backupWorld{world: newWorld(t, hubURL), config: t.TempDir()}
	w.exec(t, "UPDATE hub_settings SET instance_id = '00112233445566778899aabbccddeeff'")
	var err error
	if w.key, err = secrets.Create(t.Context(), t.TempDir()); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(lockedWriter{w.logs, make(chan struct{}, 1)}, nil))
	w.backups = backup.New(w.db.Hostwatch, w.dbDir, w.clock, log)
	publish := func(name string, _ any) {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.events = append(w.events, name)
	}
	w.backups.Changed = func() { publish("hub.status_changed", nil) }
	w.backups.Key, w.backups.Outbound = w.key, testkit.Guard()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	timers := &armed{Fake: testkit.NewClock(), ready: make(chan struct{})}
	go func() { defer close(done); w.backups.Run(ctx, timers) }()
	<-timers.ready
	t.Cleanup(func() { cancel(); <-done })
	handlers := AccountHandlers(w.auth, w.clock, log)
	maps.Copy(handlers, BackupHandlers(w.db, w.backups, w.key, testkit.Guard(), w.config, func(string) (string, bool) { return "", false }, publish, w.clock, log))
	w.handler = w.serve(log, handlers)
	w.admin, w.viewer = w.people(t)
	return w
}

func (w *backupWorld) published() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.events)
}

func (w *backupWorld) as(t *testing.T, c cred, method, path, url, body string, status int) *httptest.ResponseRecorder {
	t.Helper()
	w.clock.Advance(time.Minute)
	if url == "" {
		url = path
	}
	rec := w.call(t, path, request{method: method, url: url, body: body, as: c})
	if rec.Code != status {
		t.Fatalf("%s %s %s as %s: got %d %s, want %d", method, url, body, c.name, rec.Code, rec.Body, status)
	}
	return rec
}

func (w *backupWorld) do_(t *testing.T, method, path, url, body string, status int) *httptest.ResponseRecorder {
	t.Helper()
	return w.as(t, w.admin, method, path, url, body, status)
}

func (w *backupWorld) item(t *testing.T, id string) backupView {
	t.Helper()
	return into[backupView](t, w.do_(t, "GET", "/api/v1/backups/{backup_id}", "/api/v1/backups/"+id, "", 200), 200)
}

func (w *backupWorld) finished(t *testing.T, id string) backupView {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(2 * time.Millisecond) {
		got := w.strings(t, "SELECT status FROM backup_runs WHERE id = '"+id+"'")
		if len(got) == 1 && got[0] != "running" {
			return w.item(t, id)
		}
		if time.Now().After(deadline) {
			t.Fatal("the backup never finished")
		}
	}
}

func (w *backupWorld) backUp(t *testing.T) backupView {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(2 * time.Millisecond) {
		w.clock.Advance(time.Minute)
		rec := w.call(t, "/api/v1/backups", request{method: "POST", url: "/api/v1/backups", as: w.admin})
		if rec.Code == 202 {
			started := into[backupView](t, rec, 202)
			return w.finished(t, started.ID)
		}
		if rec.Code != 409 || time.Now().After(deadline) {
			t.Fatal(rec.Code, rec.Body)
		}
	}
}

func (w *backupWorld) archive(run backupView) string {
	return filepath.Join(w.dbDir, "backups", "backup-"+run.StartedAt.Format("20060102T150405Z")+"-00112233.tar.gz")
}

func (w *backupWorld) audits(t *testing.T, action string) []string {
	t.Helper()
	return w.strings(t, "SELECT actor_label || ' ' || coalesce(target_type, '') || ' ' || coalesce(target_id, '') || ' ' || outcome || ' ' || meta_json FROM audit_events WHERE action = '"+action+"' ORDER BY rowid")
}

func TestFR_BACKUP_06_1_3_FR_BACKUP_09_2_BackUpNowAppearsInTheList(t *testing.T) {
	w := newBackupWorld(t)
	w.exec(t, "UPDATE secret_meta SET master_key_id = '00112233aabbccdd'")
	empty := into[listPage[backupView]](t, w.do_(t, "GET", "/api/v1/backups", "", "", 200), 200)
	if empty.Items == nil || len(empty.Items) != 0 || empty.NextCursor != nil {
		t.Fatalf("%+v", empty)
	}
	before := w.published()
	rec := w.do_(t, "POST", "/api/v1/backups", "", "", 202)
	started := into[backupView](t, rec, 202)
	if started.Status != "running" || started.Trigger != "manual" || started.Downloadable || started.RequestedBy == nil ||
		started.RequestedBy.DisplayName != "admin" || started.FinishedAt != nil {
		t.Fatalf("%s", rec.Body)
	}
	got := w.finished(t, started.ID)
	if got.Status != "ok" || !got.Downloadable || got.SHA256 == nil || got.SizeBytes == nil || got.FinishedAt == nil ||
		got.MasterKeyID == nil || *got.MasterKeyID != "00112233aabbccdd" || got.S3Status != "none" || got.RequestedBy.DisplayName != "admin" {
		t.Fatalf("%+v", got)
	}
	info, err := os.Stat(w.archive(got))
	if err != nil || info.Size() != *got.SizeBytes {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(time.Second); w.published() == before; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the screen was not told")
		}
	}
	if audits := w.audits(t, "backup.run"); !slices.Equal(audits, []string{"ada@example.test backup " + got.ID + " ok {}"}) {
		t.Fatal(audits)
	}
	list := into[listPage[backupView]](t, w.do_(t, "GET", "/api/v1/backups", "", "", 200), 200)
	if len(list.Items) != 1 || list.Items[0].ID != got.ID {
		t.Fatalf("%+v", list)
	}
}

func TestFR_BACKUP_09_TheListIsPagedNewestFirst(t *testing.T) {
	w := newBackupWorld(t)
	var want []string
	for i := range 5 {
		id := "bkp_0000000000000000000000000" + string(rune('A'+i))
		w.exec(t, "INSERT INTO backup_runs (id, trigger, status, started_at, app_version, schema_version, error) VALUES (?, 'scheduled', 'failed', ?, 'v', 1, 'disk_full')", id, 100+i/2)
		want = append([]string{id}, want...)
	}
	var got []string
	url := "/api/v1/backups?limit=2"
	for range 5 {
		page := into[listPage[backupView]](t, w.do_(t, "GET", "/api/v1/backups", url, "", 200), 200)
		for _, item := range page.Items {
			got = append(got, item.ID)
		}
		if page.NextCursor == nil {
			break
		}
		url = "/api/v1/backups?limit=2&cursor=" + *page.NextCursor
	}
	if !slices.Equal(got, want) {
		t.Fatal(got)
	}
	for _, limit := range []string{"5", "6"} {
		if page := into[listPage[backupView]](t, w.do_(t, "GET", "/api/v1/backups", "/api/v1/backups?limit="+limit, "", 200), 200); page.NextCursor != nil || len(page.Items) != 5 {
			t.Fatal("a full page that is the last one names a next one", limit, len(page.Items), page.NextCursor)
		}
	}
	for _, bad := range []string{"cursor=NS5ub3Bl", "cursor=!!", "cursor=eA", "cursor=eC5ia3BfMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMEE", "limit=0", "limit=201", "limit=x"} {
		w.do_(t, "GET", "/api/v1/backups", "/api/v1/backups?"+bad, "", 400)
	}
}

func TestAC_API_25_FR_BACKUP_03_3_B1_11_ASecondBackUpNowIsRefusedWhileOneRuns(t *testing.T) {
	w := newBackupWorld(t)
	release := make(chan struct{})
	open := sync.OnceFunc(func() { close(release) })
	t.Cleanup(open)
	w.backups.Changed = func() { <-release }
	first := into[backupView](t, w.do_(t, "POST", "/api/v1/backups", "", "", 202), 202)
	w.finished(t, first.ID)
	rec := w.do_(t, "POST", "/api/v1/backups", "", "", 409)
	if code(rec) != "backup_in_progress" {
		t.Fatal(rec.Body)
	}
	open()
	if len(w.audits(t, "backup.run")) != 1 {
		t.Fatal("a refused run is audited as run")
	}
	w.backUp(t)
}

func TestFR_AUTH_11_FR_BACKUP_06_B1_09_WhoMayDoWhatWithBackups(t *testing.T) {
	w := newBackupWorld(t)
	read, write := w.tokenFor(t, w.admin, "read"), w.tokenFor(t, w.admin, "write")
	started := into[backupView](t, w.as(t, write, "POST", "/api/v1/backups", "", "", 202), 202)
	url := "/api/v1/backups/" + w.finished(t, started.ID).ID
	w.as(t, read, "POST", "/api/v1/backups", "", "", 403)
	w.as(t, read, "GET", "/api/v1/backups", "", "", 200)
	w.as(t, read, "GET", "/api/v1/backups/settings", "", "", 200)
	w.as(t, write, "POST", "/api/v1/backups/{backup_id}/verify", url+"/verify", "", 200)
	denied := w.denials(t)
	for _, c := range []cred{read, write} {
		if rec := w.as(t, c, "GET", "/api/v1/backups/{backup_id}/download", url+"/download", "", 403); code(rec) != "session_required" {
			t.Fatal(rec.Body)
		}
		if rec := w.as(t, c, "PATCH", "/api/v1/backups/settings", "", `{"keep_count":2}`, 403); code(rec) != "session_required" {
			t.Fatal(rec.Body)
		}
	}
	if w.denials(t) != denied+4 {
		t.Fatal("refusals are not audited")
	}
	for _, c := range []struct{ method, path, url, body string }{
		{"GET", "/api/v1/backups", "/api/v1/backups", ""},
		{"POST", "/api/v1/backups", "/api/v1/backups", ""},
		{"GET", "/api/v1/backups/{backup_id}", url, ""},
		{"GET", "/api/v1/backups/{backup_id}/download", url + "/download", ""},
		{"POST", "/api/v1/backups/{backup_id}/verify", url + "/verify", ""},
		{"GET", "/api/v1/backups/settings", "/api/v1/backups/settings", ""},
		{"PATCH", "/api/v1/backups/settings", "/api/v1/backups/settings", `{"enabled":false}`},
	} {
		w.as(t, w.viewer, c.method, c.path, c.url, c.body, 403)
		w.as(t, cred{name: "nobody"}, c.method, c.path, c.url, c.body, 401)
	}
}

func TestFR_BACKUP_06_2_FR_AUTH_11_3_AC_API_26_TheDownloadIsTheArchive(t *testing.T) {
	w := newBackupWorld(t)
	run := w.backUp(t)
	url := "/api/v1/backups/" + run.ID + "/download"
	rec := w.do_(t, "GET", "/api/v1/backups/{backup_id}/download", url, "", 200)
	onDisk, err := os.ReadFile(w.archive(run))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(onDisk)
	h := rec.Header()
	if !bytes.Equal(rec.Body.Bytes(), onDisk) || h.Get("X-Content-SHA256") != hex.EncodeToString(sum[:]) || h.Get("Cache-Control") != "no-store" ||
		h.Get("Content-Type") != "application/gzip" || h.Get("Content-Length") == "" ||
		h.Get("Content-Disposition") != `attachment; filename="`+filepath.Base(w.archive(run))+`"` ||
		!regexp.MustCompile(`^backup-`+run.StartedAt.Format("20060102T150405Z")+`-[0-9a-f]{8}\.tar\.gz$`).MatchString(filepath.Base(w.archive(run))) {
		t.Fatal(h)
	}
	if audits := w.audits(t, "backup.download"); !slices.Equal(audits, []string{"ada@example.test backup " + run.ID + " ok {}"}) {
		t.Fatal(audits)
	}
}

func TestFR_BACKUP_06_HeadSendsNoBody(t *testing.T) {
	w := newBackupWorld(t)
	run := w.backUp(t)
	rec := w.do(request{method: "HEAD", url: "/api/v1/backups/" + run.ID + "/download", as: w.admin})
	if rec.Code != 200 || rec.Body.Len() != 0 || rec.Header().Get("X-Content-SHA256") == "" {
		t.Fatal(rec.Code, rec.Body.Len())
	}
}

func TestFR_BACKUP_06_B1_09_DownloadsAreLimitedToFiveAnHour(t *testing.T) {
	w := newBackupWorld(t)
	run := w.backUp(t)
	url := "/api/v1/backups/" + run.ID + "/download"
	for range 5 {
		w.do_(t, "GET", "/api/v1/backups/{backup_id}/download", url, "", 200)
	}
	w.do_(t, "GET", "/api/v1/backups/{backup_id}/download", url, "", 429)
}

func TestFR_BACKUP_06_B1_09_RequestsThatServeNoArchiveLeaveTheDownloadQuotaWhole(t *testing.T) {
	w := newBackupWorld(t)
	run := w.backUp(t)
	download := "/api/v1/backups/{backup_id}/download"
	for _, header := range []map[string]string{{"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Mode": "navigate"}, {}} {
		for n := range 10 {
			rec := w.do(request{method: "GET", url: "/api/v1/backups/" + ids.New(ids.Backup, w.clock.Now()) + "/download", as: w.admin, header: header})
			if rec.Code != 404 {
				t.Fatal(header, n, rec.Code, rec.Body)
			}
		}
	}
	for left := 4; left >= 0; left-- {
		rec := w.do_(t, "GET", download, "/api/v1/backups/"+run.ID+"/download", "", 200)
		if h := rec.Header(); h.Get("RateLimit-Limit") != "5" || h.Get("RateLimit-Remaining") != strconv.Itoa(left) {
			t.Fatal(left, h)
		}
	}
	rec := w.do_(t, "GET", download, "/api/v1/backups/"+run.ID+"/download", "", 429)
	if rec.Header().Get("Retry-After") != "420" || code(rec) != "rate_limited" || len(w.audits(t, "backup.download")) != 5 {
		t.Fatal(rec.Header(), rec.Body)
	}
}

func TestFR_BACKUP_06_B1_09_NothingButAListedLocalArchiveIsServed(t *testing.T) {
	w := newBackupWorld(t)
	run := w.backUp(t)
	download := "/api/v1/backups/{backup_id}/download"
	gone := func(why string) {
		t.Helper()
		rec := w.do_(t, "GET", download, "/api/v1/backups/"+run.ID+"/download", "", 404)
		if code(rec) != "backup_not_local" {
			t.Fatal(why, rec.Body)
		}
		if got := w.item(t, run.ID); got.Downloadable {
			t.Fatal(why, "still shown as downloadable")
		}
		rec = w.do_(t, "POST", "/api/v1/backups/{backup_id}/verify", "/api/v1/backups/"+run.ID+"/verify", "", 404)
		if code(rec) != "backup_not_local" {
			t.Fatal(why, rec.Body)
		}
		w.clock.Advance(time.Hour)
	}
	secret := filepath.Join(w.dbDir, "secret")
	if err := os.WriteFile(secret, []byte("not for download"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"secret", "backups/../secret", "hostwatch.db"} {
		w.exec(t, "UPDATE backup_runs SET local_path = ?", path)
		gone(path)
	}
	real := "backups/" + filepath.Base(w.archive(run))
	w.exec(t, "UPDATE backup_runs SET local_path = ?", real)
	if err := os.Rename(w.archive(run), w.archive(run)+".aside"); err != nil {
		t.Fatal(err)
	}
	gone("removed")
	if err := os.Symlink(secret, w.archive(run)); err != nil {
		t.Fatal(err)
	}
	gone("a link to another file")
	if err := os.Rename(w.archive(run)+".aside", w.archive(run)); err != nil {
		t.Fatal(err)
	}
	w.exec(t, "UPDATE backup_runs SET local_deleted_at = 5")
	gone("pruned")
	for _, id := range []string{"..", "%2e%2e%2f%2e%2e%2fsecret", "bkp_00000000000000000000000000", "x", "%00"} {
		rec := w.do(request{method: "GET", url: "/api/v1/backups/" + id + "/download", as: w.admin})
		if rec.Code == 200 || strings.Contains(rec.Body.String(), "not for download") {
			t.Fatal(id, rec.Code, rec.Body)
		}
	}
	w.do_(t, "GET", "/api/v1/backups/{backup_id}", "/api/v1/backups/bkp_00000000000000000000000000", "", 404)
}

func grown(t *testing.T, w *backupWorld, megabytes int) {
	t.Helper()
	block := make([]byte, 24<<10)
	if err := w.db.Hostwatch.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
		for i := range megabytes * 1024 / 48 {
			rand.Read(block)
			if _, err := tx.Exec(`INSERT INTO audit_events (id, actor_label, action, meta_json) VALUES (printf('aud_%026d', ?), 'system', 'test.row', json_object('b', ?))`,
				i, hex.EncodeToString(block)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

type narrow struct{ net.Listener }

func (n narrow) Accept() (net.Conn, error) {
	conn, err := n.Listener.Accept()
	if err == nil {
		err = conn.(*net.TCPConn).SetWriteBuffer(16 << 10)
	}
	return conn, err
}

func served(t *testing.T, w *backupWorld) string {
	t.Helper()
	server := httptest.NewUnstartedServer(nil)
	production := httpx.NewServer(w.handler, slog.New(slog.DiscardHandler))
	server.Config = production
	server.Listener = narrow{server.Listener}
	server.Start()
	t.Cleanup(server.Close)
	return server.URL
}

func TestFR_BACKUP_06_B1_09_AnArchiveRemovedDuringItsDownloadArrivesWhole(t *testing.T) {
	w := newBackupWorld(t)
	grown(t, w, 8)
	run := w.backUp(t)
	want, err := os.ReadFile(w.archive(run))
	if err != nil {
		t.Fatal(err)
	}
	url := served(t, w)
	req, _ := http.NewRequest("GET", url+"/api/v1/backups/"+run.ID+"/download", nil)
	req.AddCookie(&http.Cookie{Name: "hw_session", Value: w.admin.cookie})
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	start := make([]byte, 1000)
	if _, err := io.ReadFull(res.Body, start); err != nil {
		t.Fatal(res.Status, err)
	}
	w.exec(t, "UPDATE backup_settings SET keep_count = 1")
	w.backUp(t)
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		if _, err := os.Stat(w.archive(run)); err != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("retention kept it")
		}
	}
	rest, err := io.ReadAll(res.Body)
	if err != nil || !bytes.Equal(append(start, rest...), want) {
		t.Fatal(len(rest), err)
	}
}

func TestFR_BACKUP_06_B1_09_AClientThatStopsReadingIsLetGo(t *testing.T) {
	previous := httpx.StreamLostAfter
	httpx.StreamLostAfter = 2 * time.Second
	t.Cleanup(func() { httpx.StreamLostAfter = previous })
	w := newBackupWorld(t)
	grown(t, w, 2)
	run := w.backUp(t)
	finished := make(chan struct{})
	inner := w.handler
	w.handler = http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		defer close(finished)
		inner.ServeHTTP(rw, r)
	})
	url := served(t, w)
	dialer := net.Dialer{}
	conn, err := dialer.Dial("tcp", strings.TrimPrefix(url, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.(*net.TCPConn).SetReadBuffer(4 << 10)
	if _, err := io.WriteString(conn, "GET /api/v1/backups/"+run.ID+"/download HTTP/1.1\r\nHost: hub.example.test\r\nCookie: hw_session="+w.admin.cookie+"\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-finished:
	case <-time.After(30 * time.Second):
		t.Fatal("the download still holds its goroutine")
	}
}

func (w *backupWorld) verify(t *testing.T, run backupView) verification {
	t.Helper()
	w.clock.Advance(time.Minute)
	return into[verification](t, w.do_(t, "POST", "/api/v1/backups/{backup_id}/verify", "/api/v1/backups/"+run.ID+"/verify", "", 200), 200)
}

func unpacked(t *testing.T, path string) map[string][]byte {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zipped, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for tarred := tar.NewReader(zipped); ; {
		h, err := tarred.Next()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		if out[h.Name], err = io.ReadAll(tarred); err != nil {
			t.Fatal(err)
		}
	}
}

type entry struct {
	header tar.Header
	body   []byte
}

func packed(t *testing.T, entries ...entry) []byte {
	t.Helper()
	var out bytes.Buffer
	zipped := gzip.NewWriter(&out)
	tarred := tar.NewWriter(zipped)
	for _, e := range entries {
		h := e.header
		h.Mode = 0o600
		if h.Size == 0 {
			h.Size = int64(len(e.body))
		}
		if h.Typeflag == 0 {
			h.Typeflag = tar.TypeReg
		}
		if err := tarred.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		tarred.Write(e.body)
	}
	tarred.Close()
	zipped.Close()
	return out.Bytes()
}

func TestFR_BACKUP_09_1_3_B1_10_VerifySaysWhatIsWrongAndChangesNothing(t *testing.T) {
	w := newBackupWorld(t)
	w.exec(t, "UPDATE secret_meta SET master_key_id = '00112233aabbccdd'")
	run := w.backUp(t)
	path := w.archive(run)
	whole, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	content := unpacked(t, path)
	database, manifest := entry{tar.Header{Name: "hostwatch.db"}, content["hostwatch.db"]}, entry{tar.Header{Name: "manifest.json"}, content["manifest.json"]}
	rows := func() []string {
		return w.strings(t, "SELECT id || status || coalesce(sha256, '') || coalesce(size_bytes, '') || coalesce(local_path, '') FROM backup_runs")
	}
	before := rows()

	good := w.verify(t, run)
	if !good.OK || !good.SHAMatches || *good.IntegrityCheck != "ok" || *good.MasterKeyID != "00112233aabbccdd" || good.BackupID != run.ID {
		t.Fatalf("%+v", good)
	}
	verified := w.item(t, run.ID).VerifiedAt
	if verified == nil || !verified.Equal(good.VerifiedAt) {
		t.Fatal(verified, good.VerifiedAt)
	}

	other := bytes.Clone(content["hostwatch.db"])
	other[len(other)-1] ^= 1
	renamed := bytes.ReplaceAll(content["manifest.json"], []byte(*run.SHA256), []byte(hex.EncodeToString(sum256(other))))
	zeros := make([]byte, 64<<20)
	flipped := bytes.Clone(whole)
	flipped[len(flipped)/2] ^= 0xff
	tail := bytes.Clone(whole)
	tail[len(tail)-5] ^= 1
	const damaged = "not checked: the archive is damaged or cut short; this backup cannot be used"
	const foreign = "not checked: the archive does not hold what a hostwatch backup holds; this backup cannot be used"
	const another = "not checked: the database in the archive is not the one this backup recorded; this backup cannot be used"
	for name, c := range map[string]struct {
		file []byte
		want []string
	}{
		"one byte changed":       {flipped, []string{damaged, another, foreign}},
		"the checksum changed":   {tail, []string{damaged}},
		"cut short":              {whole[:len(whole)/2], []string{damaged}},
		"cut to nothing":         {nil, []string{damaged}},
		"bytes after the end":    {append(bytes.Clone(whole), "more"...), []string{damaged}},
		"a bomb":                 {packed(t, entry{tar.Header{Name: "hostwatch.db"}, zeros}, manifest), []string{another}},
		"a database of 3 GiB":    {packed(t, entry{tar.Header{Name: "hostwatch.db", Size: 3 << 30}, nil}), []string{foreign, damaged}},
		"another database":       {packed(t, entry{tar.Header{Name: "hostwatch.db"}, other}, entry{tar.Header{Name: "manifest.json"}, renamed}), []string{another}},
		"a third file":           {packed(t, database, manifest, entry{tar.Header{Name: "../x"}, []byte("x")}), []string{foreign}},
		"the database twice":     {packed(t, database, database, manifest), []string{foreign}},
		"no manifest":            {packed(t, database), []string{foreign}},
		"no database":            {packed(t, manifest), []string{foreign}},
		"a manifest of words":    {packed(t, database, entry{tar.Header{Name: "manifest.json"}, []byte("words")}), []string{foreign}},
		"a link for a database":  {packed(t, entry{tar.Header{Name: "hostwatch.db", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}, nil}, manifest), []string{foreign}},
		"a manifest of 1 MiB":    {packed(t, database, entry{tar.Header{Name: "manifest.json"}, bytes.Repeat([]byte(" "), 1<<20)}), []string{foreign}},
		"a manifest of the past": {packed(t, database, entry{tar.Header{Name: "manifest.json"}, []byte(`{"sha256":"00"}`)}), []string{foreign}},
		"a newer format":         {packed(t, database, entry{tar.Header{Name: "manifest.json"}, bytes.Replace(content["manifest.json"], []byte(`"format_version":1`), []byte(`"format_version":2`), 1)}), []string{foreign}},
	} {
		if err := os.WriteFile(path, c.file, 0o600); err != nil {
			t.Fatal(err)
		}
		got := w.verify(t, run)
		if got.OK || got.IntegrityCheck == nil || !slices.Contains(c.want, *got.IntegrityCheck) {
			t.Errorf("%s: %+v %v", name, got, *got.IntegrityCheck)
		}
		left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "backup-*"))
		if !slices.Equal(left, []string{path}) {
			t.Fatal(name, left)
		}
	}
	if !slices.Equal(rows(), before) {
		t.Fatal("verify changed the run", rows(), before)
	}
	if got := w.item(t, run.ID); got.VerifiedAt != nil || got.Error == nil || *got.Error != "verify_failed" || got.Status != "ok" || !got.Downloadable {
		t.Fatalf("an archive that failed still looks verified: %+v", got)
	}
	if err := os.WriteFile(path, whole, 0o600); err != nil {
		t.Fatal(err)
	}
	again := w.verify(t, run)
	if got := w.item(t, run.ID); !again.OK || got.VerifiedAt == nil || got.Error != nil {
		t.Fatalf("a good verify does not clear the failed one: %+v", got)
	}
	audits := w.audits(t, "backup.verify")
	if audits[0] != "ada@example.test backup "+run.ID+" ok {}" || audits[1] != "ada@example.test backup "+run.ID+" error {}" {
		t.Fatal(audits)
	}
}

func sum256(data []byte) []byte {
	s := sha256.Sum256(data)
	return s[:]
}

func TestFR_BACKUP_09_1_VerifyRunsTheIntegrityCheck(t *testing.T) {
	w := newBackupWorld(t)
	w.exec(t, "INSERT INTO tags (id, name) VALUES ('tag_00000000000000000000000000', 'findme-findme')")
	run := w.backUp(t)
	path := w.archive(run)
	content := unpacked(t, path)
	database := content["hostwatch.db"]
	at := bytes.Index(database, []byte("findme"))
	database[at] = 'F'
	manifest := bytes.ReplaceAll(content["manifest.json"], []byte(*run.SHA256), []byte(hex.EncodeToString(sum256(database))))
	if err := os.WriteFile(path, packed(t, entry{tar.Header{Name: "hostwatch.db"}, database}, entry{tar.Header{Name: "manifest.json"}, manifest}), 0o600); err != nil {
		t.Fatal(err)
	}
	w.exec(t, "UPDATE backup_runs SET sha256 = ?", hex.EncodeToString(sum256(database)))
	got := w.verify(t, run)
	if got.OK || !got.SHAMatches || *got.IntegrityCheck != "failed; this backup cannot be used" {
		t.Fatalf("%+v %s", got, *got.IntegrityCheck)
	}
}

func (w *backupWorld) settings(t *testing.T) settingsView {
	t.Helper()
	return into[settingsView](t, w.do_(t, "GET", "/api/v1/backups/settings", "", "", 200), 200)
}

func (w *backupWorld) patch(t *testing.T, body string, status int) *httptest.ResponseRecorder {
	t.Helper()
	return w.do_(t, "PATCH", "/api/v1/backups/settings", "", body, status)
}

func TestFR_BACKUP_01_1_2_TheDefaultsAndNoSecret(t *testing.T) {
	w := newBackupWorld(t)
	rec := w.do_(t, "GET", "/api/v1/backups/settings", "", "", 200)
	var raw map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	if _, has := raw["s3_secret_key"]; has {
		t.Fatal(rec.Body)
	}
	got := w.settings(t)
	if !got.Enabled || got.ScheduleTime != "03:00" || got.KeepCount != 14 || got.LocalDir != "backups" || !got.PreUpgradeEnabled ||
		got.StaleAfterHours != 36 || got.S3Enabled || got.S3Endpoint != nil || got.S3SecretSet || got.Timezone != "UTC" ||
		got.LastSuccessAt != nil || got.LocalFreeBytes != nil || got.BucketWarning == "" {
		t.Fatalf("%+v", got)
	}
	run := w.backUp(t)
	got = w.settings(t)
	if got.LastSuccessAt == nil || !got.LastSuccessAt.Equal(*run.FinishedAt) || got.LocalFreeBytes == nil || *got.LocalFreeBytes <= 0 {
		t.Fatalf("%+v", got)
	}
}

func TestFR_BACKUP_01_3_5_EachSettingIsCheckedAtItsBounds(t *testing.T) {
	w := newBackupWorld(t)
	for body, status := range map[string]int{
		`{"keep_count":0}`: 422, `{"keep_count":1}`: 200, `{"keep_count":90}`: 200, `{"keep_count":91}`: 422, `{"keep_count":-1}`: 422,
		`{"stale_after_hours":1}`: 422, `{"stale_after_hours":2}`: 200, `{"stale_after_hours":720}`: 200, `{"stale_after_hours":721}`: 422,
		`{"schedule_time":"00:00"}`: 200, `{"schedule_time":"23:59"}`: 200, `{"schedule_time":"24:00"}`: 422, `{"schedule_time":"3:00"}`: 422,
		`{"keep_count":null}`: 400, `{"keep_count":"2"}`: 400, `{"keep_count":1.5}`: 400, `{"enabled":1}`: 400, `{"enabled":null}`: 400,
		`{"local_dir":null}`: 400, `{"local_dir":""}`: 422, `{"local_dir":"a\u0000b"}`: 422,
		`{"local_dir":"` + strings.Repeat("a", 5000) + `"}`: 422, `{"nonsense":1}`: 400, `{"last_success_at":null}`: 400, `null`: 400, `[]`: 400,
	} {
		rec := w.call(t, "/api/v1/backups/settings", request{method: "PATCH", url: "/api/v1/backups/settings", body: body, as: w.admin})
		if rec.Code != status {
			t.Errorf("%.80s: %d %s, want %d", body, rec.Code, rec.Body, status)
		}
		w.clock.Advance(time.Minute)
	}
}

func TestFR_BACKUP_01_AChangeIsSavedAuditedAndPublishedOnce(t *testing.T) {
	w := newBackupWorld(t)
	before := w.published()
	got := into[settingsView](t, w.patch(t, `{"enabled":false,"schedule_time":"04:30","keep_count":3,"pre_upgrade_enabled":false,"stale_after_hours":48}`, 200), 200)
	if got.Enabled || got.ScheduleTime != "04:30" || got.KeepCount != 3 || got.PreUpgradeEnabled || got.StaleAfterHours != 48 {
		t.Fatalf("%+v", got)
	}
	if stored := w.settings(t); stored.Enabled || stored.ScheduleTime != "04:30" || stored.KeepCount != 3 || stored.PreUpgradeEnabled || stored.StaleAfterHours != 48 {
		t.Fatalf("%+v", stored)
	}
	w.patch(t, `{"keep_count":3,"enabled":false}`, 200)
	w.patch(t, `{}`, 200)
	want := []string{`ada@example.test backup_settings  ok {"fields":["enabled","keep_count","pre_upgrade_enabled","schedule_time","stale_after_hours"]}`}
	if audits := w.audits(t, "backup.settings_update"); !slices.Equal(audits, want) || w.published() != before+1 {
		t.Fatal(audits, w.published()-before)
	}
}

func TestFR_BACKUP_01_4_AC_SEC_20_B1_08_WhereTheBackupsMayGo(t *testing.T) {
	w := newBackupWorld(t)
	root := t.TempDir()
	config := filepath.Join(root, "etc", "hostwatch")
	w.config = config
	log := slog.New(slog.DiscardHandler)
	handlers := AccountHandlers(w.auth, w.clock, log)
	maps.Copy(handlers, BackupHandlers(w.db, w.backups, w.key, testkit.Guard(), config, func(string) (string, bool) { return filepath.Join(root, "keys", "master"), true },
		func(string, any) {}, w.clock, log))
	w.handler = w.serve(log, handlers)
	for _, dir := range []string{config + "/inside", filepath.Join(root, "keys"), filepath.Join(root, "good"), filepath.Join(w.dbDir, "relative")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for path, data := range map[string]string{config + "/master.key": "k", filepath.Join(root, "keys", "master"): "k", filepath.Join(root, "file"): ""} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(config, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	refused := map[string]string{
		config: "config folder", config + "/inside": "config folder", filepath.Join(root, "link"): "config folder",
		filepath.Join(root, "link", "inside"): "config folder", root: "config folder or the master key", "/": "config folder or the master key",
		filepath.Join(root, "etc"): "config folder or the master key", filepath.Join(root, "keys"): "config folder or the master key",
		filepath.Join(root, "absent"): "does not exist", "absent": "does not exist", filepath.Join(root, "file"): "does not exist",
		"/proc": "cannot write",
	}
	for dir, why := range refused {
		body, _ := json.Marshal(map[string]string{"local_dir": dir})
		rec := w.patch(t, string(body), 422)
		if !strings.Contains(rec.Body.String(), why) || !strings.Contains(rec.Body.String(), `"local_dir"`) {
			t.Errorf("%s: %s, want %q", dir, rec.Body, why)
		}
	}
	if w.settings(t).LocalDir != "backups" {
		t.Fatal(w.settings(t).LocalDir)
	}
	for _, dir := range []string{filepath.Join(root, "good"), "relative", "backups"} {
		body, _ := json.Marshal(map[string]string{"local_dir": dir})
		w.patch(t, string(body), 200)
		marked, err := os.Stat(filepath.Join(folderOf(w, dir), ".hostwatch-00112233"))
		if left, _ := filepath.Glob(filepath.Join(folderOf(w, dir), ".hostwatch-probe-*")); len(left) != 0 || err != nil || marked.Mode().Perm() != 0o600 {
			t.Fatal("saving the folder left the probe or no mark", left, err)
		}
		if got := w.backUp(t); got.Status != "ok" || !got.Downloadable {
			t.Fatal(dir, got)
		}
	}
}

func TestFR_BACKUP_01_4_AFolderWhoseDiskIsMissingCannotBeSavedBack(t *testing.T) {
	w := newBackupWorld(t)
	disk := t.TempDir()
	w.patch(t, `{"local_dir":"`+disk+`"}`, 200)
	w.backUp(t)
	w.patch(t, `{"local_dir":"backups"}`, 200)
	if err := os.Rename(disk, disk+".unplugged"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(disk, 0o700); err != nil {
		t.Fatal(err)
	}
	rec := w.patch(t, `{"local_dir":"`+disk+`/","keep_count":3}`, 422)
	if !strings.Contains(rec.Body.String(), "make an empty file named .hostwatch-00112233") || w.settings(t).KeepCount != 14 {
		t.Fatal(rec.Body)
	}
	w.patch(t, `{"local_dir":"`+disk+`","keep_count":0}`, 422)
	if left, _ := filepath.Glob(filepath.Join(disk, "*")); len(left) != 0 {
		t.Fatal("a refused request wrote", left)
	}
}

func folderOf(w *backupWorld, dir string) string {
	if filepath.IsAbs(dir) {
		return dir
	}
	return filepath.Join(w.dbDir, dir)
}
