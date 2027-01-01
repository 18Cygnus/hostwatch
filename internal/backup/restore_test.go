package backup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"testing/fstest"
	"time"

	"github.com/18cygnus/hostwatch/internal/secrets"
	"github.com/18cygnus/hostwatch/internal/store/migrations"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

func id(prefix string, n int) string { return fmt.Sprintf("%s_%026d", prefix, n) }

func populate(w *world) {
	w.t.Helper()
	admin, viewer := id("usr", 1), id("usr", 2)
	w.exec("INSERT INTO users (id, email, display_name, role, created_via) VALUES (?, 'owner@example.net', 'Owner', 'admin', 'bootstrap')", admin)
	w.exec("INSERT INTO users (id, email, display_name, role, created_via, disabled_at) VALUES (?, 'gone@example.net', 'Gone', 'viewer', 'invite', 5)", viewer)
	for n, revoked := range []any{nil, 7} {
		reason := any(nil)
		if revoked != nil {
			reason = "logout"
		}
		w.exec("INSERT INTO sessions (id, user_id, token_hash, csrf_token, expires_at, revoked_at, revoked_reason) VALUES (?, ?, printf('%064d', ?), printf('%032d', 0), 9999999999, ?, ?)",
			id("ses", n), admin, n, revoked, reason)
		w.exec("INSERT INTO api_tokens (id, user_id, name, token_hash, token_prefix, scope, revoked_at) VALUES (?, ?, 't', printf('%064d', ?), 'hwt_TEST', 'read', ?)",
			id("tok", n), admin, n, revoked)
		w.exec("INSERT INTO enrollment_tokens (id, token_hash, token_prefix, expires_at, revoked_at) VALUES (?, printf('%064d', ?), 'hwe_TEST', 9999999999, ?)",
			id("tok", 10+n), n, revoked)
	}
	w.exec("INSERT INTO invites (id, token_hash, token_prefix, role, expires_at) VALUES (?, printf('%064d', 1), 'hwi_TEST', 'admin', 9999999999)", id("inv", 1))
	w.exec("INSERT INTO invites (id, token_hash, token_prefix, role, expires_at, used_at, used_by) VALUES (?, printf('%064d', 2), 'hwi_TEST', 'viewer', 9999999999, 8, ?)", id("inv", 2), viewer)
	for n := range 3 {
		w.exec("INSERT INTO hosts (id, name, agent_secret_hash) VALUES (?, 'host-' || ?, printf('%064d', ?))", id("hst", n), n, n)
	}
	w.exec("INSERT INTO notification_channels (id, name, type, config_enc) VALUES (?, 'Phone', 'ntfy', x'0100')", id("chn", 1))
}

func dump(w *world, table string) string {
	w.t.Helper()
	var out strings.Builder
	w.must(w.db.Hostwatch.Reader.Do(context.Background(), func(tx *sqlitex.Tx) error {
		rows, err := tx.Query("SELECT * FROM " + table + " ORDER BY 1, 2")
		if err != nil {
			return err
		}
		defer rows.Close()
		columns, err := rows.Columns()
		if err != nil {
			return err
		}
		for rows.Next() {
			values := make([]any, len(columns))
			into := make([]any, len(columns))
			for i := range values {
				into[i] = &values[i]
			}
			if err := rows.Scan(into...); err != nil {
				return err
			}
			fmt.Fprintln(&out, values...)
		}
		return rows.Err()
	}))
	return out.String()
}

func tables(w *world) []string {
	w.t.Helper()
	return strings.Split(scalar[string](w, "SELECT group_concat(name) FROM sqlite_schema WHERE type = 'table'"), ",")
}

func (w *world) archive() string {
	w.t.Helper()
	w.clock.Advance(time.Second)
	w.must(w.backup())
	return w.s.resolve(*w.last().LocalPath)
}

func keyed(t *testing.T, w *world) (configDir string) {
	t.Helper()
	configDir = t.TempDir()
	key, err := secrets.Create(t.Context(), configDir)
	if err != nil {
		t.Fatal(err)
	}
	w.exec("UPDATE secret_meta SET master_key_id = ?", key.ID())
	return configDir
}

func options(archive, data, config string) RestoreOptions {
	return RestoreOptions{Archive: archive, DataDir: data, ConfigDir: config, Clock: testkit.NewClock(),
		Lookup: func(string) (string, bool) { return "", false }}
}

func hubIn(t testing.TB, data string) *world {
	t.Helper()
	w := &world{t: t, data: data, clock: testkit.NewClock(), log: &text{}}
	w.open()
	return w
}

func sha(data []byte) []byte {
	sum := sha256.Sum256(data)
	return sum[:6]
}

func folder(t testing.TB, dir string) string {
	t.Helper()
	var out strings.Builder
	if err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == dir {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		if d.IsDir() {
			fmt.Fprintln(&out, rel+"/")
			return nil
		}
		data, err := os.ReadFile(path)
		fmt.Fprintf(&out, "%s %d %x\n", rel, len(data), sha(data))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestFR_BACKUP_10_1_R2_RestoreIntoAnEmptyFolderGivesEverythingThatWasThere(t *testing.T) {
	w := newWorld(t)
	config := keyed(t, w)
	populate(w)
	archive := w.archive()
	data := t.TempDir()
	r, err := Restore(t.Context(), options(archive, data, config))
	if err != nil {
		t.Fatal(err)
	}
	got := hubIn(t, data)
	changed := []string{"sessions", "api_tokens", "enrollment_tokens", "invites", "hub_settings", "backup_runs", "backup_settings", "audit_events"}
	for _, table := range tables(w) {
		if !slices.Contains(changed, table) && dump(got, table) != dump(w, table) {
			t.Errorf("%s differs:\n%s\nwant\n%s", table, dump(got, table), dump(w, table))
		}
	}
	if r.Kept != "" || r.Key != "" || r.Hosts != 3 || len(r.Users) != 2 || r.Users[0].Email != "gone@example.net" || !r.Users[0].Disabled ||
		r.Users[1].Role != "admin" || r.Users[1].Disabled {
		t.Fatalf("%+v", r)
	}
	if info, err := os.Stat(filepath.Join(data, "hostwatch.db")); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal(info, err)
	}
	for _, name := range files(t, data) {
		if !slices.Contains([]string{"hostwatch.db", "hostwatch.db-wal", "hostwatch.db-shm", "metrics.db", "metrics.db-wal", "metrics.db-shm", "hub.lock"}, name) {
			t.Error("left behind:", name)
		}
	}
}

func TestFR_BACKUP_10_3_R4_AC_SEC_15_NothingThatLetsSomebodyInSurvives(t *testing.T) {
	for _, keep := range []bool{false, true} {
		w := newWorld(t)
		config := keyed(t, w)
		populate(w)
		data := t.TempDir()
		o := options(w.archive(), data, config)
		o.KeepAPITokens = keep
		r, err := Restore(t.Context(), o)
		if err != nil {
			t.Fatal(err)
		}
		now := o.Clock.Now().Unix()
		got := hubIn(t, data)
		live := func(table string) int {
			return scalar[int](got, "SELECT count(*) FROM "+table+" WHERE revoked_at IS NULL")
		}
		if live("sessions") != 0 || live("enrollment_tokens") != 0 || scalar[int](got, "SELECT count(*) FROM invites WHERE revoked_at IS NULL AND used_at IS NULL") != 0 {
			t.Fatal("a session, enrollment token or invite still works")
		}
		if want := map[bool]int{false: 0, true: 1}[keep]; live("api_tokens") != want {
			t.Fatal("api tokens alive:", live("api_tokens"), want)
		}
		if scalar[string](got, "SELECT group_concat(revoked_reason || ':' || revoked_at) FROM (SELECT * FROM sessions ORDER BY id)") != fmt.Sprintf("restore:%d,logout:7", now) {
			t.Fatal("an earlier revocation was rewritten, or the reason is wrong")
		}
		if scalar[int](got, "SELECT count(*) FROM invites WHERE used_at = 8 AND revoked_at IS NULL") != 1 {
			t.Fatal("a used invite was changed")
		}
		if r.Sessions != 1 || r.EnrollmentTokens != 1 || r.Invites != 1 || r.APITokens != map[bool]int{false: 1, true: 0}[keep] {
			t.Fatalf("%+v", r.RestoredState)
		}
		if a := scalar[string](got, "SELECT group_concat(actor_label || ' ' || action || ' ' || (meta_json ->> 'keep_api_tokens')) FROM audit_events WHERE action = 'cli.restore'"); a != fmt.Sprintf("cli cli.restore %d", map[bool]int{true: 1}[keep]) {
			t.Fatal(a)
		}
	}
}

func TestFR_BACKUP_10_11_TheHubKnowsWhenAndFromWhenItWasRestored(t *testing.T) {
	w := newWorld(t)
	config := keyed(t, w)
	w.must(w.backup())
	before := scalar[string](w, "SELECT finished_at || ' ' || sha256 || ' ' || size_bytes FROM backup_runs")
	w.exec("UPDATE backup_runs SET size_bytes = 1")
	before = strings.Replace(before, before[strings.LastIndex(before, " "):], " 1", 1)
	w.clock.Advance(time.Hour)
	archive := w.archive()
	taken := w.last().StartedAt
	for grace, want := range map[*time.Duration]int64{nil: 600, new(30 * time.Minute): 1800, new(time.Duration(0)): 0} {
		data := t.TempDir()
		o := options(archive, data, config)
		o.Grace = grace
		later := testkit.NewClock()
		later.Advance(72 * time.Hour)
		o.Clock = later
		r, err := Restore(t.Context(), o)
		if err != nil {
			t.Fatal(err)
		}
		got := hubIn(t, data)
		now := later.Now().Unix()
		if at := scalar[string](got, "SELECT restored_at || ' ' || restored_backup_at || ' ' || restore_grace_seconds FROM hub_settings"); at != fmt.Sprintf("%d %d %d", now, taken, want) {
			t.Fatal(at, now, taken, want)
		}
		if r.GraceUntil.Unix() != now+want || r.CreatedAt.Unix() != taken {
			t.Fatal(r.GraceUntil, r.CreatedAt)
		}
		info, err := os.Stat(archive)
		if err != nil {
			t.Fatal(err)
		}
		runs := got.runs()
		own := runs[len(runs)-1]
		finished := scalar[int64](got, "SELECT finished_at FROM backup_runs WHERE id = ?", own.ID)
		if own.Status != "ok" || own.Error != nil || finished != taken || *own.SHA256 != *w.last().SHA256 || *own.SizeBytes != info.Size() {
			t.Fatalf("the backup that was restored is listed as %+v", own)
		}
		if len(runs) != 2 || scalar[string](got, "SELECT finished_at || ' ' || sha256 || ' ' || size_bytes FROM backup_runs WHERE id = ?", runs[0].ID) != before {
			t.Fatalf("an earlier backup was rewritten %+v", runs[0])
		}
		if last := scalar[int64](got, "SELECT last_success_at FROM backup_settings"); last != taken {
			t.Fatal(last, taken)
		}
	}
}

func TestFR_BACKUP_10_R5_ACopyInAnotherFolderLeavesTheArchivesOfTheOriginalAlone(t *testing.T) {
	for name, relative := range map[string]bool{"absolute folder": false, "folder beside the data": true} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			w := newWorldIn(t, filepath.Join(root, "real", "data"))
			config := keyed(t, w)
			shared := filepath.Join(root, "real", "kept")
			w.must(os.MkdirAll(shared, 0o700))
			setting := shared
			if relative {
				setting = "../kept"
			}
			w.exec("UPDATE backup_settings SET local_dir = ?, keep_count = 1", setting)
			w.must(w.s.mark(t.Context(), shared, true))
			archive := w.archive()
			before := folder(t, shared)
			drill := filepath.Join(root, "real", "drill")
			w.must(os.MkdirAll(drill, 0o700))
			r, err := Restore(t.Context(), options(archive, drill, config))
			if err != nil {
				t.Fatal(err)
			}
			if r.OldFolder != setting {
				t.Fatal(r.OldFolder)
			}
			got := hubIn(t, drill)
			got.clock.Advance(48 * time.Hour)
			got.s.Recover(t.Context())
			for range 3 {
				got.clock.Advance(time.Hour)
				got.must(got.s.scheduled(t.Context()))
				got.must(got.backup())
			}
			if after := folder(t, shared); after != before {
				t.Fatalf("the drill touched the original's archives:\n%s\nwas\n%s", after, before)
			}
			if local := scalar[string](got, "SELECT local_dir FROM backup_settings"); local != "backups" || len(files(t, filepath.Join(drill, "backups"))) == 0 {
				t.Fatal(local)
			}
		})
	}
}

func TestFR_BACKUP_10_C6_ABackupFolderOutsideTheDataFolderIsUsedAgainOnlyWhenAsked(t *testing.T) {
	for name, c := range map[string]struct {
		setting string
		ask     bool
		left    bool
	}{
		"another disk":                    {"disk", false, true},
		"another disk, asked for":         {"disk", true, false},
		"beside the data folder":          {"../disk", false, true},
		"a folder inside the data folder": {"inside", false, false},
		"its full path":                   {"full", false, false},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			w := newWorldIn(t, filepath.Join(root, "data"))
			config := keyed(t, w)
			dir, setting := filepath.Join(root, "disk"), c.setting
			switch c.setting {
			case "disk":
				setting = dir
			case "inside":
				dir = filepath.Join(w.data, "inside")
			case "full":
				dir = filepath.Join(w.data, "inside")
				setting = dir
			}
			w.must(os.MkdirAll(dir, 0o700))
			w.exec("UPDATE backup_settings SET local_dir = ?, keep_count = 1", setting)
			w.must(w.s.mark(t.Context(), dir, true))
			archive := w.archive()
			before := folder(t, dir)
			w.stop()
			link := filepath.Join(root, "link")
			w.must(os.Symlink(w.data, link))
			o := options(archive, link, config)
			o.KeepBackupTargets = c.ask
			r, err := Restore(t.Context(), o)
			if err != nil {
				t.Fatal(err)
			}
			got := hubIn(t, w.data)
			local := scalar[string](got, "SELECT local_dir FROM backup_settings")
			listed := scalar[int](got, "SELECT count(*) FROM backup_runs WHERE local_path IS NOT NULL")
			got.clock.Advance(48 * time.Hour)
			got.s.Recover(t.Context())
			got.must(got.backup())
			got.clock.Advance(time.Hour)
			got.must(got.backup())
			if c.left {
				if r.OldFolder != setting || local != "backups" || listed != 0 || folder(t, dir) != before {
					t.Fatalf("old %q, now %q, %d listed, the old folder:\n%s", r.OldFolder, local, listed, folder(t, dir))
				}
				return
			}
			if r.OldFolder != "" || local != setting || listed != 1 || folder(t, dir) == before {
				t.Fatalf("old %q, now %q, %d listed, the folder:\n%s", r.OldFolder, local, listed, folder(t, dir))
			}
		})
	}
}

func TestFR_BACKUP_10_4_B3_06_AnotherOrNoMasterKeyIsSaid(t *testing.T) {
	w := newWorld(t)
	keyed(t, w)
	archive := w.archive()
	other := t.TempDir()
	if _, err := secrets.Create(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	for config, want := range map[string]string{other: OtherKey, t.TempDir(): NoKey} {
		r, err := Restore(t.Context(), options(archive, t.TempDir(), config))
		if err != nil || r.Key != want {
			t.Fatal(r.Key, want, err)
		}
		if got := files(t, config); want == NoKey && len(got) != 0 {
			t.Fatal("restore made a key", got)
		}
	}
	w.must(os.WriteFile(filepath.Join(other, "master.key"), []byte("nonsense"), 0o600))
	data := t.TempDir()
	if _, err := Restore(t.Context(), options(archive, data, other)); !errors.Is(err, secrets.ErrConfig) || len(files(t, data)) != 0 {
		t.Fatal(err, files(t, data))
	}
}

func TestFR_BACKUP_10_B3_06_AnOlderDatabaseIsMigratedForward(t *testing.T) {
	w := newWorld(t)
	config := keyed(t, w)
	populate(w)
	archive := w.archive()
	data := t.TempDir()
	o := options(archive, data, config)
	o.migrations = newer(t, addTable)
	if _, err := Restore(t.Context(), o); err != nil {
		t.Fatal(err)
	}
	got := &world{t: t, data: data, clock: testkit.NewClock(), log: &text{}, migrations: newer(t, addTable)}
	got.open()
	if schema(got) != "1,2,3" || scalar[int](got, "SELECT count(*) FROM hosts") != 3 || scalar[int](got, "SELECT count(*) FROM backup_runs") != 1 {
		t.Fatal(schema(got))
	}
}

func TestFR_BACKUP_10_B3_08_AMigrationThatFailsLeavesTheHubAlone(t *testing.T) {
	w := newWorld(t)
	config := keyed(t, w)
	archive := w.archive()
	w.stop()
	before := folder(t, w.data)
	o := options(archive, w.data, config)
	o.migrations = newer(t, "INSERT INTO no_such_table VALUES (1);")
	_, err := Restore(t.Context(), o)
	if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("made by hostwatch %q", w.manifestIn(archive).AppVersion)) || !strings.Contains(err.Error(), "run the version you had before") {
		t.Fatal(err)
	}
	if after := folder(t, w.data); after != before {
		t.Fatalf("%s\nwas\n%s", after, before)
	}
}

func (w *world) manifestIn(archive string) Manifest { return manifestOf(w.t, entries(w.t, archive)) }

func TestFR_BACKUP_10_R1_TheDatabaseThatWasThereIsKeptWholeWithWhatItsLogHeld(t *testing.T) {
	w := newWorld(t)
	config := keyed(t, w)
	archive := w.archive()
	w.exec("INSERT INTO tags (id, name) VALUES (?, 'after-the-backup')", id("tag", 1))
	crashed := t.TempDir()
	for _, name := range []string{"hostwatch.db", "hostwatch.db-wal"} {
		data, err := os.ReadFile(filepath.Join(w.data, name))
		if err != nil || len(data) == 0 {
			t.Fatal(name, len(data), err)
		}
		w.must(os.WriteFile(filepath.Join(crashed, name), data, 0o600))
	}
	for round, names := range []string{"after-the-backup", ""} {
		r, err := Restore(t.Context(), options(archive, crashed, config))
		if err != nil {
			t.Fatal(err)
		}
		kept := t.TempDir()
		data, err := os.ReadFile(r.Kept)
		if err != nil || !strings.HasPrefix(filepath.Base(r.Kept), "hostwatch.db.before-restore-2027") || filepath.Dir(r.Kept) != crashed {
			t.Fatal(r.Kept, err)
		}
		w.must(os.WriteFile(filepath.Join(kept, "hostwatch.db"), data, 0o600))
		old := hubIn(t, kept)
		if got := scalar[string](old, "SELECT coalesce(group_concat(name), '') FROM tags"); got != names {
			t.Fatal(round, got)
		}
		restored := hubIn(t, crashed)
		if n := scalar[int](restored, "SELECT count(*) FROM tags"); n != 0 {
			t.Fatal("the old log was applied to the new database", n)
		}
		restored.stop()
	}
	if n := len(slices.DeleteFunc(files(t, crashed), func(n string) bool { return !strings.Contains(n, "before-restore") })); n != 2 {
		t.Fatal("the second restore in the same second overwrote the first kept copy", files(t, crashed))
	}
}

func TestFR_BACKUP_10_R1_ADamagedDatabaseIsKeptAsItIs(t *testing.T) {
	w := newWorld(t)
	config := keyed(t, w)
	archive := w.archive()
	for name, parts := range map[string]map[string]string{
		"garbage":            {"hostwatch.db": strings.Repeat("junk", 4096)},
		"garbage with a log": {"hostwatch.db": strings.Repeat("junk", 4096), "hostwatch.db-wal": "log", "hostwatch.db-journal": "journal"},
		"only a log":         {"hostwatch.db-wal": "log"},
	} {
		t.Run(name, func(t *testing.T) {
			data := t.TempDir()
			for file, content := range parts {
				w.must(os.WriteFile(filepath.Join(data, file), []byte(content), 0o600))
			}
			r, err := Restore(t.Context(), options(archive, data, config))
			if err != nil {
				t.Fatal(err)
			}
			all := ""
			for _, name := range files(t, data) {
				if strings.HasPrefix(name, filepath.Base(r.Kept)) {
					content, _ := os.ReadFile(filepath.Join(data, name))
					all += string(content)
				}
			}
			for file, content := range parts {
				if !strings.Contains(all, content) {
					t.Error(file, "was not kept", files(t, data))
				}
			}
			if _, err := os.Lstat(filepath.Join(data, "hostwatch.db-journal")); !errors.Is(err, fs.ErrNotExist) {
				t.Fatal("the old journal lies next to the new database", err)
			}
			if log, _ := os.ReadFile(filepath.Join(data, "hostwatch.db-wal")); strings.Contains(string(log), "log") && len(log) == 3 {
				t.Fatal("the old log lies next to the new database")
			}
			if n := scalar[int](hubIn(t, data), "SELECT count(*) FROM hub_settings"); n != 1 {
				t.Fatal(n)
			}
		})
	}
}

func TestFR_BACKUP_10_C3_AFolderThatAnEmptyHubMarkedTakesTheRestoredHubsBackups(t *testing.T) {
	w := newWorld(t)
	config := keyed(t, w)
	archive := w.archive()
	empty := newWorld(t)
	empty.exec("UPDATE hub_settings SET instance_id = 'ffeeddccbbaa99887766554433221100'")
	empty.must(empty.backup())
	empty.stop()
	if _, err := Restore(t.Context(), options(archive, empty.data, config)); err != nil {
		t.Fatal(err)
	}
	got := hubIn(t, empty.data)
	got.clock.Advance(48 * time.Hour)
	got.s.Recover(t.Context())
	got.must(got.s.scheduled(t.Context()))
	if row := got.last(); row.Trigger != "scheduled" || row.Status != "ok" {
		t.Fatalf("%+v", row)
	}
}

func TestFR_BACKUP_10_ACopyOfTheBackupsFolderOnANewMachineTakesTheNextBackup(t *testing.T) {
	w := newWorld(t)
	config := keyed(t, w)
	archive := w.archive()
	content, err := os.ReadFile(archive)
	w.must(err)
	w.stop()
	w.must(os.RemoveAll(w.data))
	w.must(os.MkdirAll(filepath.Dir(archive), 0o700))
	w.must(os.WriteFile(archive, content, 0o600))
	if _, err := Restore(t.Context(), options(archive, w.data, config)); err != nil {
		t.Fatal(err)
	}
	w.open()
	w.clock.Advance(48 * time.Hour)
	w.s.Recover(t.Context())
	w.must(w.s.scheduled(t.Context()))
	if row := w.last(); row.Trigger != "scheduled" || row.Status != "ok" {
		t.Fatalf("%+v", row)
	}
}

func TestFR_BACKUP_10_R1_V2_ARestoreThatCannotSwapLeavesNoMarkItMade(t *testing.T) {
	w := newWorld(t)
	config := keyed(t, w)
	archive := w.archive()
	for name, had := range map[string]bool{"no mark before": false, "its mark was there": true} {
		t.Run(name, func(t *testing.T) {
			data := t.TempDir()
			backups := filepath.Join(data, "backups")
			w.must(os.Mkdir(backups, 0o700))
			if had {
				w.must(os.WriteFile(filepath.Join(backups, markOf(w)), nil, 0o600))
			}
			w.must(os.Symlink(filepath.Join(w.data, "hostwatch.db"), filepath.Join(data, "hostwatch.db")))
			before := folder(t, backups)
			if _, err := Restore(t.Context(), options(archive, data, config)); err == nil {
				t.Fatal("restored over a link")
			}
			if after := folder(t, backups); after != before {
				t.Fatalf("%q, was %q", after, before)
			}
		})
	}
}

func TestFR_BACKUP_10_R1_ALinkInPlaceOfTheDatabaseIsNotReplaced(t *testing.T) {
	w := newWorld(t)
	config := keyed(t, w)
	archive := w.archive()
	data := t.TempDir()
	w.must(os.Symlink(filepath.Join(w.data, "hostwatch.db"), filepath.Join(data, "hostwatch.db")))
	if _, err := Restore(t.Context(), options(archive, data, config)); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatal(err)
	}
}

func TestFR_BACKUP_10_ADataFolderGivenAsARelativePathIsRestored(t *testing.T) {
	w := newWorld(t)
	config := keyed(t, w)
	archive := w.archive()
	root := t.TempDir()
	w.must(os.Mkdir(filepath.Join(root, "data"), 0o700))
	t.Chdir(root)
	if _, err := Restore(t.Context(), options(archive, "data", config)); err != nil {
		t.Fatal(err)
	}
	r, err := Restore(t.Context(), options(archive, "data", config))
	if err != nil || !filepath.IsAbs(r.Kept) || scalar[int](hubIn(t, filepath.Join(root, "data")), "SELECT count(*) FROM hub_settings") != 1 {
		t.Fatal(r.Kept, err)
	}
}

func TestFR_BACKUP_10_5_ARunningHubIsNotRestoredOver(t *testing.T) {
	w := newWorld(t)
	config := keyed(t, w)
	archive := w.archive()
	before := scalar[string](w, "SELECT instance_id FROM hub_settings")
	_, err := Restore(t.Context(), options(archive, w.data, config))
	if err == nil || !strings.Contains(err.Error(), "stop the hub first") {
		t.Fatal(err)
	}
	if scalar[string](w, "SELECT instance_id FROM hub_settings") != before || scalar[int](w, "SELECT count(*) FROM audit_events WHERE action = 'cli.restore'") != 0 {
		t.Fatal("the running hub was changed")
	}
}

func TestFR_BACKUP_10_B3_02_AFolderThatCannotBeWrittenIsLeftAsItWas(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes anywhere")
	}
	w := newWorld(t)
	config := keyed(t, w)
	archive := w.archive()
	w.stop()
	data := filepath.Join(t.TempDir(), "data")
	w.must(os.Rename(w.data, data))
	archive = filepath.Join(data, "backups", filepath.Base(archive))
	before := folder(t, data)
	w.must(os.Chmod(data, 0o500))
	t.Cleanup(func() { os.Chmod(data, 0o700) })
	if _, err := Restore(t.Context(), options(archive, data, config)); !errors.Is(err, fs.ErrPermission) {
		t.Fatal(err)
	}
	if after := folder(t, data); after != before {
		t.Fatal(after, before)
	}
}

func TestFR_BACKUP_10_B3_02_AFullDiskAtAnyPointLeavesTheHubAsItWas(t *testing.T) {
	disk, inside := onTmpfs(t, "size=64m")
	if !inside {
		return
	}
	source := newWorld(t)
	config := keyed(t, source)
	grow(source, 2)
	archive := source.archive()
	old := newWorld(t)
	old.exec("INSERT INTO tags (id, name) VALUES (?, 'the-old-hub')", id("tag", 1))
	old.stop()
	original, err := os.ReadFile(filepath.Join(old.data, "hostwatch.db"))
	old.must(err)
	failures := map[string]int{}
	for size := len(original) + 64<<10; ; size += 96 << 10 {
		old.must(syscall.Mount("none", disk, "tmpfs", syscall.MS_REMOUNT, fmt.Sprintf("size=%d", 64<<20)))
		data := filepath.Join(disk, "data")
		old.must(os.RemoveAll(data))
		old.must(os.Mkdir(data, 0o700))
		old.must(os.WriteFile(filepath.Join(data, "hostwatch.db"), original, 0o600))
		old.must(syscall.Mount("none", disk, "tmpfs", syscall.MS_REMOUNT, fmt.Sprintf("size=%d", size)))
		_, err := Restore(t.Context(), options(archive, data, config))
		if err == nil {
			break
		}
		failures[fmt.Sprint(errors.Is(err, syscall.ENOSPC))]++
		now, readErr := os.ReadFile(filepath.Join(data, "hostwatch.db"))
		if readErr != nil || !bytes.Equal(now, original) {
			t.Fatalf("disk of %d: %v, and the old database changed: %v", size, err, readErr)
		}
		if left := files(t, data); slices.Contains(left, sqlitex.Staging) {
			t.Fatalf("disk of %d: %v", size, left)
		}
		if size > 32<<20 {
			t.Fatal(err)
		}
	}
	if failures["true"] < 5 || failures["false"] != 0 {
		t.Fatal("the failures were not told as a full disk", failures)
	}
}

const restoring = "HW_RESTORE_KILL"

func TestFR_BACKUP_10_R1_B3_02_KilledBetweenAnyTwoStepsTheHubIsOldOrRestored(t *testing.T) {
	if spec := os.Getenv(restoring); spec != "" {
		f := strings.Split(spec, "|")
		if f[0] == "" {
			fmt.Println("ready")
		}
		step = func(name string) {
			if name == f[0] {
				syscall.Kill(os.Getpid(), syscall.SIGKILL)
			}
		}
		if _, err := Restore(context.Background(), options(f[1], f[2], f[3])); err != nil {
			t.Fatal(err)
		}
		return
	}
	w := newWorld(t)
	config := keyed(t, w)
	grow(w, 2)
	archive := w.archive()
	w.exec("INSERT INTO tags (id, name) VALUES (?, 'the-old-hub')", id("tag", 1))
	wal := map[string][]byte{}
	for _, name := range []string{"hostwatch.db", "hostwatch.db-wal"} {
		data, err := os.ReadFile(filepath.Join(w.data, name))
		w.must(err)
		wal[name] = data
	}
	state := func(data string) string {
		t.Helper()
		got := hubIn(t, data)
		defer got.stop()
		return scalar[string](got, "SELECT coalesce(group_concat(name), '') FROM tags")
	}
	seen := map[string]int{}
	for round, at := range append([]string{"staging", "unpacked", "checked", "prepared"}, make([]string, 30)...) {
		data := t.TempDir()
		for name, content := range wal {
			w.must(os.WriteFile(filepath.Join(data, name), content, 0o600))
		}
		cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$")
		cmd.Env = append(os.Environ(), restoring+"="+strings.Join([]string{at, archive, data, config}, "|"))
		cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
		if at != "" {
			out, err := cmd.CombinedOutput()
			if status := cmd.ProcessState.Sys().(syscall.WaitStatus); status.Signal() != syscall.SIGKILL {
				t.Fatal(at, "was not reached", err, string(out))
			}
			if got := state(data); got != "the-old-hub" {
				t.Fatal("killed at", at, "the hub has tags", got)
			}
		} else {
			out, err := cmd.StdoutPipe()
			w.must(err)
			w.must(cmd.Start())
			line := make([]byte, 6)
			out.Read(line)
			time.Sleep(time.Duration(round-4) * 8 * time.Millisecond)
			cmd.Process.Kill()
			cmd.Wait()
		}
		got := state(data)
		if got != "the-old-hub" && got != "" {
			t.Fatal(got)
		}
		seen[got]++
		if slices.Contains(files(t, data), sqlitex.Staging) {
			t.Fatal("the next start of the hub left the staging folder")
		}
		if _, err := Restore(t.Context(), options(archive, data, config)); err != nil || state(data) != "" {
			t.Fatal("cannot restore after the kill", err)
		}
	}
	t.Log("hub after the kill, old and restored:", seen)
}

func TestFR_BACKUP_10_R1_NoDamageToTheOldDatabaseStopsTheRestore(t *testing.T) {
	w := newWorld(t)
	config := keyed(t, w)
	archive := w.archive()
	w.stop()
	w.open()
	w.exec("INSERT INTO tags (id, name) VALUES (?, 'in-the-log')", id("tag", 1))
	database, err := os.ReadFile(filepath.Join(w.data, "hostwatch.db"))
	w.must(err)
	log, err := os.ReadFile(filepath.Join(w.data, "hostwatch.db-wal"))
	w.must(err)
	format := bytes.Clone(database)
	format[47] = 9
	for name, c := range map[string]struct{ database, log []byte }{
		"cut short by a crash":   {database[:len(database)*9/10], log},
		"an unknown file format": {format, nil},
	} {
		t.Run(name, func(t *testing.T) {
			data := t.TempDir()
			w.must(os.WriteFile(filepath.Join(data, "hostwatch.db"), c.database, 0o600))
			if c.log != nil {
				w.must(os.WriteFile(filepath.Join(data, "hostwatch.db-wal"), c.log, 0o600))
			}
			r, err := Restore(t.Context(), options(archive, data, config))
			if err != nil {
				t.Fatal(err)
			}
			if kept, _ := os.ReadFile(r.Kept + "-wal"); !bytes.Equal(kept, c.log) {
				t.Fatal("the log of the damaged database was not kept", len(kept))
			}
			if n := scalar[int](hubIn(t, data), "SELECT count(*) FROM tags"); n != 0 {
				t.Fatal(n)
			}
		})
	}
}

func atEachStep(t *testing.T, do func(string)) {
	step = do
	t.Cleanup(func() { step = func(string) {} })
}

func TestFR_BACKUP_10_5_TheFolderIsLockedAndTheCopyPrivateUntilTheSwap(t *testing.T) {
	w := newWorld(t)
	config := keyed(t, w)
	archive, data := w.archive(), t.TempDir()
	var reached []string
	atEachStep(t, func(name string) {
		reached = append(reached, name)
		if lock, err := sqlitex.LockDir(data); err == nil {
			lock.Close()
			t.Error("a hub could start at", name)
		}
		if info, err := os.Stat(filepath.Join(data, sqlitex.Staging)); err != nil || info.Mode().Perm() != 0o700 {
			t.Error(name, info, err)
		}
	})
	if _, err := Restore(t.Context(), options(archive, data, config)); err != nil || len(reached) != 4 {
		t.Fatal(reached, err)
	}
}

func TestFR_BACKUP_10_AnArchiveThatChangesAfterItWasCheckedIsRefused(t *testing.T) {
	w := newWorld(t)
	config := keyed(t, w)
	archive, data := w.archive(), t.TempDir()
	w.exec("INSERT INTO tags (id, name) VALUES (?, 'later')", id("tag", 1))
	other, err := os.ReadFile(w.archive())
	w.must(err)
	atEachStep(t, func(name string) {
		if name == "staging" {
			w.must(os.WriteFile(archive, other, 0o600))
		}
	})
	if _, err := Restore(t.Context(), options(archive, data, config)); !errors.Is(err, errArchive) || !strings.Contains(err.Error(), "changed while it was read") {
		t.Fatal(err)
	}
	if left := files(t, data); !slices.Equal(left, []string{"hub.lock"}) {
		t.Fatal(left)
	}
}

func TestFR_BACKUP_10_AnInterruptedCheckWritesNothing(t *testing.T) {
	w := newWorld(t)
	config := keyed(t, w)
	archive, data := w.archive(), t.TempDir()
	atEachStep(t, func(name string) { t.Error("reached", name) })
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Restore(ctx, options(archive, data, config)); !errors.Is(err, context.Canceled) || len(files(t, data)) != 0 {
		t.Fatal(err, files(t, data))
	}
}

func TestFR_BACKUP_10_6_AManifestThatNamesAnotherSchemaThanTheDatabaseIsRefused(t *testing.T) {
	w := newWorld(t)
	config := keyed(t, w)
	w.exec("INSERT INTO schema_migrations (version, name, checksum, app_version, duration_ms) VALUES (3, 'data only', printf('%064d', 0), 'x', 0)")
	content := entries(t, w.archive())
	m := manifestOf(t, content)
	m.SchemaVersion = 2
	archive := filepath.Join(t.TempDir(), "backup.tar.gz")
	w.must(os.WriteFile(archive, packed(t, asMembers(t, m, content["hostwatch.db"])...), 0o600))
	if _, err := Restore(t.Context(), options(archive, t.TempDir(), config)); !errors.Is(err, errArchive) || !strings.Contains(err.Error(), "the manifest says schema 2, the database has 3") {
		t.Fatal(err)
	}
}

func TestFR_BACKUP_10_B3_06_AMetricsDatabaseOfAnOlderReleaseBesideTheRestoreIsBroughtForward(t *testing.T) {
	for name, held := range map[string][]string{"0.1.0-alpha.2": nil, "after the second migration": {"metrics/0002_cert_not_after.sql"}} {
		t.Run(name, func(t *testing.T) { restoreBesideOlder(t, held) })
	}
}

func restoreBesideOlder(t *testing.T, more []string) {
	w := newWorld(t)
	config := keyed(t, w)
	archive := w.archive()
	older := fstest.MapFS{}
	for _, name := range append([]string{"hostwatch/0001_init.sql", "metrics/0001_init.sql"}, more...) {
		data, err := fs.ReadFile(migrations.FS, name)
		if err != nil {
			t.Fatal(err)
		}
		older[name] = &fstest.MapFile{Data: data}
	}
	data := t.TempDir()
	db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: data, Migrations: older})
	if err != nil {
		t.Fatal(err)
	}
	w.must(db.Metrics.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
		_, err := tx.Exec("INSERT INTO host_disks_1m (host_id, mount, ts, used_bytes, total_bytes) VALUES ('hst_old', '/', 60, 855, 1000)")
		return err
	}))
	w.must(db.Close())
	if _, err := Restore(t.Context(), options(archive, data, config)); err != nil {
		t.Fatal(err)
	}
	got := hubIn(t, data)
	var version, column int
	var pct float64
	w.must(got.db.Metrics.Reader.Do(t.Context(), func(tx *sqlitex.Tx) error {
		return tx.QueryRow(`SELECT (SELECT max(version) FROM schema_migrations), count(*), (SELECT used_pct FROM host_disks_1m)
			FROM pragma_table_info('check_state') WHERE name = 'tls_not_after'`).Scan(&version, &column, &pct)
	}))
	if version != 4 || column != 1 || pct != 85.5 {
		t.Fatal(version, column, pct)
	}
}
