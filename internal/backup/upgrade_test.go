package backup

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"testing/fstest"
	"time"

	"github.com/18cygnus/hostwatch/internal/store/migrations"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

const addTable = "CREATE TABLE upgraded (n INTEGER) STRICT;\n"

func newer(t testing.TB, extra ...string) fs.FS {
	t.Helper()
	out := fstest.MapFS{}
	released, err := fs.Glob(migrations.FS, "*/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range released {
		data, err := fs.ReadFile(migrations.FS, name)
		if err != nil {
			t.Fatal(err)
		}
		out[name] = &fstest.MapFile{Data: data}
	}
	for i, body := range extra {
		out["hostwatch/000"+string(rune('2'+i))+"_test.sql"] = &fstest.MapFile{Data: []byte(body)}
	}
	return out
}

func upgrade(t testing.TB, data string, log io.Writer, to fs.FS) error {
	t.Helper()
	db, err := sqlitex.Open(context.Background(), sqlitex.Options{Dir: data, Migrations: to, PreUpgrade: func(ctx context.Context, f sqlitex.File) error {
		return New(f, data, testkit.NewClock(), slog.New(slog.NewTextHandler(log, nil))).PreUpgrade(ctx)
	}})
	if err == nil {
		return db.Close()
	}
	return err
}

func schema(w *world) string {
	w.t.Helper()
	return scalar[string](w, "SELECT group_concat(version) FROM schema_migrations")
}

func (w *world) reopen(extra ...string) {
	w.t.Helper()
	w.migrations = newer(w.t, extra...)
	w.open()
}

func (w *world) stop() {
	w.t.Helper()
	w.must(w.db.Close())
}

func TestFR_BACKUP_07_1_3_TheArchiveHoldsTheOldSchemaAndTheMigrationRunsAfterIt(t *testing.T) {
	w := newWorld(t)
	w.stop()
	w.must(upgrade(t, w.data, w.log, migrations.FS))
	if got := files(t, w.folder()); len(got) != 0 {
		t.Fatal("nothing is pending, yet there is a backup", got)
	}
	w.must(upgrade(t, w.data, w.log, newer(t, addTable)))
	w.reopen(addTable)
	if got := w.last(); got.Trigger != "pre_upgrade" || got.Status != "ok" || got.SchemaVersion != 1 || got.RequestedBy != nil || schema(w) != "1,2" {
		t.Fatalf("%+v %s", got, schema(w))
	}
	content := entries(t, w.s.resolve(*w.last().LocalPath))
	old := filepath.Join(t.TempDir(), "hostwatch.db")
	w.must(os.WriteFile(old, content["hostwatch.db"], 0o600))
	if version, err := sqlitex.Inspect(t.Context(), old); err != nil || version != 1 || manifestOf(t, content).SchemaVersion != 1 {
		t.Fatal(version, err)
	}
	w.laws()
}

func TestFR_BACKUP_07_2_NoMigrationWithoutAnArchive(t *testing.T) {
	for name, c := range map[string]struct {
		break_ func(w *world)
		want   string
	}{
		"the folder is a file": {func(w *world) {
			w.must(os.WriteFile(w.folder(), nil, 0o600))
		}, "folder_missing"},
		"the folder is not there": {func(w *world) {
			w.exec("UPDATE backup_settings SET local_dir = '/mnt/unplugged'")
		}, "folder_missing"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			c.break_(w)
			w.stop()
			for range 5 {
				err := upgrade(t, w.data, w.log, newer(t, addTable))
				if err == nil || !strings.Contains(err.Error(), "no migration applied") || !strings.Contains(err.Error(), c.want) ||
					!strings.Contains(err.Error(), "connect the disk") || !strings.Contains(err.Error(), "the version you had before") {
					t.Fatal(err)
				}
			}
			w.open()
			if schema(w) != "1" || scalar[int](w, "SELECT count(*) FROM backup_runs") != 1 || w.last().Status != "failed" {
				t.Fatal(schema(w), w.runs())
			}
		})
	}
}

func TestFR_BACKUP_07_2_NoMigrationOnAFullBackupDisk(t *testing.T) {
	dir, inside := onTmpfs(t, "size=8m")
	if !inside {
		return
	}
	w := newWorld(t)
	w.exec("UPDATE backup_settings SET local_dir = ?", dir)
	w.stop()
	fill(t, dir, 8<<10)
	err := upgrade(t, w.data, w.log, newer(t, addTable))
	if err == nil || !strings.Contains(err.Error(), "disk_full") || !errors.Is(err, syscall.ENOSPC) ||
		!strings.Contains(err.Error(), "free space in "+w.data+" and "+dir) {
		t.Fatal(err)
	}
	w.open()
	if schema(w) != "1" || len(files(t, dir)) != 1 {
		t.Fatal(schema(w), files(t, dir))
	}
}

func TestFR_BACKUP_07_SwitchedOffTheHubUpgradesAndSaysSo(t *testing.T) {
	w := newWorld(t)
	w.exec("UPDATE backup_settings SET pre_upgrade_enabled = 0")
	w.stop()
	w.must(upgrade(t, w.data, w.log, newer(t, addTable)))
	w.reopen(addTable)
	if schema(w) != "1,2" || len(w.runs()) != 0 || !strings.Contains(w.log.String(), "switched off") {
		t.Fatal(schema(w), w.runs(), w.log)
	}
}

func TestFR_BACKUP_07_TheReleasedDatabaseIsBackedUpBeforeItsFirstMigration(t *testing.T) {
	released, err := os.ReadFile("../store/migrations/testdata/hostwatch-0.1.0-alpha.1.db")
	if err != nil {
		t.Fatal(err)
	}
	w := newWorld(t)
	w.stop()
	for _, suffix := range []string{"", "-wal", "-shm"} {
		os.Remove(filepath.Join(w.data, "hostwatch.db"+suffix))
	}
	w.must(os.WriteFile(filepath.Join(w.data, "hostwatch.db"), released, 0o600))
	w.must(upgrade(t, w.data, w.log, newer(t, addTable)))
	w.reopen(addTable)
	if schema(w) != "1,2" || w.last().Status != "ok" || w.last().Trigger != "pre_upgrade" {
		t.Fatal(schema(w), w.runs())
	}
	w.laws()
}

const failing = "CREATE TABLE half (n INTEGER) STRICT;\nINSERT INTO missing VALUES (1);\n"

func TestFR_BACKUP_07_B6_AnUpgradeThatFailsAgainAndAgainKeepsTwoArchives(t *testing.T) {
	w := newWorld(t)
	w.exec("UPDATE backup_settings SET keep_count = 1")
	w.daily(1)
	var first string
	for attempt := range 6 {
		w.stop()
		if err := upgrade(t, w.data, w.log, newer(t, failing)); err == nil {
			t.Fatal("the migration did not fail", attempt)
		}
		w.open()
		var upgrades []string
		for _, r := range w.runs() {
			if r.Trigger == "pre_upgrade" && r.LocalDeletedAt == nil {
				upgrades = append(upgrades, r.ID)
			}
		}
		if attempt == 0 {
			first = w.last().ID
		}
		want := []string{first, w.last().ID}
		if attempt == 0 {
			want = want[:1]
		}
		if !slices.Equal(upgrades, want) || len(files(t, w.folder())) != 1+len(want) {
			t.Fatal(attempt, upgrades, want, files(t, w.folder()))
		}
	}
	w.laws()
}

func TestFR_BACKUP_07_B6_TheArchiveStaysUntilTheNewVersionHasMadeAScheduledBackup(t *testing.T) {
	w := newWorld(t)
	w.exec("UPDATE backup_settings SET keep_count = 1")
	w.stop()
	w.must(upgrade(t, w.data, w.log, newer(t, addTable)))
	w.reopen(addTable)
	archive := filepath.Base(*w.last().LocalPath)
	w.daily(3)
	if got := files(t, w.folder()); !slices.Contains(got, archive) || len(got) != 2 {
		t.Fatal("manual backups released it", got)
	}
	w.clock.Advance(3 * time.Hour)
	w.wake()
	if w.last().Trigger != "scheduled" || w.last().SchemaVersion != 2 {
		t.Fatalf("%+v", w.last())
	}
	if got := files(t, w.folder()); slices.Contains(got, archive) || len(got) != 2 {
		t.Fatal("it was not released", got)
	}
}

func TestFR_BACKUP_07_B6_AScheduledBackupThatFailedVerifyReleasesNothing(t *testing.T) {
	w := newWorld(t)
	w.exec("UPDATE backup_settings SET keep_count = 1")
	w.stop()
	w.must(upgrade(t, w.data, w.log, newer(t, addTable)))
	w.reopen(addTable)
	archive := filepath.Base(*w.last().LocalPath)
	w.clock.Advance(27 * time.Hour)
	w.wake()
	if w.last().Trigger != "scheduled" || w.last().SchemaVersion != 2 {
		t.Fatalf("%+v", w.last())
	}
	w.exec("UPDATE backup_runs SET error = 'verify_failed' WHERE id = ?", w.last().ID)
	w.must(w.backup())
	if got := files(t, w.folder()); !slices.Contains(got, archive) {
		t.Fatal("the way back is gone and the only nightly backup cannot be used", got)
	}
}

func TestFR_BACKUP_07_B6_AScheduledBackupOfTheOldVersionReleasesNothing(t *testing.T) {
	w := newWorld(t)
	w.exec("UPDATE backup_settings SET keep_count = 1")
	w.stop()
	if err := upgrade(t, w.data, w.log, newer(t, failing)); err == nil {
		t.Fatal("no failure")
	}
	w.open()
	archive := filepath.Base(*w.last().LocalPath)
	w.clock.Advance(27 * time.Hour)
	w.wake()
	if got := files(t, w.folder()); !slices.Contains(got, archive) || len(got) != 2 {
		t.Fatal(got)
	}
}

func TestFR_BACKUP_07_2_AnUpgradeStoppedByAReadOnlyFolderNamesSystemd(t *testing.T) {
	dir, inside := onTmpfs(t, "size=8m")
	if !inside {
		return
	}
	w := newWorld(t)
	w.exec("UPDATE backup_settings SET local_dir = ?", dir)
	w.stop()
	w.must(syscall.Mount("none", dir, "tmpfs", syscall.MS_REMOUNT|syscall.MS_RDONLY, ""))
	err := upgrade(t, w.data, w.log, newer(t, addTable))
	if err == nil || !strings.Contains(err.Error(), "folder_not_writable") || !strings.Contains(err.Error(), "With systemd") {
		t.Fatal(err)
	}
	guide, err := os.ReadFile("../../docs/deploy/hub.md")
	w.must(err)
	if !strings.Contains(string(guide), "\n## Backups on another disk\n") {
		t.Fatal("the messages point at a part of the guide that is not there")
	}
}
