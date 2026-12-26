package backup

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestFR_BACKUP_07_V9_AnUpgradeThatWaitsForItsFolderSaysSo(t *testing.T) {
	previous := waitNotice
	waitNotice = 20 * time.Millisecond
	defer func() { waitNotice = previous }()
	w := newWorld(t)
	disk := t.TempDir()
	w.into(disk)
	w.stop()
	real, answers := syncFile, make(chan struct{})
	defer func() { syncFile = real }()
	syncFile = func(f *os.File) error { <-answers; return real(f) }
	done := make(chan error, 1)
	log := &text{}
	go func() { done <- upgrade(t, w.data, log, newer(t, addTable)) }()
	said := func() int { return strings.Count(log.String(), "still waiting for the backup made before the upgrade") }
	for deadline := time.Now().Add(5 * time.Second); said() < 2 && time.Now().Before(deadline); time.Sleep(time.Millisecond) {
	}
	heard := said()
	close(answers)
	w.must(<-done)
	if heard < 2 || !strings.Contains(log.String(), "folder="+disk) {
		t.Fatal(heard, log)
	}
	after := said()
	time.Sleep(5 * waitNotice)
	if said() != after {
		t.Fatal("it goes on saying so after the upgrade")
	}
}

func TestFR_BACKUP_02_V9_ADiskThatIsGoneButStillMountedIsAMissingFolder(t *testing.T) {
	for name, c := range map[string]struct {
		fails func(path string) bool
		want  string
	}{
		"every write to the folder fails":   {func(string) bool { return true }, "folder_missing"},
		"the folder itself still takes one": {func(path string) bool { return strings.HasSuffix(path, ".tar.gz.tmp") }, "backup_failed"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			disk := t.TempDir()
			w.into(disk)
			w.daily(1)
			real := syncFile
			defer func() { syncFile = real }()
			syncFile = func(f *os.File) error {
				if filepath.Dir(f.Name()) == disk && c.fails(f.Name()) {
					return &fs.PathError{Op: "sync", Path: f.Name(), Err: syscall.EIO}
				}
				return real(f)
			}
			if err := w.backup(); err == nil || *w.last().Error != c.want || len(files(t, disk)) != 1 {
				t.Fatal(err, files(t, disk))
			}
		})
	}
}

func TestFR_BACKUP_07_2_ARY100_AFolderThatHangsDoesNotHoldUpAChangeOnlyInMetrics(t *testing.T) {
	previous := patience
	patience = 100 * time.Millisecond
	defer func() { patience = previous }()
	w := newWorld(t)
	disk := t.TempDir()
	w.into(disk)
	hanging, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	go answered(w.s, disk, func() bool { close(hanging); <-release; return true })
	<-hanging
	before := scalar[int](w, "SELECT count(*) FROM backup_runs")
	done := make(chan error, 1)
	go func() { done <- w.s.PreMetrics(t.Context()) }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), disk+" does not answer") || strings.Contains(err.Error(), "version") {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("it waits for the folder")
	}
	if after := scalar[int](w, "SELECT count(*) FROM backup_runs"); after != before {
		t.Fatal(before, after)
	}
}
