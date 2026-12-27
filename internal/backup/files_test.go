package backup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func TestFR_BACKUP_01_09_AFolderThatHangsHoldsNobodyUpAndCanBeLeft(t *testing.T) {
	previous := patience
	patience = 500 * time.Millisecond
	defer func() { patience = previous }()
	w := newWorld(t)
	w.must(w.backup())
	run := w.last()
	hanging, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	go answered(w.s, w.folder()+"/", func() bool { close(hanging); <-release; return true })
	<-hanging
	start := time.Now()
	if got := w.s.Local(run, run, run, run, run); len(got) != 5 || got[0] || w.s.Free("backups") != nil {
		t.Fatal(got)
	}
	if _, err := w.s.Open(run); !errors.Is(err, ErrHung) {
		t.Fatal(err)
	}
	if _, err := w.s.Verify(t.Context(), run); !errors.Is(err, ErrHung) {
		t.Fatal(err)
	}
	none := func(string) (string, bool) { return "", false }
	if problem := w.s.CheckFolder(t.Context(), "backups", t.TempDir(), none); problem == "" {
		t.Fatal("a folder that hangs was accepted")
	}
	if took := time.Since(start); took < 5*patience || took >= 8*patience {
		t.Fatal("each folder is waited for once per request, not once per archive:", took)
	}
	patience = time.Second
	start = time.Now()
	queued, err := w.s.begin(t.Context(), "manual", nil, nil)
	if took := time.Since(start); err != nil || queued.Status != "running" || took >= 2*patience {
		t.Fatal("back up now waits for the folder:", took, err)
	}
	if got := w.s.Local(queued); got[0] {
		t.Fatal(got)
	}
	if problem := w.s.CheckFolder(t.Context(), t.TempDir(), t.TempDir(), none); problem != "" {
		t.Fatal(problem)
	}
}

func held(t *testing.T, path string) bool {
	t.Helper()
	open, err := filepath.Glob("/proc/self/fd/*")
	if err != nil {
		t.Fatal(err)
	}
	return slices.ContainsFunc(open, func(fd string) bool {
		target, _ := os.Readlink(fd)
		return target == path
	})
}

func TestFR_BACKUP_09_AnArchiveRemovedDuringVerifyIsStillVerified(t *testing.T) {
	w := newWorld(t)
	w.must(w.backup())
	run := w.last()
	path := w.s.resolve(*run.LocalPath)
	w.s.verifying <- struct{}{}
	type answer struct {
		v   Verification
		err error
	}
	verified := make(chan answer, 1)
	go func() {
		v, err := w.s.Verify(t.Context(), run)
		verified <- answer{v, err}
	}()
	for deadline := time.Now().Add(5 * time.Second); !held(t, path); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("verify does not hold the archive while it works")
		}
	}
	w.must(os.Remove(path))
	<-w.s.verifying
	if got := <-verified; got.err != nil || !got.v.OK {
		t.Fatalf("%+v %v", got.v, got.err)
	}
	if left := files(t, w.folder()); len(left) != 0 {
		t.Fatal(left)
	}
}

func TestFR_BACKUP_06_B1_09_ALinkPutInPlaceOfAnArchiveIsNeverOpened(t *testing.T) {
	w := newWorld(t)
	w.must(w.backup())
	path := w.s.resolve(*w.last().LocalPath)
	w.must(os.Remove(path))
	for _, target := range []string{filepath.Join(w.data, "hostwatch.db"), ""} {
		if target != "" {
			w.must(os.Symlink(target, path))
		}
		if f, err := openArchive(path); !errors.Is(err, ErrNotLocal) {
			t.Fatal(target, f, err)
		}
		os.Remove(path)
	}
}

func hang(t *testing.T, w *world, folder string) {
	t.Helper()
	previous := patience
	patience = 200 * time.Millisecond
	hanging, release := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() {
		close(release)
		patience = previous
	})
	go answered(w.s, folder, func() bool { close(hanging); <-release; return true })
	<-hanging
}

func TestFR_BACKUP_01_04_ADeadFolderThatWasLeftHoldsUpNoLaterBackup(t *testing.T) {
	w := newWorld(t)
	old := t.TempDir()
	w.into(old)
	w.daily(3)
	cut, err := w.s.begin(t.Context(), "manual", nil, nil)
	w.must(err)
	w.into("backups")
	w.exec("UPDATE backup_settings SET keep_count = 1")
	hang(t, w, old)
	patience = 2 * time.Second
	start := time.Now()
	w.s.Recover(t.Context())
	w.clock.Advance(time.Hour)
	w.must(w.backup())
	if took := time.Since(start); took > 4*patience {
		t.Fatal("the folder that was left is waited for again and again:", took)
	}
	if got := w.runs()[len(w.runs())-2]; got.ID != cut.ID || got.Status != "failed" {
		t.Fatalf("%+v", got)
	}
	if got := files(t, old); len(got) != 3 || w.last().Status != "ok" {
		t.Fatal("archives of a folder that does not answer were counted or removed", got)
	}
}

func TestFR_BACKUP_09_AStartRemovesAnUnpackedCopyInAFolderThatWasLeft(t *testing.T) {
	w := newWorld(t)
	old := t.TempDir()
	w.into(old)
	w.must(w.backup())
	w.into("backups")
	w.must(w.backup())
	killed := []string{filepath.Join(old, "backup-verify-00112233-0a0b0c0d-1.tmp"), filepath.Join(w.folder(), "backup-verify-00112233-0a0b0c0d-2.tmp")}
	theirs := filepath.Join(old, "backup-verify-ffeeddcc-0a0b0c0d-3.tmp")
	for _, path := range append(killed, theirs) {
		w.must(os.WriteFile(path, nil, 0o600))
	}
	w.restart()
	for _, path := range killed {
		if _, err := os.Stat(path); err == nil {
			t.Error("a whole copy of the database stays behind:", path)
		}
	}
	if _, err := os.Stat(theirs); err != nil {
		t.Fatal(err)
	}
}

func TestFR_BACKUP_09_AStartDoesNotRemoveTheCopyAVerifyIsReading(t *testing.T) {
	w := newWorld(t)
	w.must(w.backup())
	grow(w, 2)
	w.must(w.backup())
	stop, done := make(chan struct{}), make(chan int)
	go func() {
		seen := 0
		for {
			select {
			case <-stop:
				done <- seen
				return
			default:
			}
			if copies, _ := filepath.Glob(filepath.Join(w.folder(), "backup-verify-*")); len(copies) > 0 {
				w.s.Recover(context.Background())
				if _, err := os.Stat(copies[0]); err == nil {
					seen++
				}
			}
		}
	}()
	for range 10 {
		if v, err := w.s.Verify(t.Context(), w.last()); err != nil || !v.OK {
			t.Fatalf("%+v %v", v, err)
		}
	}
	close(stop)
	if seen := <-done; seen == 0 {
		t.Fatal("no start ran while a copy was there")
	}
}

func TestFR_BACKUP_09_AVerifyThatCouldNotUnpackSaysNothingAboutTheArchive(t *testing.T) {
	dir, inside := onTmpfs(t, "size=32m")
	if !inside {
		return
	}
	w := newWorld(t)
	grow(w, 4)
	w.into(dir)
	w.must(w.backup())
	if v, err := w.s.Verify(t.Context(), w.last()); err != nil || !v.OK {
		t.Fatalf("%+v %v", v, err)
	}
	before := scalar[int64](w, "SELECT verified_at FROM backup_runs")
	w.clock.Advance(time.Hour)
	fill(t, dir, 8<<10)
	v, err := w.s.Verify(t.Context(), w.last())
	if err != nil || v.OK || strings.Contains(v.Integrity, "cannot be used") {
		t.Fatalf("%+v %v", v, err)
	}
	if got := scalar[string](w, "SELECT verified_at || ' ' || coalesce(error, 'none') FROM backup_runs"); got != fmt.Sprint(before, " none") {
		t.Fatal("a full disk was held against the archive:", got)
	}
}

func TestFR_BACKUP_09_AVerifyThatCouldNotReadItsCopySaysNothingAboutTheArchive(t *testing.T) {
	w := newWorld(t)
	w.must(w.backup())
	defer func() { inspect = sqlitex.Inspect }()
	inspect = func(context.Context, string) (int, error) { return 0, errors.New("disk I/O error (10)") }
	v, err := w.s.Verify(t.Context(), w.last())
	if err != nil || v.OK || v.Unusable || w.last().Error != nil {
		t.Fatalf("%+v %v %+v", v, err, w.last())
	}
}

func TestFR_BACKUP_01_V2_AFolderOutsideTheDataFolderUnderSystemdIsPointedOutOnce(t *testing.T) {
	for name, c := range map[string]struct {
		service bool
		folder  func(w *world) string
		warned  int
	}{
		"a service, another disk":           {true, func(w *world) string { return w.t.(*testing.T).TempDir() }, 1},
		"a service, the default folder":     {true, func(*world) string { return "backups" }, 0},
		"a service, inside the data":        {true, func(w *world) string { w.must(os.Mkdir(filepath.Join(w.data, "more"), 0o700)); return "more" }, 0},
		"not a service, another disk":       {false, func(w *world) string { return w.t.(*testing.T).TempDir() }, 0},
		"a service, beside the data folder": {true, func(w *world) string { return ".." }, 0},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			lookup := func(key string) (string, bool) { return "a1b2", c.service && key == "INVOCATION_ID" }
			folder := c.folder(w)
			if folder == ".." {
				c.warned = 1
			}
			if problem := w.s.CheckFolder(t.Context(), folder, t.TempDir(), lookup); problem != "" {
				t.Fatal(problem)
			}
			if got := strings.Count(w.log.String(), "Backups on another disk"); got != c.warned {
				t.Fatal(got, w.log)
			}
		})
	}
	w := newWorld(t)
	if problem := w.s.CheckFolder(t.Context(), "/proc", t.TempDir(), func(string) (string, bool) { return "", false }); !strings.Contains(problem, "With systemd") {
		t.Fatal(problem)
	}
}
