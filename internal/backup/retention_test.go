package backup

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func (w *world) daily(n int) {
	w.t.Helper()
	for range n {
		w.clock.Advance(24 * time.Hour)
		w.must(w.backup())
	}
}

func (w *world) listed() (out []string) {
	w.t.Helper()
	for _, r := range w.runs() {
		if _, err := os.Stat(w.s.resolve(deref(r.LocalPath))); r.Status == "ok" && r.LocalDeletedAt == nil && err == nil {
			out = append(out, filepath.Base(*r.LocalPath))
		}
	}
	slices.Sort(out)
	return out
}

func deref(s *string) string {
	if s == nil {
		return "gone"
	}
	return *s
}

func TestFR_BACKUP_04_1_2_FifteenBackupsLeaveFourteenAndNothingElseIsTouched(t *testing.T) {
	w := newWorld(t)
	w.must(os.MkdirAll(w.folder(), 0o700))
	others := []string{"notes.txt", "backup-20200101T000000Z-00112233.tar.gz", "backup-old.tar.gz", "hostwatch.db"}
	for _, name := range others {
		w.must(os.WriteFile(filepath.Join(w.folder(), name), []byte(name), 0o600))
	}
	w.daily(15)
	got := without(files(t, w.folder()), others...)
	if len(got) != 14 || got[0] != "backup-20270103T000000Z-00112233.tar.gz" || !slices.Equal(got, w.listed()) || len(files(t, w.folder())) != 14+len(others) {
		t.Fatal(files(t, w.folder()))
	}
	first := w.runs()[0]
	if first.LocalDeletedAt == nil || *first.LocalDeletedAt != w.clock.Now().Unix() || first.LocalPath != nil || first.Status != "ok" {
		t.Fatalf("%+v", first)
	}
	w.laws()
}

func TestFR_BACKUP_04_3_AFailedBackupRemovesNothing(t *testing.T) {
	w := newWorld(t)
	w.daily(3)
	before := files(t, w.folder())
	w.exec("UPDATE backup_settings SET keep_count = 1")
	for range 5 {
		ctx, cancel := context.WithCancel(context.Background())
		run, err := w.s.begin(ctx, "manual", nil, nil)
		w.must(err)
		cancel()
		if err := w.s.finish(ctx, run); err == nil {
			t.Fatal("no error")
		}
	}
	if got := files(t, w.folder()); !slices.Equal(got, before) {
		t.Fatal(got)
	}
	w.daily(1)
	if got := files(t, w.folder()); len(got) != 1 || !strings.HasPrefix(got[0], "backup-20270105") {
		t.Fatal(got)
	}
}

func TestFR_BACKUP_04_B3_TheNewestBackupStaysWhenTheClockWasSetBack(t *testing.T) {
	w := newWorld(t)
	w.exec("UPDATE backup_settings SET keep_count = 1")
	w.daily(1)
	w.clock.Jump(-30 * 24 * time.Hour)
	w.must(w.backup())
	if got := files(t, w.folder()); !slices.Equal(got, []string{"backup-20261203T000000Z-00112233.tar.gz"}) || !slices.Equal(got, w.listed()) {
		t.Fatal(got)
	}
}

func TestFR_BACKUP_04_AnArchiveThatWasRemovedByHandDoesNotCount(t *testing.T) {
	w := newWorld(t)
	w.exec("UPDATE backup_settings SET keep_count = 3")
	w.daily(3)
	w.must(os.Remove(filepath.Join(w.folder(), "backup-20270103T000000Z-00112233.tar.gz")))
	w.daily(1)
	want := []string{"backup-20270102T000000Z-00112233.tar.gz", "backup-20270104T000000Z-00112233.tar.gz", "backup-20270105T000000Z-00112233.tar.gz"}
	if got := files(t, w.folder()); !slices.Equal(got, want) {
		t.Fatal(got)
	}
}

func TestFR_BACKUP_04_ArchivesOfAnotherFolderAreCountedAndRemovedWhereTheyAre(t *testing.T) {
	w := newWorld(t)
	w.exec("UPDATE backup_settings SET keep_count = 2")
	w.daily(2)
	other := t.TempDir()
	w.into(other)
	w.daily(1)
	if old, new_ := files(t, w.folder()), files(t, other); len(old) != 1 || len(new_) != 1 {
		t.Fatal(old, new_)
	}
}

func TestFR_BACKUP_04_ARemovalThatFailedIsTriedAgain(t *testing.T) {
	w := newWorld(t)
	w.exec("UPDATE backup_settings SET keep_count = 1")
	w.daily(1)
	stuck := filepath.Join(w.folder(), "backup-20270102T000000Z-00112233.tar.gz")
	w.exec("UPDATE backup_runs SET local_deleted_at = 1")
	w.must(os.Rename(stuck, stuck+".kept"))
	w.must(os.MkdirAll(filepath.Join(stuck, "full"), 0o700))
	w.s.Recover(context.Background())
	if w.last().LocalPath == nil {
		t.Fatal("a file that is still there is forgotten")
	}
	w.must(os.RemoveAll(stuck))
	w.must(os.Rename(stuck+".kept", stuck))
	w.s.Recover(context.Background())
	if w.last().LocalPath != nil || len(files(t, w.folder())) != 0 {
		t.Fatal(files(t, w.folder()))
	}
}

func TestFR_BACKUP_04_OnlyAPatternOfOursIsEverRemoved(t *testing.T) {
	w := newWorld(t)
	w.daily(1)
	precious := filepath.Join(w.data, "precious.tar.gz")
	w.must(os.WriteFile(precious, nil, 0o600))
	w.exec("UPDATE backup_runs SET local_path = 'precious.tar.gz', local_deleted_at = 1")
	w.s.Recover(context.Background())
	if _, err := os.Stat(precious); err != nil {
		t.Fatal(err)
	}
}

func TestFR_BACKUP_02_4_ARestartTidiesWhatWasLeftAndKeepsWhatIsWhole(t *testing.T) {
	w := newWorld(t)
	w.daily(1)
	whole, err := w.s.begin(context.Background(), "manual", nil, nil)
	w.must(err)
	_, _, _, err = w.s.archive(context.Background(), whole)
	w.must(err)
	w.clock.Advance(time.Hour)
	cut, err := w.s.begin(context.Background(), "manual", nil, nil)
	w.must(err)
	_, _, _, err = w.s.archive(context.Background(), cut)
	w.must(err)
	w.must(os.Truncate(w.s.resolve(*cut.LocalPath), 100))
	w.clock.Advance(time.Hour)
	var damaged []storeconfig.BackupRun
	for _, damage := range []func([]byte) []byte{
		func(data []byte) []byte { data[len(data)-6] ^= 1; return data },
		func([]byte) []byte { return repack(t, w.s.resolve(*whole.LocalPath)) },
	} {
		run, err := w.s.begin(context.Background(), "manual", nil, nil)
		w.must(err)
		_, _, _, err = w.s.archive(context.Background(), run)
		w.must(err)
		data, err := os.ReadFile(w.s.resolve(*run.LocalPath))
		w.must(err)
		w.must(os.WriteFile(w.s.resolve(*run.LocalPath), damage(data), 0o600))
		damaged = append(damaged, run)
		w.clock.Advance(time.Second)
	}
	never, err := w.s.begin(context.Background(), "manual", nil, nil)
	w.must(err)
	for _, name := range []string{"backup-20270102T020000Z-00112233.db.tmp", "backup-20270102T020000Z-00112233.db.tmp-journal", "backup-20270102T020000Z-00112233.tar.gz.tmp",
		"backup-20250101T000000Z-00112233-7.tar.gz.tmp", "mine.tmp"} {
		w.must(os.WriteFile(filepath.Join(w.folder(), name), []byte("half"), 0o600))
	}
	w.clock.Advance(time.Hour)
	w.restart()
	runs := w.runs()
	if runs[1].Status != "ok" || runs[2].Status != "failed" || *runs[2].Error != "interrupted" || runs[5].Status != "failed" || runs[5].ID != never.ID {
		t.Fatalf("%+v", runs)
	}
	for i, run := range damaged {
		if got := runs[3+i]; got.ID != run.ID || got.Status != "failed" {
			t.Fatalf("a damaged archive is listed as good: %d %+v", i, got)
		}
		w.must(os.Remove(w.s.resolve(*run.LocalPath)))
	}
	if got := scalar[int64](w, "SELECT last_success_at FROM backup_settings"); got != whole.StartedAt {
		t.Fatal("an adopted backup is as old as its content, not as the restart", got, whole.StartedAt)
	}
	got := files(t, w.folder())
	want := []string{"backup-20270102T000000Z-00112233.tar.gz", "backup-20270102T000000Z-00112233-2.tar.gz", "backup-20270102T010000Z-00112233.tar.gz", "mine.tmp"}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatal(got)
	}
}

func TestFR_BACKUP_02_ARestoredDatabaseDoesNotRemoveTheArchiveItCameFrom(t *testing.T) {
	w := newWorld(t)
	w.must(w.backup())
	source := w.s.resolve(*w.last().LocalPath)
	restored := secondHub(t, source)
	other := New(restored.Hostwatch, w.data, w.clock, w.s.log)
	other.Recover(context.Background())
	if _, err := os.Stat(source); err != nil {
		t.Fatal(err)
	}
	var status string
	w.must(restored.Hostwatch.Reader.Do(context.Background(), func(tx *sqlitex.Tx) error {
		return tx.QueryRow("SELECT status FROM backup_runs").Scan(&status)
	}))
	if status != "ok" {
		t.Fatal(status)
	}
}

func repack(t *testing.T, path string) []byte {
	t.Helper()
	content := entries(t, path)
	content["hostwatch.db"][len(content["hostwatch.db"])-1] ^= 1
	return pack(t, []string{"hostwatch.db", "manifest.json"}, content)
}

func TestFR_BACKUP_04_EveryKillBeforeRetentionLeavesOneArchiveMoreUntilABackupFinishes(t *testing.T) {
	w := newWorld(t)
	w.exec("UPDATE backup_settings SET keep_count = 2")
	w.daily(2)
	for range 2 {
		w.clock.Advance(time.Hour)
		run, err := w.s.begin(context.Background(), "manual", nil, nil)
		w.must(err)
		_, _, _, err = w.s.archive(context.Background(), run)
		w.must(err)
		w.restart()
	}
	if got := w.listed(); len(got) != 4 {
		t.Fatal("two archives that a kill left unpruned:", got)
	}
	w.daily(1)
	if got := w.listed(); len(got) != 2 || !slices.Equal(got, files(t, w.folder())) {
		t.Fatal(got, files(t, w.folder()))
	}
}

func TestFR_BACKUP_04_B3_ANameInTheListIsNotGivenToALaterBackup(t *testing.T) {
	w := newWorld(t)
	w.exec("UPDATE backup_settings SET keep_count = 1")
	w.must(w.backup())
	w.must(os.Remove(w.s.resolve(*w.last().LocalPath)))
	w.must(w.backup())
	if w.last().LocalPath == nil || !slices.Equal(files(t, w.folder()), []string{filepath.Base(*w.last().LocalPath)}) {
		t.Fatal("the newest backup was removed in place of the one that was gone", files(t, w.folder()), w.runs())
	}
	unrecorded, err := w.s.begin(t.Context(), "scheduled", nil, nil)
	w.must(err)
	w.must(w.backup())
	w.s.Recover(t.Context())
	for _, r := range w.runs() {
		if r.ID == unrecorded.ID && r.Status != "failed" {
			t.Fatalf("a backup that never ran took the archive of another: %+v", r)
		}
	}
}

func TestFR_BACKUP_04_B3_AnArchiveThatFailedVerifyDoesNotPushAGoodOneOut(t *testing.T) {
	w := newWorld(t)
	w.exec("UPDATE backup_settings SET keep_count = 2")
	w.daily(3)
	good := filepath.Base(*w.runs()[1].LocalPath)
	bad := filepath.Base(*w.last().LocalPath)
	w.exec("UPDATE backup_runs SET error = 'verify_failed' WHERE id = ?", w.last().ID)
	w.daily(1)
	if got := files(t, w.folder()); !slices.Contains(got, good) || !slices.Contains(got, bad) || len(got) != 3 {
		t.Fatal("the archive that cannot be used counts as one of the good ones", got)
	}
	w.daily(1)
	if got := files(t, w.folder()); slices.Contains(got, good) || slices.Contains(got, bad) || len(got) != 2 {
		t.Fatal("old archives stay for ever", got)
	}
}
