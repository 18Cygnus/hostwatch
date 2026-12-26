package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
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

func (w *world) into(dir string) { w.exec("UPDATE backup_settings SET local_dir = ?", dir) }

func neighbour(t *testing.T, shared string) *world {
	w := newWorld(t)
	w.exec("UPDATE hub_settings SET instance_id = 'ffeeddccbbaa99887766554433221100'")
	w.into(shared)
	return w
}

func TestFR_BACKUP_02_04_TwoHubsMayShareAFolder(t *testing.T) {
	shared := t.TempDir()
	a, b := newWorld(t), neighbour(t, shared)
	a.into(shared)
	ra, err := a.s.begin(t.Context(), "scheduled", nil, nil)
	a.must(err)
	theirs := filepath.Join(shared, strings.TrimSuffix(filepath.Base(*ra.LocalPath), ".tar.gz")+".db.tmp")
	a.must(os.WriteFile(theirs, nil, 0o600))
	b.s.Recover(t.Context())
	if _, err := os.Stat(theirs); err != nil {
		t.Fatal("a hub that starts removes what the other one is writing:", err)
	}
	a.must(os.Remove(theirs))
	rb, err := b.s.begin(t.Context(), "scheduled", nil, nil)
	b.must(err)
	a.must(a.s.finish(t.Context(), ra))
	b.must(b.s.finish(t.Context(), rb))
	a.laws()
	b.laws()
	if len(files(t, shared)) != 2 {
		t.Fatal(files(t, shared))
	}
}

func TestFR_BACKUP_02_B1_PowerLossTheArchiveIsOnDiskBeforeItHasItsNameAndTheNameBeforeItIsListed(t *testing.T) {
	w := newWorld(t)
	var order []string
	real := syncFile
	defer func() { syncFile = real }()
	syncFile = func(f *os.File) error {
		order = append(order, fmt.Sprintf("%s %s %d", filepath.Base(f.Name()), w.last().Status, len(archives(t, w.folder()))))
		return real(f)
	}
	w.must(w.backup())
	want := []string{"data running 0", ".hostwatch running 0", "backup-20270101T000000Z-00112233.tar.gz.tmp running 0", "backups running 1"}
	if !slices.Equal(order, want) {
		t.Fatal(order)
	}
	syncFile = func(f *os.File) error {
		if filepath.Base(f.Name()) == "backups" {
			return errors.New("the disk is gone")
		}
		return real(f)
	}
	if err := w.backup(); err == nil || len(files(t, w.folder())) != 1 || w.last().Status != "failed" {
		t.Fatal(err, files(t, w.folder()), w.last().Status)
	}
}

func TestFR_BACKUP_02_B1_ACopyThatFailsItsCheckNeverBecomesAnArchive(t *testing.T) {
	w := newWorld(t)
	defer func() { inspect = sqlitex.Inspect }()
	inspect = func(ctx context.Context, path string) (int, error) {
		data, err := os.ReadFile(path)
		w.must(err)
		clear(data[len(data)/2/4096*4096:])
		w.must(os.WriteFile(path, data, 0o600))
		return sqlitex.Inspect(ctx, path)
	}
	if err := w.backup(); !errors.Is(err, sqlitex.ErrIntegrity) || *w.last().Error != "integrity_check_failed" || len(files(t, w.folder())) != 0 {
		t.Fatal(err, files(t, w.folder()))
	}
}

func TestFR_BACKUP_02_AStopEndsThePackingToo(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.db")
	if err := os.WriteFile(path, make([]byte, 1<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := write(ctx, path+".tar.gz.tmp", path, Manifest{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestFR_BACKUP_04_BackUpNowDoesNotPushTheNightlyOnesOut(t *testing.T) {
	w := newWorld(t)
	for d := range 14 {
		w.at(day(1, 2+d, 3, 0))
		w.wake()
	}
	nightly := files(t, w.folder())
	for range 20 {
		w.clock.Advance(time.Second)
		w.must(w.backup())
	}
	got := files(t, w.folder())
	if len(nightly) != 14 || len(got) != 28 || !slices.Equal(got[:14], nightly) {
		t.Fatal(got)
	}
}

func TestFR_BACKUP_07_2_ADamagedDatabaseIsNotCalledAFullDisk(t *testing.T) {
	for _, junk := range []byte{0x00, 0xff} {
		w := newWorld(t)
		grow(w, 4)
		w.stop()
		path := filepath.Join(w.data, "hostwatch.db")
		data, err := os.ReadFile(path)
		w.must(err)
		at := len(data) * 7 / 10 / 4096 * 4096
		for i := range 4096 {
			data[at+i] = junk
		}
		w.must(os.WriteFile(path, data, 0o600))
		err = upgrade(t, w.data, w.log, newer(t, addTable))
		if err == nil || !errors.Is(err, sqlitex.ErrIntegrity) || !strings.Contains(err.Error(), "integrity_check_failed") ||
			!strings.Contains(err.Error(), "restore your newest backup") || strings.Contains(err.Error(), "free space") {
			t.Fatal(junk, err)
		}
	}
}

func TestFR_BACKUP_07_AMigrationThatFailsSaysWhatIsLeft(t *testing.T) {
	w := newWorld(t)
	w.stop()
	if err := upgrade(t, w.data, w.log, newer(t, failing)); err == nil || !strings.Contains(err.Error(), "run the version you had before") {
		t.Fatal(err)
	}
	w.open()
	w.stop()
	if err := upgrade(t, w.data, w.log, newer(t, addTable, failing)); err == nil || !strings.Contains(err.Error(), "stopped halfway") ||
		strings.Contains(err.Error(), "the version you had before") || !strings.Contains(w.log.String(), "path="+w.folder()) {
		t.Fatal(err, w.log)
	}
}

func TestFR_BACKUP_02_ALinkedOrForeignDefaultFolderIsUsedAsItIs(t *testing.T) {
	w := newWorld(t)
	shared := t.TempDir()
	w.must(os.Chmod(shared, 0o775))
	w.must(os.Symlink(shared, w.folder()))
	w.must(w.backup())
	if info, err := os.Stat(shared); err != nil || info.Mode().Perm() != 0o775 {
		t.Fatal(info.Mode(), err)
	}
	w = newWorld(t)
	w.must(os.Mkdir(w.folder(), 0o755))
	w.must(w.backup())
	if info, err := os.Stat(w.folder()); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatal(info.Mode(), err)
	}
}

func TestFR_BACKUP_02_AnArchiveThatARestoreRefusesIsNotMade(t *testing.T) {
	dir := t.TempDir()
	big := filepath.Join(dir, "big.db")
	if err := errors.Join(os.WriteFile(big, nil, 0o600), os.Truncate(big, maxDatabase+1)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := write(t.Context(), filepath.Join(dir, "a.tar.gz.tmp"), big, Manifest{FormatVersion: 1}); !errors.Is(err, errTooLarge) ||
		reason(err) != "database_too_large" || len(files(t, dir)) != 1 {
		t.Fatal(err, files(t, dir))
	}
}

func TestFR_BACKUP_02_AnArchiveOfANewerFormatIsNotTakenAsGood(t *testing.T) {
	w := newWorld(t)
	w.must(w.backup())
	path := w.s.resolve(*w.last().LocalPath)
	content := entries(t, path)
	content[manifestEntry] = []byte(strings.Replace(string(content[manifestEntry]), `"format_version":1`, `"format_version":2`, 1))
	w.must(os.WriteFile(path, pack(t, []string{databaseEntry, manifestEntry}, content), 0o600))
	if _, _, err := check(t.Context(), path); !errors.Is(err, errArchive) {
		t.Fatal(err)
	}
}

func TestFR_BACKUP_02_4_AMountPointWithoutItsDiskIsNotABackup(t *testing.T) {
	for name, folder := range map[string]func(w *world) string{
		"a folder of the admin": func(w *world) string {
			disk := w.t.(*testing.T).TempDir()
			w.into(disk)
			return disk
		},
		"a disk mounted on the default folder": func(w *world) string { return w.folder() },
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			disk := folder(w)
			w.daily(2)
			named, err := os.ReadFile(filepath.Join(disk, ".hostwatch"))
			if info, statErr := os.Stat(filepath.Join(disk, ".hostwatch")); err != nil || statErr != nil || string(named) != "00112233\n" || info.Mode().Perm() != 0o644 {
				t.Fatal("the folder is not marked for this hub", string(named), err, statErr)
			}
			w.must(os.Rename(disk, disk+".unplugged"))
			w.must(os.Mkdir(disk, 0o700))
			err = w.backup()
			if err == nil || !strings.Contains(err.Error(), "put the line 00112233 in a file named .hostwatch") || *w.last().Error != "folder_missing" || len(files(t, disk)) != 0 {
				t.Fatal(err, files(t, disk))
			}
			w.must(os.Remove(disk))
			w.must(os.Rename(disk+".unplugged", disk))
			w.must(w.backup())
			w.laws()
		})
	}
}

func TestFR_BACKUP_02_AnAdminWhoRemovesEveryArchiveIsNotHeldUp(t *testing.T) {
	w := newWorld(t)
	disk := t.TempDir()
	w.into(disk)
	w.daily(2)
	for _, name := range files(t, disk) {
		w.must(os.Remove(filepath.Join(disk, name)))
	}
	w.must(w.backup())
	w.into("backups")
	w.daily(2)
	w.must(os.RemoveAll(w.folder()))
	w.must(w.backup())
	if got := files(t, w.folder()); len(got) != 1 || w.last().Status != "ok" {
		t.Fatal(got, w.last())
	}
}

func TestFR_BACKUP_02_4_AWholeArchiveFoundOnceItsDiskIsThereIsListedAgain(t *testing.T) {
	w := newWorld(t)
	disk := t.TempDir()
	w.into(disk)
	w.daily(1)
	cut, err := w.s.begin(t.Context(), "manual", nil, nil)
	w.must(err)
	_, _, _, err = w.s.archive(t.Context(), cut)
	w.must(err)
	w.clock.Advance(time.Hour)
	w.daily(1)
	newest := scalar[int64](w, "SELECT last_success_at FROM backup_settings")
	w.must(os.Rename(disk, disk+".unplugged"))
	w.restart()
	if got := w.runs()[1]; got.Status != "failed" || *got.Error != "interrupted" {
		t.Fatalf("%+v", got)
	}
	w.must(os.Rename(disk+".unplugged", disk))
	w.clock.Advance(27 * time.Hour)
	w.wake()
	if got := w.runs()[1]; got.Status != "ok" {
		t.Fatalf("a whole archive stays unlisted, so it is never removed: %+v", got)
	}
	if got := scalar[int64](w, "SELECT last_success_at FROM backup_settings"); got <= newest {
		t.Fatal("finding an old archive moved the last success back", got, newest)
	}
	w.laws()
}

func TestFR_BACKUP_07_TheManifestBeforeAnUpgradeNamesTheHubThatHadTheData(t *testing.T) {
	for name, c := range map[string]struct {
		history func(w *world)
		want    string
	}{
		"from the last backup the old hub made": {func(w *world) {
			w.must(w.backup())
			w.exec("UPDATE backup_runs SET app_version = '0.2.1'")
			w.exec("UPDATE schema_migrations SET app_version = '0.2.0'")
		}, "0.2.1"},
		"from the last migration when it made none":      {func(w *world) { w.exec("UPDATE schema_migrations SET app_version = '0.2.0'") }, "0.2.0"},
		"left out when the database only knows this one": {func(w *world) {}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			c.history(w)
			w.stop()
			w.must(upgrade(t, w.data, w.log, newer(t, addTable)))
			w.reopen(addTable)
			m := manifestOf(t, entries(t, w.s.resolve(*w.last().LocalPath)))
			if w.last().Trigger != "pre_upgrade" || m.Previous != c.want {
				t.Fatal(m.Previous, w.runs())
			}
		})
	}
}

func TestFR_BACKUP_04_3_B3_ASuccessThatWasNotRecordedRemovesNothing(t *testing.T) {
	w := newWorld(t)
	w.daily(3)
	before := files(t, w.folder())
	w.exec("UPDATE backup_settings SET keep_count = 1")
	w.exec("CREATE TRIGGER refuse BEFORE UPDATE ON backup_runs WHEN NEW.status = 'ok' BEGIN SELECT RAISE(ABORT, 'no'); END")
	w.clock.Advance(time.Hour)
	if err := w.backup(); err == nil || len(files(t, w.folder())) != len(before)+1 || w.last().Status != "running" {
		t.Fatal(err, files(t, w.folder()), w.last().Status)
	}
}

func TestFR_BACKUP_02_4_AFailureThatWasNotRecordedIsSettledLater(t *testing.T) {
	w := newWorld(t)
	w.exec("CREATE TRIGGER refuse BEFORE UPDATE ON backup_runs BEGIN SELECT RAISE(ABORT, 'no'); END")
	w.into(filepath.Join(w.data, "unplugged"))
	if err := w.backup(); err == nil || w.last().Status != "running" {
		t.Fatal(err, w.last().Status)
	}
	w.exec("DROP TRIGGER refuse")
	w.exec("UPDATE backup_settings SET enabled = 0")
	w.wake()
	if w.last().Status != "failed" {
		t.Fatal(w.last().Status)
	}
}

func TestFR_BACKUP_09_AnArchiveThatIsTooBigIsRefusedBeforeItIsRead(t *testing.T) {
	w := newWorld(t)
	w.must(w.backup())
	good := entries(t, w.s.resolve(*w.last().LocalPath))
	both := []string{databaseEntry, manifestEntry}
	padded := map[string][]byte{databaseEntry: good[databaseEntry],
		manifestEntry: append(slices.Clone(good[manifestEntry]), bytes.Repeat([]byte(" "), maxManifest)...)}
	var huge bytes.Buffer
	zipped := gzip.NewWriter(&huge)
	w.must(tar.NewWriter(zipped).WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: databaseEntry, Size: maxDatabase + 1, Mode: 0o600}))
	w.must(zipped.Close())
	tail := bytes.NewBuffer(pack(t, both, good))
	zipped = gzip.NewWriter(tail)
	_, err := zipped.Write(make([]byte, 2*maxPadding))
	w.must(errors.Join(err, zipped.Close()))
	for name, data := range map[string][]byte{"manifest": pack(t, both, padded), "database": huge.Bytes(), "tail": tail.Bytes()} {
		path := filepath.Join(t.TempDir(), "a.tar.gz")
		w.must(os.WriteFile(path, data, 0o600))
		if _, _, err := check(t.Context(), path); !errors.Is(err, errArchive) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func named(t *testing.T, dir string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, ".hostwatch"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestFR_BACKUP_02_4_V3_TheMarkOfAnotherHubDoesNotVouchForAMissingDisk(t *testing.T) {
	shared := t.TempDir()
	a, b := newWorld(t), neighbour(t, shared)
	a.into(shared)
	a.daily(1)
	a.must(os.Rename(shared, shared+".unplugged"))
	a.must(os.Mkdir(shared, 0o700))
	b.daily(1)
	if got := named(t, shared); got != "ffeeddcc\n" {
		t.Fatalf("%q", got)
	}
	if err := a.backup(); err == nil || *a.last().Error != "folder_missing" || len(files(t, shared)) != 1 {
		t.Fatal("the neighbour's mark was enough:", err, files(t, shared))
	}
	a.must(os.RemoveAll(shared))
	a.must(os.Rename(shared+".unplugged", shared))
	a.daily(1)
	if err := b.backup(); err == nil || !strings.Contains(err.Error(), "put the line ffeeddcc") {
		t.Fatal("the hub that wrote into the empty mount point is not asked about the real disk:", err)
	}
	a.must(os.WriteFile(filepath.Join(shared, ".hostwatch"), []byte(named(t, shared)+"ffeeddcc\n"), 0o644))
	b.daily(1)
	a.daily(1)
	if got := named(t, shared); got != "00112233\nffeeddcc\n" {
		t.Fatalf("one line for each hub: %q", got)
	}
}

func TestFR_BACKUP_02_4_V3_AMarkMadeByHandIsAccepted(t *testing.T) {
	for name, hand := range map[string]string{"an empty file": "", "the line the message asks for": "00112233", "a note and no newline": "my usb disk"} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			disk := t.TempDir()
			w.into(disk)
			w.daily(1)
			w.must(os.Remove(filepath.Join(disk, ".hostwatch")))
			w.must(os.WriteFile(filepath.Join(disk, ".hostwatch"), []byte(hand), 0o600))
			err := w.backup()
			if name == "a note and no newline" {
				if err == nil || *w.last().Error != "folder_missing" || named(t, disk) != hand {
					t.Fatal("a file that names no hub vouched for this one:", err)
				}
				return
			}
			w.must(err)
			if got := strings.Fields(named(t, disk)); !slices.Equal(got, []string{"00112233"}) {
				t.Fatal(got)
			}
		})
	}
}

func TestFR_BACKUP_02_V3_AFolderThatIsNewToAHubGetsItsLineOnALineOfItsOwn(t *testing.T) {
	w := newWorld(t)
	disk := t.TempDir()
	w.must(os.WriteFile(filepath.Join(disk, ".hostwatch"), []byte("ffeeddcc"), 0o600))
	w.into(disk)
	w.daily(2)
	if got := named(t, disk); got != "ffeeddcc\n00112233\n" {
		t.Fatalf("%q", got)
	}
}

func TestFR_BACKUP_02_V3_AMarkAnotherUserOwnsIsReplaced(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into any file")
	}
	w := newWorld(t)
	disk := t.TempDir()
	w.must(os.WriteFile(filepath.Join(disk, ".hostwatch"), []byte("ffeeddcc\n"), 0o400))
	w.into(disk)
	w.daily(1)
	if got := named(t, disk); got != "ffeeddcc\n00112233\n" {
		t.Fatalf("%q", got)
	}
}

func TestFR_BACKUP_04_PowerLossTheListLearnsWhatHappenedToAFileOnlyOnceTheFolderIsOnDisk(t *testing.T) {
	w := newWorld(t)
	w.exec("UPDATE backup_settings SET keep_count = 1")
	run, err := w.s.begin(t.Context(), "manual", nil, nil)
	w.must(err)
	_, _, _, err = w.s.archive(t.Context(), run)
	w.must(err)
	var seen []string
	real := syncFile
	defer func() { syncFile = real }()
	syncFile = func(f *os.File) error {
		if filepath.Base(f.Name()) == "backups" {
			seen = append(seen, fmt.Sprintf("%d %s %v", len(archives(t, w.folder())), w.runs()[0].Status, w.runs()[0].LocalPath != nil))
		}
		return real(f)
	}
	w.s.Recover(t.Context())
	w.must(w.backup())
	if want := []string{"1 running true", "2 ok true", "1 ok true"}; !slices.Equal(seen, want) || w.runs()[0].LocalPath != nil {
		t.Fatal(seen, w.runs()[0])
	}
}

func TestFR_BACKUP_09_ARestartRemovesWhatItsOwnVerifyLeft(t *testing.T) {
	w := newWorld(t)
	w.must(w.backup())
	mine, theirs := "backup-verify-00112233-0a0b0c0d-42.tmp", "backup-verify-ffeeddcc-0a0b0c0d-42.tmp"
	for _, name := range []string{mine, theirs} {
		w.must(os.WriteFile(filepath.Join(w.folder(), name), nil, 0o600))
	}
	w.restart()
	if got := files(t, w.folder()); slices.Contains(got, mine) || !slices.Contains(got, theirs) {
		t.Fatal(got)
	}
}
