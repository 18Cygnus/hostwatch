package sqlitex

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/18cygnus/hostwatch/internal/store/migrations"
)

func withMigrations(t *testing.T, extra map[string]string) fstest.MapFS {
	t.Helper()
	out := fstest.MapFS{}
	for _, name := range fileNames {
		path := name + "/0001_init.sql"
		data, err := fs.ReadFile(migrations.FS, path)
		if err != nil {
			t.Fatal(err)
		}
		out[path] = &fstest.MapFile{Data: data}
	}
	for path, body := range extra {
		out[path] = &fstest.MapFile{Data: []byte(body)}
	}
	return out
}

const diskAlerts = "hostwatch/0002_disk_alerts_off.sql"

func released(t *testing.T, path string) string {
	t.Helper()
	data, err := fs.ReadFile(migrations.FS, path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func openFS(t *testing.T, o Options, fsys fs.FS) (*DB, error) {
	t.Helper()
	db, err := open(t.Context(), o, fsys)
	if err == nil {
		t.Cleanup(func() { db.Close() })
	}
	return db, err
}

func mustOpenFS(t *testing.T, o Options, fsys fs.FS) *DB {
	t.Helper()
	db, err := openFS(t, o, fsys)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func baselineDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	closeDB(t, mustOpenFS(t, Options{Dir: dir}, withMigrations(t, nil)))
	return dir
}

func closeDB(t *testing.T, db *DB) {
	t.Helper()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func state(t *testing.T, dir, name string) string {
	t.Helper()
	return dump(t, rawDB(t, filepath.Join(dir, name+".db"))) +
		scalarRaw(t, dir, name, "SELECT group_concat(version) FROM schema_migrations")
}

func scalarRaw(t *testing.T, dir, name, query string) (v string) {
	t.Helper()
	if err := rawDB(t, filepath.Join(dir, name+".db")).QueryRow(query).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestFR_HUB_08_F2_07_FailedMigrationRollsBackCompletely(t *testing.T) {
	for _, name := range fileNames {
		t.Run(name, func(t *testing.T) {
			dir := baselineDir(t)
			before := state(t, dir, name)
			broken := withMigrations(t, map[string]string{
				name + "/0002_broken.sql": "CREATE TABLE half (n);\nCREATE TRIGGER t AFTER INSERT ON half BEGIN SELECT 1; END;\nINSERT INTO half VALUES (1);\nINSERT INTO missing VALUES (1);\n",
			})
			_, err := openFS(t, Options{Dir: dir}, broken)
			if err == nil || !strings.Contains(err.Error(), "0002_broken") {
				t.Fatalf("error %v, want it to name 0002_broken", err)
			}
			if after := state(t, dir, name); after != before {
				t.Fatalf("database changed:\n%s", after)
			}
		})
	}
}

func TestFR_HUB_08_PendingMigrationsApplyInOrder(t *testing.T) {
	dir := baselineDir(t)
	db := mustOpenFS(t, Options{Dir: dir}, withMigrations(t, map[string]string{
		"hostwatch/0002_add.sql":  "CREATE TABLE extra (n INTEGER) STRICT;\n",
		"hostwatch/0003_fill.sql": "INSERT INTO extra VALUES (3);\n",
	}))
	got := scalar[string](t, db.Hostwatch.Reader, "SELECT group_concat(version || name, ',') FROM schema_migrations")
	if got != "1init,2add,3fill" || scalar[int](t, db.Hostwatch.Reader, "SELECT n FROM extra") != 3 {
		t.Fatalf("applied %q", got)
	}
}

func TestFR_HUB_08_MigrationNumbersMustHaveNoGaps(t *testing.T) {
	_, err := openFS(t, Options{Dir: t.TempDir()}, withMigrations(t, map[string]string{"metrics/0003_gap.sql": "SELECT 1;"}))
	if err == nil || !strings.Contains(err.Error(), "0002") {
		t.Fatalf("error %v, want a numbering error", err)
	}
}

func TestFR_HUB_08_F2_08_EditedMigrationAndNewerDatabaseAreRejected(t *testing.T) {
	const newer = "database was written by a newer hostwatch; install the latest version or restore a backup"
	for _, name := range fileNames {
		t.Run(name+" edited", func(t *testing.T) {
			dir := t.TempDir()
			closeDB(t, openDB(t, Options{Dir: dir}))
			edited := withMigrations(t, nil)
			if name == "metrics" {
				edited[diskAlerts] = &fstest.MapFile{Data: []byte(released(t, diskAlerts))}
			}
			path := name + "/0001_init.sql"
			edited[path].Data = append(edited[path].Data, "\n"...)
			edited[name+"/0002_more.sql"] = &fstest.MapFile{Data: []byte("CREATE TABLE more (n);")}
			edited[name+"/0003_more.sql"] = &fstest.MapFile{Data: []byte("CREATE TABLE most (n);")}
			edited[name+"/0004_more.sql"] = &fstest.MapFile{Data: []byte("CREATE TABLE mostest (n);")}
			before := state(t, dir, name)
			_, err := openFS(t, Options{Dir: dir}, edited)
			if err == nil || !strings.Contains(err.Error(), "must not be edited") {
				t.Fatalf("error %v", err)
			}
			if state(t, dir, name) != before {
				t.Fatal("database changed")
			}
		})
		t.Run(name+" newer", func(t *testing.T) {
			dir := t.TempDir()
			closeDB(t, mustOpenFS(t, Options{Dir: dir}, withMigrations(t, map[string]string{
				name + "/0002_more.sql": "CREATE TABLE more (n);", name + "/0003_more.sql": "CREATE TABLE most (n);", name + "/0004_most.sql": "CREATE TABLE mostly (n);", name + "/0005_last.sql": "CREATE TABLE lastly (n);"})))
			before := state(t, dir, name)
			_, err := Open(t.Context(), Options{Dir: dir})
			if err == nil || !strings.Contains(err.Error(), newer) {
				t.Fatalf("error %v", err)
			}
			if state(t, dir, name) != before {
				t.Fatal("database changed")
			}
		})
	}
}

func TestFR_HUB_08_ForeignDatabaseIsRefused(t *testing.T) {
	for name, statement := range map[string]string{
		"other application id": "PRAGMA application_id = 7",
		"tables without an id": "CREATE TABLE theirs (n)",
		"swapped metrics file": "PRAGMA application_id = 1213680980",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "hostwatch.db")
			if _, err := rawDB(t, path).Exec(statement); err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			_, err = Open(t.Context(), Options{Dir: dir})
			if err == nil || !strings.Contains(err.Error(), "application_id") {
				t.Fatalf("error %v", err)
			}
			after, err := os.ReadFile(path)
			if err != nil || string(after) != string(before) {
				t.Fatalf("foreign file changed, %v", err)
			}
		})
	}
}

func TestFR_HUB_08_ForeignKeysOffRebuild(t *testing.T) {
	const parents = "CREATE TABLE parent (id INTEGER PRIMARY KEY, kind TEXT CHECK (kind = 'a')) STRICT;\n" +
		"CREATE TABLE child (p INTEGER NOT NULL REFERENCES parent(id) ON DELETE CASCADE) STRICT;\n" +
		"INSERT INTO parent VALUES (1, 'a');\nINSERT INTO child VALUES (1);\n"
	rebuild := func(keep string) string {
		return "-- hostwatch:foreign_keys=off\n" +
			"CREATE TABLE parent_new (id INTEGER PRIMARY KEY, kind TEXT CHECK (kind IN ('a', 'b'))) STRICT;\n" +
			"INSERT INTO parent_new SELECT * FROM parent" + keep + ";\n" +
			"DROP TABLE parent;\nALTER TABLE parent_new RENAME TO parent;\n"
	}
	for name, c := range map[string]struct {
		keep, version string
		ok            bool
	}{
		"rows kept": {"", "1,2,3", true},
		"rows lost": {" WHERE id > 1", "1,2", false},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			closeDB(t, mustOpenFS(t, Options{Dir: dir}, withMigrations(t, map[string]string{"hostwatch/0002_parents.sql": parents})))
			db, err := openFS(t, Options{Dir: dir}, withMigrations(t, map[string]string{
				"hostwatch/0002_parents.sql": parents,
				"hostwatch/0003_rebuild.sql": rebuild(c.keep),
			}))
			if (err == nil) != c.ok {
				t.Fatalf("error %v", err)
			}
			if got := scalarRaw(t, dir, "hostwatch", "SELECT group_concat(version) FROM schema_migrations"); got != c.version {
				t.Fatalf("versions %q, want %q", got, c.version)
			}
			if got := scalarRaw(t, dir, "hostwatch", "SELECT (SELECT count(*) FROM parent) || (SELECT count(*) FROM child)"); got != "11" {
				t.Fatalf("parent and child counts %q", got)
			}
			if !c.ok {
				if !strings.Contains(err.Error(), "foreign_key_check") {
					t.Fatalf("error %v", err)
				}
				return
			}
			if err := db.Hostwatch.Writer.Do(t.Context(), func(tx *Tx) error {
				var enforced int
				err := tx.QueryRow("PRAGMA foreign_keys").Scan(&enforced)
				if enforced != 1 {
					t.Errorf("foreign_keys %d after the rebuild", enforced)
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestFR_HUB_08_ForeignKeyViolationWithoutMarkerFails(t *testing.T) {
	dir := baselineDir(t)
	_, err := openFS(t, Options{Dir: dir}, withMigrations(t, map[string]string{
		"hostwatch/0002_orphan.sql": "CREATE TABLE p (id INTEGER PRIMARY KEY); CREATE TABLE c (p INTEGER REFERENCES p(id)); INSERT INTO c VALUES (1);",
	}))
	if err == nil {
		t.Fatal("foreign keys were not enforced during the migration")
	}
}

func TestFR_BACKUP_07_PreUpgradeHook(t *testing.T) {
	next := map[string]string{"hostwatch/0002_add.sql": "CREATE TABLE added (n);", "metrics/0002_add.sql": "CREATE TABLE added (n);"}
	seedDir := func(t *testing.T, configured bool) string {
		dir := t.TempDir()
		db := mustOpenFS(t, Options{Dir: dir}, withMigrations(t, nil))
		if configured {
			exec(t, db.Hostwatch.Writer, "UPDATE hub_settings SET setup_completed_at = 1")
		}
		closeDB(t, db)
		return dir
	}
	calls := 0
	counting := func(context.Context, File) error {
		calls++
		return nil
	}

	t.Run("not called", func(t *testing.T) {
		calls = 0
		mustOpenFS(t, Options{Dir: t.TempDir(), PreUpgrade: counting}, withMigrations(t, next))
		mustOpenFS(t, Options{Dir: seedDir(t, true), PreUpgrade: counting, PreMetrics: counting}, withMigrations(t, nil))
		mustOpenFS(t, Options{Dir: seedDir(t, false), PreUpgrade: counting}, withMigrations(t, next))
		if calls != 0 {
			t.Fatalf("%d calls on a fresh, current or unconfigured database", calls)
		}
	})

	t.Run("runs before the migration and can back up", func(t *testing.T) {
		dir := seedDir(t, true)
		out := filepath.Join(t.TempDir(), "pre.db")
		db := mustOpenFS(t, Options{Dir: dir, PreUpgrade: func(ctx context.Context, f File) error {
			if err := f.Reader.VacuumInto(ctx, out); err != nil {
				return err
			}
			return f.Writer.Do(ctx, execFn("INSERT INTO secret_meta (id) SELECT 1 WHERE 0"))
		}}, withMigrations(t, next))
		var added int
		if err := rawDB(t, out).QueryRow("SELECT count(*) FROM sqlite_schema WHERE name = 'added'").Scan(&added); err != nil || added != 0 {
			t.Fatalf("backup holds the new table: %d %v", added, err)
		}
		if count(t, db.Hostwatch, "added") != 0 {
			t.Fatal("migration did not run")
		}
	})

	t.Run("without a hook a configured hub is not upgraded", func(t *testing.T) {
		dir := seedDir(t, true)
		before := state(t, dir, "hostwatch") + state(t, dir, "metrics")
		_, err := openFS(t, Options{Dir: dir}, withMigrations(t, next))
		if err == nil || !strings.Contains(err.Error(), "start the hub") {
			t.Fatalf("error %v, want it to say to start the hub", err)
		}
		if after := state(t, dir, "hostwatch") + state(t, dir, "metrics"); after != before {
			t.Fatalf("databases changed:\n%s", after)
		}
	})

	t.Run("without a hook new and unconfigured hubs are upgraded", func(t *testing.T) {
		for _, dir := range []string{t.TempDir(), seedDir(t, false)} {
			db := mustOpenFS(t, Options{Dir: dir}, withMigrations(t, next))
			if count(t, db.Hostwatch, "added") != 0 {
				t.Fatal("migration did not run")
			}
		}
	})

	t.Run("a cancelled start reports the cancellation", func(t *testing.T) {
		boom := errors.New("interrupted backup")
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		_, err := open(ctx, Options{Dir: seedDir(t, true), PreUpgrade: func(context.Context, File) error {
			cancel()
			return boom
		}}, withMigrations(t, next))
		if !errors.Is(err, context.Canceled) || !errors.Is(err, boom) {
			t.Fatalf("error %v, want both context.Canceled and the hook error", err)
		}
	})

	metricsOnly := map[string]string{"metrics/0002_add.sql": "CREATE TABLE added (n);"}

	t.Run("a change only in metrics.db is backed up first, once", func(t *testing.T) {
		calls = 0
		dir := seedDir(t, true)
		mustOpenFS(t, Options{Dir: dir, PreMetrics: func(ctx context.Context, f File) error {
			calls++
			var configured int
			if err := f.Reader.Do(ctx, func(tx *Tx) error {
				return tx.QueryRow("SELECT count(setup_completed_at) FROM hub_settings").Scan(&configured)
			}); err != nil || configured != 1 {
				t.Errorf("not the file of hostwatch.db: %d %v", configured, err)
			}
			return nil
		}}, withMigrations(t, metricsOnly))
		if calls != 1 {
			t.Fatal(calls)
		}
	})

	t.Run("a change in both is backed up once", func(t *testing.T) {
		calls = 0
		mustOpenFS(t, Options{Dir: seedDir(t, true), PreUpgrade: counting, PreMetrics: counting}, withMigrations(t, next))
		if calls != 1 {
			t.Fatal(calls)
		}
	})

	t.Run("an unconfigured hub is not backed up for metrics.db", func(t *testing.T) {
		calls = 0
		mustOpenFS(t, Options{Dir: seedDir(t, false), PreMetrics: counting}, withMigrations(t, metricsOnly))
		if calls != 0 {
			t.Fatal(calls)
		}
	})

	t.Run("a failed backup does not stop a change only in metrics.db", func(t *testing.T) {
		var said strings.Builder
		old := slog.Default()
		defer slog.SetDefault(old)
		slog.SetDefault(slog.New(slog.NewTextHandler(&said, nil)))
		db := mustOpenFS(t, Options{Dir: seedDir(t, true), PreMetrics: func(context.Context, File) error {
			return errors.New("disk full")
		}}, withMigrations(t, metricsOnly))
		if count(t, db.Metrics, "added") != 0 || strings.Count(said.String(), "level=WARN") != 1 || !strings.Contains(said.String(), "disk full") {
			t.Fatal(said.String())
		}
	})

	t.Run("a start cancelled during the backup for metrics.db migrates nothing", func(t *testing.T) {
		dir := seedDir(t, true)
		before := state(t, dir, "metrics")
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		_, err := open(ctx, Options{Dir: dir, PreMetrics: func(context.Context, File) error {
			cancel()
			return errors.New("interrupted backup")
		}}, withMigrations(t, metricsOnly))
		if !errors.Is(err, context.Canceled) || state(t, dir, "metrics") != before {
			t.Fatal(err)
		}
	})

	t.Run("without a hook a change only in metrics.db goes on", func(t *testing.T) {
		db := mustOpenFS(t, Options{Dir: seedDir(t, true)}, withMigrations(t, metricsOnly))
		if count(t, db.Metrics, "added") != 0 {
			t.Fatal("migration did not run")
		}
	})

	t.Run("failure stops everything", func(t *testing.T) {
		dir := seedDir(t, true)
		before := state(t, dir, "hostwatch") + state(t, dir, "metrics")
		boom := errors.New("disk full")
		_, err := openFS(t, Options{Dir: dir, PreUpgrade: func(context.Context, File) error { return boom }}, withMigrations(t, next))
		if !errors.Is(err, boom) {
			t.Fatalf("error %v", err)
		}
		if after := state(t, dir, "hostwatch") + state(t, dir, "metrics"); after != before {
			t.Fatalf("databases changed:\n%s", after)
		}
	})
}

func TestFR_HUB_08_F2_12_ResetMetrics(t *testing.T) {
	seed := func(t *testing.T) string {
		dir := t.TempDir()
		db := openDB(t, Options{Dir: dir})
		exec(t, db.Hostwatch.Writer, "CREATE TABLE k (n)")
		exec(t, db.Hostwatch.Writer, "INSERT INTO k VALUES (1)")
		exec(t, db.Metrics.Writer, "INSERT INTO metrics_meta (key, value) VALUES ('kept', '1')")
		closeDB(t, db)
		return dir
	}
	breakChecksum := func(t *testing.T, dir string) {
		if _, err := rawDB(t, filepath.Join(dir, "metrics.db")).Exec("UPDATE schema_migrations SET checksum = printf('%064d', 0)"); err != nil {
			t.Fatal(err)
		}
	}
	garbage := func(t *testing.T, dir string) {
		if err := os.WriteFile(filepath.Join(dir, "metrics.db"), []byte(strings.Repeat("not a database ", 100)), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("a healthy metrics.db is kept", func(t *testing.T) {
		dir := seed(t)
		db := openDB(t, Options{Dir: dir, ResetMetrics: true})
		if count(t, db.Metrics, "metrics_meta") != 1 {
			t.Fatal("metrics were reset without a failure")
		}
	})
	for name, damage := range maps.All(map[string]func(*testing.T, string){"migration fails": breakChecksum, "file is garbage": garbage}) {
		t.Run(name, func(t *testing.T) {
			dir := seed(t)
			damage(t, dir)
			if _, err := Open(t.Context(), Options{Dir: dir}); err == nil || !strings.HasPrefix(err.Error(), "metrics.db: ") {
				t.Fatalf("without the flag: %v", err)
			}
			damaged, err := os.ReadFile(filepath.Join(dir, "metrics.db"))
			if err != nil {
				t.Fatal(err)
			}
			db := openDB(t, Options{Dir: dir, ResetMetrics: true})
			if count(t, db.Metrics, "metrics_meta") != 0 {
				t.Fatal("metrics.db was not recreated")
			}
			if count(t, db.Hostwatch, "k") != 1 {
				t.Fatal("hostwatch.db was touched")
			}
			old, err := os.ReadFile(filepath.Join(dir, "metrics.db.old"))
			if err != nil || len(old) != len(damaged) {
				t.Fatalf("metrics.db.old does not hold the old database: %v", err)
			}
		})
	}
	t.Run("a second failed start keeps the first metrics.db.old", func(t *testing.T) {
		dir := seed(t)
		alwaysFails := withMigrations(t, map[string]string{diskAlerts: released(t, diskAlerts), "metrics/0002_broken.sql": "INSERT INTO missing VALUES (1);"})
		if _, err := openFS(t, Options{Dir: dir, ResetMetrics: true}, alwaysFails); err == nil {
			t.Fatal("first start: want an error")
		}
		kept := "SELECT group_concat(key) FROM metrics_meta"
		old := filepath.Join(dir, "metrics.db.old")
		var got string
		if err := rawDB(t, old).QueryRow(kept).Scan(&got); err != nil || got != "kept" {
			t.Fatalf("after the first start metrics.db.old holds %q, %v", got, err)
		}
		_, err := openFS(t, Options{Dir: dir, ResetMetrics: true}, alwaysFails)
		for _, want := range []string{"move or delete", "metrics.db.old", "0002_broken"} {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("second start: error %v, want it to mention %q", err, want)
			}
		}
		if err := rawDB(t, old).QueryRow(kept).Scan(&got); err != nil || got != "kept" {
			t.Fatalf("after the second start metrics.db.old holds %q, %v", got, err)
		}
	})
	for _, leftover := range []string{"metrics.db.old", "metrics.db.old-wal", "metrics.db.old-shm"} {
		t.Run("an existing "+leftover+" is never replaced", func(t *testing.T) {
			dir := seed(t)
			garbage(t, dir)
			if err := os.WriteFile(filepath.Join(dir, leftover), []byte("earlier"), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := Open(t.Context(), Options{Dir: dir, ResetMetrics: true})
			if err == nil || !strings.Contains(err.Error(), leftover+" already exists") {
				t.Fatalf("error %v", err)
			}
			if got, err := os.ReadFile(filepath.Join(dir, leftover)); err != nil || string(got) != "earlier" {
				t.Fatalf("%s now holds %q, %v", leftover, got, err)
			}
			if got, err := os.ReadFile(filepath.Join(dir, "metrics.db")); err != nil || !strings.HasPrefix(string(got), "not a database") {
				t.Fatalf("metrics.db was moved: %v", err)
			}
		})
	}
	t.Run("a cancelled start does not move metrics.db", func(t *testing.T) {
		dir := seed(t)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		cancelOnConnect(t, "/metrics.db?", cancel)
		if _, err := Open(ctx, Options{Dir: dir, ResetMetrics: true}); !errors.Is(err, context.Canceled) {
			t.Fatalf("error %v, want context.Canceled", err)
		}
		if _, err := os.Stat(filepath.Join(dir, "metrics.db.old")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("metrics.db was moved aside: %v", err)
		}
	})
	t.Run("hostwatch.db is never reset", func(t *testing.T) {
		dir := seed(t)
		if _, err := rawDB(t, filepath.Join(dir, "hostwatch.db")).Exec("UPDATE schema_migrations SET checksum = printf('%064d', 0)"); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(t.Context(), Options{Dir: dir, ResetMetrics: true}); err == nil {
			t.Fatal("want an error")
		}
		if _, err := os.Stat(filepath.Join(dir, "hostwatch.db.old")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("stat %v", err)
		}
	})
}

func alphaData(t *testing.T) (dir, kept string) {
	t.Helper()
	dir = t.TempDir()
	db := mustOpenFS(t, Options{Dir: dir}, withMigrations(t, map[string]string{diskAlerts: released(t, diskAlerts)}))
	exec(t, db.Hostwatch.Writer, "UPDATE hub_settings SET setup_completed_at = 1")
	exec(t, db.Metrics.Writer, `INSERT INTO check_state (check_id, state, state_since, consecutive_failures, consecutive_successes,
		last_result_at, tls_days_left) VALUES ('chk_old', 'ok', 5, 0, 7, 9, 12)`)
	exec(t, db.Metrics.Writer, "INSERT INTO metrics_meta (key, value) VALUES ('kept', '1')")
	exec(t, db.Metrics.Writer, "INSERT INTO host_presence (host_id, last_seen_at) VALUES ('hst_old', 4)")
	exec(t, db.Metrics.Writer, "INSERT INTO host_disks_1m (host_id, mount, ts, used_bytes, total_bytes) VALUES ('hst_old', '/', 60, 855, 1000), ('hst_old', '/empty', 60, 0, 1)")
	closeDB(t, db)
	return dir, state(t, dir, "hostwatch")
}

func upgraded(t *testing.T, dir, hostwatch string) {
	t.Helper()
	db := openDB(t, Options{Dir: dir})
	got := scalar[string](t, db.Metrics.Reader, `SELECT (SELECT check_id || ' ' || state || ' ' || state_since || ' ' || consecutive_successes
		|| ' ' || last_result_at || ' ' || tls_days_left || ' ' || coalesce(tls_not_after, 'no date') FROM check_state)
		|| ', ' || (SELECT key || ' ' || value FROM metrics_meta) || ', ' || (SELECT host_id || ' ' || last_seen_at FROM host_presence)
		|| ', ' || (SELECT group_concat(mount || ' ' || used_bytes || ' of ' || total_bytes || ' ' || used_pct || ' ' || coalesce(free_bytes, 'no free'), '; ')
			FROM host_disks_1m) || ', versions ' || (SELECT group_concat(version) FROM schema_migrations)`)
	if want := "chk_old ok 5 7 9 12 no date, kept 1, hst_old 4, / 855 of 1000 85.5 no free; /empty 0 of 1 0.0 no free, versions 1,2,3,4"; got != want {
		t.Fatalf("after the upgrade metrics.db holds %q, want %q", got, want)
	}
	if got := scalar[string](t, db.Metrics.Reader, "SELECT integrity_check FROM pragma_integrity_check"); got != "ok" {
		t.Fatalf("integrity_check %q", got)
	}
	closeDB(t, db)
	if after := state(t, dir, "hostwatch"); after != hostwatch {
		t.Fatalf("hostwatch.db changed:\n%s", after)
	}
}

func TestFR_HUB_08_ADatabaseOfAnAlphaReleaseIsUpgradedWithItsRowsKept(t *testing.T) {
	dir, hostwatch := alphaData(t)
	upgraded(t, dir, hostwatch)
	upgraded(t, dir, hostwatch)
}

func TestFR_HUB_08_L10_ADatabaseAtTheSecondMigrationIsUpgradedWithItsRowsKept(t *testing.T) {
	dir, hostwatch := alphaData(t)
	second, err := fs.ReadFile(migrations.FS, "metrics/0002_cert_not_after.sql")
	if err != nil {
		t.Fatal(err)
	}
	closeDB(t, mustOpenFS(t, Options{Dir: dir}, withMigrations(t, map[string]string{diskAlerts: released(t, diskAlerts), "metrics/0002_cert_not_after.sql": string(second)})))
	upgraded(t, dir, hostwatch)
}

func TestFR_HUB_08_ARY125_AKillInTheDiskAlertsMigrationLosesNothing(t *testing.T) {
	dir := t.TempDir()
	without := fstest.MapFS{}
	for _, name := range []string{"hostwatch/0001_init.sql", "metrics/0001_init.sql", "metrics/0002_cert_not_after.sql", "metrics/0003_disk_free.sql", "metrics/0004_hub_internet.sql"} {
		data, err := fs.ReadFile(migrations.FS, name)
		if err != nil {
			t.Fatal(err)
		}
		without[name] = &fstest.MapFile{Data: data}
	}
	old, err := open(t.Context(), Options{Dir: dir}, without)
	if err != nil {
		t.Fatal(err)
	}
	if err := old.Hostwatch.Writer.Do(t.Context(), execFn("UPDATE hub_settings SET timezone = 'Asia/Jakarta'")); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	cmd, _ := startChild(t, dir, hangingUpgrade+"=hostwatch/0002_")
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	cmd.Wait()
	db := openDB(t, Options{Dir: dir, PreUpgrade: func(context.Context, File) error { return nil }})
	got := scalar[string](t, db.Hostwatch.Reader, `SELECT timezone || ' ' || (SELECT group_concat(version) FROM schema_migrations) || ' ' ||
		(SELECT count(*) FROM pragma_table_info('disk_alerts_off')) FROM hub_settings`)
	if got != "Asia/Jakarta 1,2 4" {
		t.Fatal(got)
	}
}

func TestFR_HUB_08_AnUpgradeKilledHalfwayIsRunAgain(t *testing.T) {
	dir, hostwatch := alphaData(t)
	cmd, _ := startChild(t, dir, hangingUpgrade+"=metrics/0003_")
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	cmd.Wait()
	upgraded(t, dir, hostwatch)
}
