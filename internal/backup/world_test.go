package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

type text struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *text) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *text) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type world struct {
	t     testing.TB
	data  string
	clock *clock.Fake
	db    *sqlitex.DB
	s     *Service
	log   *text

	migrations fs.FS
}

func newWorld(t testing.TB) *world {
	t.Helper()
	return newWorldIn(t, filepath.Join(t.TempDir(), "data"))
}

func newWorldIn(t testing.TB, data string) *world {
	t.Helper()
	w := &world{t: t, data: data, clock: testkit.NewClock(), log: &text{}}
	w.open()
	w.exec("UPDATE hub_settings SET setup_completed_at = ?1, created_at = ?1", testkit.Epoch.Add(-30*24*time.Hour).Unix())
	w.exec("UPDATE hub_settings SET instance_id = '00112233445566778899aabbccddeeff'")
	w.exec("UPDATE secret_meta SET master_key_id = '00112233aabbccdd'")
	return w
}

func (w *world) open() {
	w.t.Helper()
	db, err := sqlitex.Open(context.Background(), sqlitex.Options{Dir: w.data, Readers: 2, Migrations: w.migrations})
	if err != nil {
		w.t.Fatal(err)
	}
	w.db = db
	w.t.Cleanup(func() { db.Close() })
	w.s = New(db.Hostwatch, w.data, w.clock, slog.New(slog.NewTextHandler(w.log, nil)))
}

func (w *world) restart() {
	w.t.Helper()
	if err := w.db.Close(); err != nil {
		w.t.Fatal(err)
	}
	w.open()
	w.s.Recover(context.Background())
}

func (w *world) exec(query string, args ...any) {
	w.t.Helper()
	if err := w.db.Hostwatch.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
		_, err := tx.Exec(query, args...)
		return err
	}); err != nil {
		w.t.Fatal(query, err)
	}
}

func scalar[T any](w *world, query string, args ...any) (v T) {
	w.t.Helper()
	if err := w.db.Hostwatch.Reader.Do(context.Background(), func(tx *sqlitex.Tx) error {
		return tx.QueryRow(query, args...).Scan(&v)
	}); err != nil {
		w.t.Fatal(query, err)
	}
	return v
}

func (w *world) runs() (out []storeconfig.BackupRun) {
	w.t.Helper()
	ids := scalar[string](w, "SELECT coalesce(group_concat(id), '') FROM (SELECT id FROM backup_runs ORDER BY rowid)")
	if ids == "" {
		return nil
	}
	for _, id := range strings.Split(ids, ",") {
		var r storeconfig.BackupRun
		if err := w.db.Hostwatch.Reader.Do(context.Background(), func(tx *sqlitex.Tx) error {
			return tx.QueryRow(`SELECT id, trigger, status, started_at, schema_version, local_path, local_deleted_at, sha256, size_bytes,
				error, master_key_id, app_version, requested_by FROM backup_runs WHERE id = ?`, id).Scan(&r.ID, &r.Trigger, &r.Status,
				&r.StartedAt, &r.SchemaVersion, &r.LocalPath, &r.LocalDeletedAt, &r.SHA256, &r.SizeBytes, &r.Error, &r.MasterKeyID,
				&r.AppVersion, &r.RequestedBy)
		}); err != nil {
			w.t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func (w *world) last() storeconfig.BackupRun {
	w.t.Helper()
	runs := w.runs()
	if len(runs) == 0 {
		w.t.Fatal("no backup ran")
	}
	return runs[len(runs)-1]
}

func (w *world) backup() error {
	w.t.Helper()
	run, err := w.s.begin(context.Background(), "manual", nil, nil)
	if err != nil {
		return err
	}
	return w.s.finish(context.Background(), run)
}

func (w *world) must(err error) {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) folder() string { return filepath.Join(w.data, "backups") }

func files(t testing.TB, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	names := []string{}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".hostwatch-") {
			names = append(names, e.Name())
		}
	}
	return names
}

func entries(t testing.TB, path string) map[string][]byte {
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
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, twice := out[h.Name]; twice || h.Typeflag != tar.TypeReg || h.Mode != 0o600 {
			t.Fatalf("entry %q type %c mode %o", h.Name, h.Typeflag, h.Mode)
		}
		if out[h.Name], err = io.ReadAll(tarred); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := io.Copy(io.Discard, zipped); err != nil {
		t.Fatal(err)
	}
	return out
}

func pack(t testing.TB, names []string, content map[string][]byte) []byte {
	t.Helper()
	var out bytes.Buffer
	zipped := gzip.NewWriter(&out)
	tarred := tar.NewWriter(zipped)
	for _, name := range names {
		if err := tarred.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Size: int64(len(content[name])), Mode: 0o600}); err != nil {
			t.Fatal(err)
		}
		if _, err := tarred.Write(content[name]); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(tarred.Close(), zipped.Close()); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func manifestOf(t testing.TB, content map[string][]byte) (m Manifest) {
	t.Helper()
	if err := json.Unmarshal(content["manifest.json"], &m, json.RejectUnknownMembers(true)); err != nil {
		t.Fatal(err)
	}
	return m
}

func secondHub(t testing.TB, archive string) *sqlitex.DB {
	t.Helper()
	db, _ := secondHubIn(t, archive)
	return db
}

func secondHubIn(t testing.TB, archive string) (*sqlitex.DB, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "hostwatch.db"), entries(t, archive)["hostwatch.db"], 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlitex.Inspect(context.Background(), filepath.Join(dir, "hostwatch.db")); err != nil {
		t.Fatal(err)
	}
	db, err := sqlitex.Open(context.Background(), sqlitex.Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db, dir
}

func (w *world) laws() {
	w.t.Helper()
	for _, r := range w.runs() {
		if r.Status != "ok" || r.LocalDeletedAt != nil {
			continue
		}
		path := w.s.resolve(*r.LocalPath)
		content := entries(w.t, path)
		sum := sha256.Sum256(content["hostwatch.db"])
		m := manifestOf(w.t, content)
		info, err := os.Stat(path)
		if err != nil {
			w.t.Fatal(err)
		}
		if len(content) != 2 || hex.EncodeToString(sum[:]) != m.SHA256 || r.SHA256 == nil || m.SHA256 != *r.SHA256 ||
			m.SizeBytes != int64(len(content["hostwatch.db"])) || r.SizeBytes == nil || *r.SizeBytes != info.Size() || info.Mode().Perm() != 0o600 {
			w.t.Fatalf("%s is listed as good: row %+v manifest %+v mode %v", path, r, m, info.Mode())
		}
		snapshot := filepath.Join(w.t.TempDir(), "hostwatch.db")
		w.must(os.WriteFile(snapshot, content["hostwatch.db"], 0o600))
		if _, err := sqlitex.Inspect(context.Background(), snapshot); err != nil {
			w.t.Fatal(path, err)
		}
		w.must(os.Remove(snapshot))
	}
	for _, name := range files(w.t, w.folder()) {
		if strings.Contains(name, ".tmp") {
			w.t.Fatalf("a temporary file stayed: %s", name)
		}
	}
}

const inMount = "HW_BACKUP_MOUNT"

func onTmpfs(t *testing.T, options string) (dir string, inside bool) {
	t.Helper()
	if spec := os.Getenv(inMount); spec != "" {
		dir, options, _ := strings.Cut(spec, "|")
		if err := syscall.Mount("none", dir, "tmpfs", 0, options); err != nil {
			t.Skipf("cannot mount a tmpfs here: %v", err)
		}
		return dir, true
	}
	name := "^" + strings.ReplaceAll(t.Name(), "/", "$/^") + "$"
	cmd := exec.Command(os.Args[0], "-test.run="+name, "-test.v")
	cmd.Env = append(os.Environ(), inMount+"="+t.TempDir()+"|"+options)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags:  syscall.CLONE_NEWUSER | syscall.CLONE_NEWNS,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}},
		Pdeathsig:   syscall.SIGKILL,
	}
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	switch {
	case err != nil && !errors.As(err, &exit):
		t.Skipf("no user namespace here: %v", err)
	case strings.Contains(string(out), "--- SKIP"):
		t.Skip(string(out))
	case err != nil || !strings.Contains(string(out), "--- PASS"):
		t.Fatalf("on a small disk:\n%s", out)
	}
	return "", false
}

func fill(t testing.TB, dir string, leave int) {
	t.Helper()
	var disk syscall.Statfs_t
	if err := syscall.Statfs(dir, &disk); err != nil {
		t.Fatal(err)
	}
	size := int(disk.Bavail)*int(disk.Bsize) - leave
	if size <= 0 {
		t.Fatalf("only %d bytes are free", int(disk.Bavail)*int(disk.Bsize))
	}
	if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("filler-%d", leave)), make([]byte, size), 0o600); err != nil {
		t.Fatal(err)
	}
}

func without(names []string, drop ...string) []string {
	return slices.DeleteFunc(names, func(n string) bool { return slices.Contains(drop, n) })
}
