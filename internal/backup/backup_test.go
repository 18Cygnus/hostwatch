package backup

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func TestFR_BACKUP_02_1_2_5_AnArchiveHoldsTheWholeConfigurationDatabaseAndItsManifestOnly(t *testing.T) {
	w := newWorld(t)
	w.exec("INSERT INTO tags (id, name) VALUES ('tag_00000000000000000000000000', 'kept-across')")
	w.must(w.backup())
	run := w.last()
	if run.Status != "ok" || run.Trigger != "manual" || *run.LocalPath != "backups/backup-20270101T000000Z-00112233.tar.gz" ||
		*run.MasterKeyID != "00112233aabbccdd" || run.SchemaVersion != 1 {
		t.Fatalf("%+v", run)
	}
	if got := files(t, w.folder()); !slices.Equal(got, []string{"backup-20270101T000000Z-00112233.tar.gz"}) {
		t.Fatal(got)
	}
	if info, err := os.Stat(w.folder()); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatal(info.Mode(), err)
	}
	path := w.s.resolve(*run.LocalPath)
	content := entries(t, path)
	m := manifestOf(t, content)
	instance := scalar[string](w, "SELECT instance_id FROM hub_settings")
	if m.FormatVersion != 1 || !m.CreatedAt.Equal(w.clock.Now()) || m.AppVersion != run.AppVersion || m.SchemaVersion != 1 ||
		m.InstanceID != instance || m.MasterKeyID != "00112233aabbccdd" || m.Trigger != "manual" || len(content) != 2 {
		t.Fatalf("%+v", m)
	}
	w.laws()
	second := secondHub(t, path)
	var tag, metrics string
	if err := second.Hostwatch.Reader.Do(t.Context(), func(tx *sqlitex.Tx) error {
		if err := tx.QueryRow("SELECT name FROM tags").Scan(&tag); err != nil {
			return err
		}
		return tx.QueryRow("SELECT coalesce(group_concat(name), '') FROM sqlite_schema WHERE name IN ('host_samples', 'hub_events')").Scan(&metrics)
	}); err != nil || tag != "kept-across" || metrics != "" {
		t.Fatal(tag, metrics, err)
	}
	if scalar[int64](w, "SELECT last_success_at FROM backup_settings") != w.clock.Now().Unix() {
		t.Fatal("last_success_at")
	}
}

func TestNFR_17_AC_SEC_20_TheDefaultFolderIsClosedAlsoWhenItWasOpen(t *testing.T) {
	w := newWorld(t)
	w.must(os.MkdirAll(w.folder(), 0o700))
	w.must(os.Chmod(w.folder(), 0o755))
	w.must(w.backup())
	if info, err := os.Stat(w.folder()); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatal(info.Mode(), err)
	}
	open := t.TempDir()
	w.must(os.Chmod(open, 0o755))
	w.into(open)
	w.must(w.backup())
	info, err := os.Stat(open)
	w.must(err)
	archive, err := os.Stat(w.s.resolve(*w.last().LocalPath))
	w.must(err)
	if info.Mode().Perm() != 0o755 || archive.Mode().Perm() != 0o600 {
		t.Fatal("a folder the admin chose keeps its mode, its archives are private:", info.Mode(), archive.Mode())
	}
}

func TestFR_BACKUP_02_TwoBackupsOfTheSameSecondKeepTheirOwnFiles(t *testing.T) {
	w := newWorld(t)
	w.must(w.backup())
	w.must(w.backup())
	w.must(w.backup())
	want := []string{"backup-20270101T000000Z-00112233-2.tar.gz", "backup-20270101T000000Z-00112233-3.tar.gz", "backup-20270101T000000Z-00112233.tar.gz"}
	if got := files(t, w.folder()); !slices.Equal(got, want) {
		t.Fatal(got)
	}
	w.laws()
}

func grow(w *world, megabytes int) {
	w.t.Helper()
	block := make([]byte, 24<<10)
	if err := w.db.Hostwatch.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
		for i := range megabytes * 1024 / 48 {
			rand.Read(block)
			if _, err := tx.Exec(`INSERT INTO audit_events (id, actor_label, action, meta_json) VALUES (printf('aud_%026d', ?), 'system', 'test.row', json_object('b', ?))`,
				i, hex.EncodeToString(block)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		w.t.Fatal(err)
	}
}

func writeThrough(w *world, every time.Duration, during func()) (writes int, slowest, disk time.Duration) {
	w.t.Helper()
	beside, err := os.Create(filepath.Join(w.data, "beside"))
	w.must(err)
	defer beside.Close()
	stop := make(chan struct{})
	var group sync.WaitGroup
	paced := func(write func() error, done *int, longest *time.Duration) {
		tick := time.NewTicker(every)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
			}
			start := time.Now()
			if err := write(); err != nil {
				w.t.Error("a write failed during a backup:", err)
				return
			}
			*done, *longest = *done+1, max(*longest, time.Since(start))
		}
	}
	group.Go(func() {
		paced(func() error {
			return w.db.Hostwatch.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
				_, err := tx.Exec("UPDATE hub_settings SET updated_at = updated_at + 1")
				return err
			})
		}, &writes, &slowest)
	})
	group.Go(func() {
		page, synced := make([]byte, 4<<10), 0
		paced(func() error {
			if _, err := beside.WriteAt(page, 0); err != nil {
				return err
			}
			return beside.Sync()
		}, &synced, &disk)
	})
	during()
	close(stop)
	group.Wait()
	return writes, slowest, disk
}

func TestFR_BACKUP_02_3_WritesAreNotHeldUpByABackup(t *testing.T) {
	w := newWorld(t)
	grow(w, 20)
	writes, slowest, disk := writeThrough(w, 10*time.Millisecond, func() { w.must(w.backup()) })
	if writes < 5 || slowest > disk+time.Second {
		t.Fatalf("%d writes, the slowest took %v, the slowest beside the database %v", writes, slowest, disk)
	}
	w.laws()
}

func failed(w *world, reason string) {
	w.t.Helper()
	run := w.last()
	if run.Status != "failed" || run.Error == nil || *run.Error != reason {
		w.t.Fatalf("%+v %v, want %s\n%s", run, run.Error, reason, w.log)
	}
	if got := scalar[string](w, "SELECT coalesce(last_error, '') || '|' || coalesce(last_success_at, 'never') FROM backup_settings"); got != reason+"|never" {
		w.t.Fatal(got)
	}
}

func TestFR_BACKUP_02_4_AFailureLeavesNoFileAndSaysWhy(t *testing.T) {
	for name, c := range map[string]struct {
		break_ func(w *world) context.Context
		reason string
	}{
		"the folder does not exist": {func(w *world) context.Context {
			w.exec("UPDATE backup_settings SET local_dir = ?", filepath.Join(w.data, "unplugged"))
			return context.Background()
		}, "folder_missing"},
		"the folder is a file": {func(w *world) context.Context {
			w.must(os.WriteFile(filepath.Join(w.data, "taken"), nil, 0o600))
			w.exec("UPDATE backup_settings SET local_dir = 'taken'")
			return context.Background()
		}, "folder_missing"},
		"the hub is stopping": {func(w *world) context.Context {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			return ctx
		}, "interrupted"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			ctx := c.break_(w)
			run, err := w.s.begin(context.Background(), "manual", nil, nil)
			w.must(err)
			changed := 0
			w.s.Changed = func() { changed++ }
			if err := w.s.finish(ctx, run); err == nil {
				t.Fatal("it did not fail")
			}
			failed(w, c.reason)
			for _, dir := range []string{w.data, w.folder()} {
				for _, name := range files(t, dir) {
					if strings.HasPrefix(name, "backup-") {
						t.Fatal("left behind:", name)
					}
				}
			}
			if _, err := os.Stat(filepath.Join(w.data, "unplugged")); err == nil || changed != 1 {
				t.Fatal("a folder that is not there was made, or the screen was not told", changed)
			}
		})
	}
}

func TestFR_BACKUP_02_4_AFullOrReadOnlyBackupDisk(t *testing.T) {
	for name, c := range map[string]struct {
		options, reason string
		leave           int
	}{
		"full while the copy is made":    {"size=64m", "disk_full", 64 << 10},
		"full while the archive is made": {"size=64m", "disk_full", 4600 << 10},
		"read only":                      {"size=1m", "folder_not_writable", -1},
	} {
		t.Run(name, func(t *testing.T) {
			dir, inside := onTmpfs(t, c.options)
			if !inside {
				return
			}
			w := newWorld(t)
			grow(w, 4)
			w.into(dir)
			if c.leave < 0 {
				w.must(syscall.Mount("none", dir, "tmpfs", syscall.MS_REMOUNT|syscall.MS_RDONLY, ""))
			} else {
				fill(t, dir, c.leave)
			}
			kept := files(t, dir)
			if err := w.backup(); err == nil {
				t.Fatal("it did not fail", files(t, dir))
			}
			failed(w, c.reason)
			if hinted := strings.Contains(w.log.String(), "Backups on another disk"); hinted != (c.reason == "folder_not_writable") {
				t.Fatal("the log points at systemd for the wrong reason, or not at all:", w.log)
			}
			if got := files(t, dir); !slices.Equal(got, kept) {
				t.Fatal("left behind:", got, "\n", w.log)
			}
		})
	}
}

func TestFR_BACKUP_02_4_AFullDatabaseDiskNeverShowsABackupThatIsNotThere(t *testing.T) {
	dir, inside := onTmpfs(t, "size=64m")
	if !inside {
		return
	}
	w := newWorldIn(t, filepath.Join(dir, "data"))
	outside := t.TempDir()
	w.into(outside)
	w.must(w.backup())
	run, err := w.s.begin(context.Background(), "manual", nil, nil)
	w.must(err)
	fill(t, dir, 1)
	for range 2000 {
		if w.db.Hostwatch.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
			_, err := tx.Exec("INSERT INTO tags (id, name) VALUES ('tag_' || lower(hex(randomblob(13))), lower(hex(randomblob(16))))")
			return err
		}) != nil {
			break
		}
	}
	if err := w.s.finish(context.Background(), run); err == nil {
		t.Skip("the database still took the result")
	}
	if got := w.last().Status; got != "running" {
		t.Fatal(got)
	}
	if err := w.s.scheduled(context.Background()); err == nil {
		t.Fatal("the result was recorded on a full disk")
	}
	w.must(os.Remove(filepath.Join(dir, "filler-1")))
	w.must(w.s.scheduled(context.Background()))
	runs := w.runs()
	if runs[1].Status != "ok" {
		t.Fatalf("the archive that was written is not listed: %+v", runs[1])
	}
	w.laws()
}

func TestFR_BACKUP_03_3_OnlyOneBackupAtATime(t *testing.T) {
	w := newWorld(t)
	w.exec("INSERT INTO users (id, email, display_name, role, created_via) VALUES ('usr_00000000000000000000000000', 'ada@example.test', 'Ada', 'admin', 'cli')")
	var group sync.WaitGroup
	results := make(chan error, 20)
	for range 20 {
		group.Go(func() {
			_, err := w.s.Start(context.Background(), "usr_00000000000000000000000000", nil)
			results <- err
		})
	}
	group.Wait()
	close(results)
	started := 0
	for err := range results {
		switch {
		case err == nil:
			started++
		case !errors.Is(err, ErrBusy):
			t.Fatal(err)
		}
	}
	if started != 1 || len(w.runs()) != 1 || w.last().Status != "running" {
		t.Fatal(started, len(w.runs()))
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	w.s.Changed = func() { cancel() }
	go func() { defer close(done); w.s.Run(ctx, w.clock) }()
	<-done
	if run := w.last(); run.Status != "ok" || *run.RequestedBy != "usr_00000000000000000000000000" {
		t.Fatalf("%+v", run)
	}
	for w.s.busy.Load() {
		time.Sleep(time.Millisecond)
	}
	if _, err := w.s.Start(context.Background(), "usr_00000000000000000000000000", nil); err != nil {
		t.Fatal("the next one is refused too:", err)
	}
}

func TestFR_BACKUP_06_AStartThatCannotBeRecordedDoesNotStayBusy(t *testing.T) {
	w := newWorld(t)
	refuse := errors.New("no audit")
	for range 2 {
		if _, err := w.s.Start(context.Background(), "usr_00000000000000000000000000", nil); err == nil || errors.Is(err, ErrBusy) {
			t.Fatal(err)
		}
	}
	w.exec("INSERT INTO users (id, email, display_name, role, created_via) VALUES ('usr_00000000000000000000000000', 'ada@example.test', 'Ada', 'admin', 'cli')")
	if _, err := w.s.Start(context.Background(), "usr_00000000000000000000000000", func(*sqlitex.Tx, storeconfig.BackupRun) error { return refuse }); !errors.Is(err, refuse) || len(w.runs()) != 0 {
		t.Fatal(err, w.runs())
	}
}
