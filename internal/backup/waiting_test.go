package backup

import (
	"errors"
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
	mark := filepath.Join(disk, ".hostwatch")
	w.must(syscall.Mkfifo(mark, 0o600))
	done := make(chan error, 1)
	log := &text{}
	go func() { done <- upgrade(t, w.data, log, newer(t, addTable)) }()
	said := func() int { return strings.Count(log.String(), "still waiting for the backup made before the upgrade") }
	for deadline := time.Now().Add(5 * time.Second); said() < 2 && time.Now().Before(deadline); time.Sleep(time.Millisecond) {
	}
	heard := said()
	disks, err := os.OpenFile(mark, os.O_WRONLY, 0)
	w.must(err)
	_, err = disks.WriteString("00112233\n")
	w.must(errors.Join(err, disks.Close()))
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
