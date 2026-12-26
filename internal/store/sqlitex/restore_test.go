package sqlitex

import (
	"context"
	"errors"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

var epoch = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)

func marked(t *testing.T, mark string) (dir string) {
	t.Helper()
	dir = t.TempDir()
	db := openDB(t, Options{Dir: dir})
	exec(t, db.Hostwatch.Writer, "INSERT INTO tags (id, name) VALUES ('tag_00000000000000000000000001', ?)", mark)
	closeDB(t, db)
	return dir
}

func markOf(t *testing.T, path string) (mark string) {
	t.Helper()
	copied := t.TempDir()
	for _, suffix := range []string{"", "-wal"} {
		data, err := os.ReadFile(path + suffix)
		if errors.Is(err, os.ErrNotExist) && suffix != "" {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(copied, "hostwatch.db"+suffix), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	db := openDB(t, Options{Dir: copied})
	defer closeDB(t, db)
	return scalar[string](t, db.Hostwatch.Reader, "SELECT name FROM tags")
}

func crashed(t *testing.T) (dir string) {
	t.Helper()
	source := t.TempDir()
	db := openDB(t, Options{Dir: source})
	exec(t, db.Hostwatch.Writer, "INSERT INTO tags (id, name) VALUES ('tag_00000000000000000000000001', 'old')")
	dir = t.TempDir()
	for _, name := range []string{"hostwatch.db", "hostwatch.db-wal"} {
		data, err := os.ReadFile(filepath.Join(source, name))
		if err != nil || len(data) == 0 {
			t.Fatal(name, len(data), err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

const replacing = "HW_SQLITEX_REPLACE"

func TestFR_BACKUP_10_R1_B3_02_KilledAtEveryStepOfTheSwap(t *testing.T) {
	if spec := os.Getenv(replacing); spec != "" {
		f := strings.Split(spec, "|")
		step = func(name string) {
			if name == f[0] {
				syscall.Kill(os.Getpid(), syscall.SIGKILL)
			}
		}
		if _, err := Replace(context.Background(), f[1], f[2], epoch); err != nil {
			t.Fatal(err)
		}
		return
	}
	garbage := func(t *testing.T) string {
		dir := t.TempDir()
		for name, content := range map[string]string{"hostwatch.db": strings.Repeat("junk", 4096), "hostwatch.db-wal": "log"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	for name, hub := range map[string]func(*testing.T) string{"crashed hub": crashed, "damaged hub": garbage} {
		at := []string{"copied", "settled", "kept", "cleared", "swapped"}
		for i, point := range at {
			t.Run(name+" "+point, func(t *testing.T) {
				dir := hub(t)
				staged := filepath.Join(marked(t, "new"), "hostwatch.db")
				cmd := osexec.Command(os.Args[0], "-test.run=^TestFR_BACKUP_10_R1_B3_02_KilledAtEveryStepOfTheSwap$")
				cmd.Env = append(os.Environ(), replacing+"="+strings.Join([]string{point, dir, staged}, "|"))
				out, err := cmd.CombinedOutput()
				if status := cmd.ProcessState.Sys().(syscall.WaitStatus); status.Signal() != syscall.SIGKILL {
					t.Fatal(point, "was not reached", err, string(out))
				}
				live := filepath.Join(dir, "hostwatch.db")
				if name == "damaged hub" {
					data, err := os.ReadFile(live)
					if err != nil || (i < 4) != strings.HasPrefix(string(data), "junk") {
						t.Fatal("neither the old nor the new database", err)
					}
					return
				}
				if got, want := markOf(t, live), map[bool]string{true: "old", false: "new"}[i < 4]; got != want {
					t.Fatal(got, want)
				}
			})
		}
	}
}

func TestFR_BACKUP_10_R1_AnotherProgramWithTheDatabaseOpenStopsTheSwap(t *testing.T) {
	dir := t.TempDir()
	db := openDB(t, Options{Dir: dir})
	exec(t, db.Hostwatch.Writer, "INSERT INTO tags (id, name) VALUES ('tag_00000000000000000000000001', 'old')")
	staged := filepath.Join(marked(t, "new"), "hostwatch.db")
	release := make(chan struct{})
	reading := make(chan struct{})
	finished := make(chan error)
	go func() {
		finished <- db.Hostwatch.Reader.Do(context.Background(), func(tx *Tx) error {
			var n int
			err := tx.QueryRow("SELECT count(*) FROM tags").Scan(&n)
			close(reading)
			<-release
			return err
		})
	}()
	<-reading
	exec(t, db.Hostwatch.Writer, "UPDATE tags SET name = 'old'")
	kept, err := Replace(context.Background(), dir, staged, epoch)
	close(release)
	if err == nil || !strings.Contains(err.Error(), "another program") || kept != "" {
		t.Fatal(kept, err)
	}
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.Contains(e.Name(), "before-restore") {
			t.Fatal("left", e.Name())
		}
	}
	if got := scalar[string](t, db.Hostwatch.Reader, "SELECT name FROM tags"); got != "old" {
		t.Fatal(got)
	}
}

func TestFR_BACKUP_10_R1_ASwapTheDiskDidNotConfirmIsStillReported(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads any folder")
	}
	dir, staged := marked(t, "old"), filepath.Join(marked(t, "new"), "hostwatch.db")
	step = func(name string) {
		if name == "swapped" {
			os.Chmod(dir, 0o300)
		}
	}
	t.Cleanup(func() { step = func(string) {} })
	kept, err := Replace(context.Background(), dir, staged, epoch)
	os.Chmod(dir, 0o700)
	if !errors.Is(err, ErrUnsynced) || kept == "" || markOf(t, kept) != "old" || markOf(t, filepath.Join(dir, "hostwatch.db")) != "new" {
		t.Fatal(kept, err)
	}
}

func TestFR_BACKUP_10_AHubStartRemovesWhatAKilledRestoreLeft(t *testing.T) {
	dir := t.TempDir()
	left := filepath.Join(dir, Staging)
	if err := os.MkdirAll(left, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(left, "hostwatch.db"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	lock, err := LockDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Open(context.Background(), Options{Dir: dir}); err == nil {
		t.Fatal("a hub started during a restore")
	}
	if _, err := os.Lstat(filepath.Join(left, "hostwatch.db")); err != nil {
		t.Fatal("a hub that could not start removed what the restore works on", err)
	}
	lock.Close()
	closeDB(t, openDB(t, Options{Dir: dir}))
	if _, err := os.Lstat(left); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestFR_BACKUP_10_ANewerMetricsDatabaseNamesTheWayOut(t *testing.T) {
	dir := t.TempDir()
	db := openDB(t, Options{Dir: dir})
	exec(t, db.Metrics.Writer, "INSERT INTO schema_migrations (version, name, checksum, app_version, duration_ms) VALUES (99, 'x', printf('%064d', 0), 'x', 0)")
	closeDB(t, db)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	_, err := Open(ctx, Options{Dir: dir})
	if !errors.Is(err, ErrNewer) || !strings.Contains(err.Error(), "--reset-metrics") || !strings.HasPrefix(err.Error(), "metrics.db") {
		t.Fatal(err)
	}
	closeDB(t, openDB(t, Options{Dir: dir, ResetMetrics: true}))
}
