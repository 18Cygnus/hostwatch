package backup

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/18cygnus/hostwatch/internal/store/migrations"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func released01(t testing.TB) fs.FS {
	t.Helper()
	out := newer(t).(fstest.MapFS)
	delete(out, "hostwatch/0002_disk_alerts_off.sql")
	return out
}

const oldHost = "hst_00000000000000000000000001"

func onRelease01(t *testing.T) *world {
	t.Helper()
	w := newWorld(t)
	w.stop()
	for _, suffix := range []string{"", "-wal", "-shm"} {
		for _, name := range []string{"hostwatch.db", "metrics.db"} {
			if err := os.Remove(filepath.Join(w.data, name+suffix)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				t.Fatal(err)
			}
		}
	}
	w.migrations = released01(t)
	w.open()
	w.exec("UPDATE hub_settings SET setup_completed_at = 1")
	w.exec("INSERT INTO hosts (id, name, agent_secret_hash) VALUES (?, 'web', ?)", oldHost, strings.Repeat("a", 64))
	return w
}

func TestFR_BACKUP_07_ARY125_AHubOf01UpgradesWithABackupFirstAndItsDataKept(t *testing.T) {
	w := onRelease01(t)
	w.stop()
	w.must(upgrade(t, w.data, w.log, migrations.FS))
	w.migrations = nil
	w.open()
	before := w.last()
	if before.Trigger != "pre_upgrade" || before.Status != "ok" || before.SchemaVersion != 1 || schema(w) != "1,2" ||
		scalar[string](w, "SELECT name FROM hosts") != "web" || scalar[int](w, "SELECT count(*) FROM disk_alerts_off") != 0 {
		t.Fatalf("%+v %s", before, schema(w))
	}
	w.stop()
	old := released01(t)
	if _, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: w.data, Migrations: old}); !errors.Is(err, sqlitex.ErrNewer) ||
		!strings.Contains(err.Error(), "hostwatch.db: database was written by a newer hostwatch; install the latest version or restore a backup") {
		t.Fatal(err)
	}
}

func TestFR_BACKUP_10_ARY125_TheBackupOf01AndOneWithADiskOffBothRestore(t *testing.T) {
	w := onRelease01(t)
	config := keyed(t, w)
	of01 := w.archive()
	w.stop()
	restored := t.TempDir()
	if _, err := Restore(t.Context(), options(of01, restored, config)); err != nil {
		t.Fatal(err)
	}
	got := hubIn(t, restored)
	if schema(got) != "1,2" || scalar[string](got, "SELECT name FROM hosts") != "web" {
		t.Fatal(schema(got))
	}
	got.exec("INSERT INTO disk_alerts_off (host_id, mount, off_at) VALUES (?, '/srv', 5)", oldHost)
	with := got.archive()
	got.stop()
	again := t.TempDir()
	if _, err := Restore(t.Context(), options(with, again, config)); err != nil {
		t.Fatal(err)
	}
	last := hubIn(t, again)
	if row := scalar[string](last, "SELECT host_id || mount || off_at FROM disk_alerts_off"); row != oldHost+"/srv5" {
		t.Fatal(row)
	}
	last.exec("DELETE FROM hosts WHERE id = ?", oldHost)
	if n := scalar[int](last, "SELECT count(*) FROM disk_alerts_off"); n != 0 {
		t.Fatal("rows of a deleted host stay", n)
	}
}
