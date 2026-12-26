package sqlitex

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

var update = flag.Bool("update", false, "rewrite the golden files")

var fileNames = []string{"hostwatch", "metrics"}

func openDB(t *testing.T, o Options) *DB {
	t.Helper()
	if o.Dir == "" {
		o.Dir = t.TempDir()
	}
	if o.Readers == 0 {
		o.Readers = 2
	}
	db, err := Open(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func files(db *DB) map[string]File {
	return map[string]File{"hostwatch": db.Hostwatch, "metrics": db.Metrics}
}

func exec(t *testing.T, w *Writer, statement string, args ...any) {
	t.Helper()
	if err := w.Do(t.Context(), execFn(statement, args...)); err != nil {
		t.Fatal(err)
	}
}

func execFn(statement string, args ...any) func(*Tx) error {
	return func(tx *Tx) error {
		_, err := tx.Exec(statement, args...)
		return err
	}
}

type doer interface {
	Do(context.Context, func(*Tx) error) error
}

func scalar[T any](t *testing.T, d doer, query string) (v T) {
	t.Helper()
	if err := d.Do(t.Context(), func(tx *Tx) error { return tx.QueryRow(query).Scan(&v) }); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return v
}

func rawDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", fileURI(path))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func dump(t *testing.T, db *sql.DB) string {
	t.Helper()
	var out strings.Builder
	var tables []string
	rows, err := db.Query("SELECT type, name, coalesce(sql, '') FROM sqlite_schema ORDER BY type, name")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var kind, name, text string
		if err := rows.Scan(&kind, &name, &text); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&out, "== %s %s\n%s\n", kind, name, text)
		if kind == "table" && name != "schema_migrations" {
			tables = append(tables, name)
		}
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	for _, table := range tables {
		var columns string
		if err := db.QueryRow(`SELECT group_concat('quote("' || name || '")', ' || ''|'' || ') FROM pragma_table_info(?)
			WHERE name NOT LIKE '%\_at' ESCAPE '\' AND name <> 'instance_id'`, table).Scan(&columns); err != nil {
			t.Fatal(err)
		}
		rows, err := db.Query("SELECT " + columns + " FROM " + table + " ORDER BY 1")
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatal(err)
			}
			fmt.Fprintf(&out, "-- row %s: %s\n", table, line)
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
	}
	return out.String()
}

func TestFR_HUB_08_F2_01_MigratedSchemaMatchesContractAndGolden(t *testing.T) {
	dir := t.TempDir()
	db := openDB(t, Options{Dir: dir})
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for _, name := range fileNames {
		t.Run(name, func(t *testing.T) {
			contract, err := os.ReadFile("../../../spec/schema-" + name + ".sql")
			if err != nil {
				t.Fatal(err)
			}
			embedded, err := os.ReadFile("../migrations/" + name + "/0001_init.sql")
			if err != nil {
				t.Fatal(err)
			}
			if string(contract) != string(embedded) {
				t.Fatal("0001_init.sql differs from spec/schema-" + name + ".sql")
			}
			direct := rawDB(t, filepath.Join(t.TempDir(), "direct.db"))
			if _, err := direct.Exec(string(contract)); err != nil {
				t.Fatal(err)
			}
			got := dump(t, rawDB(t, filepath.Join(dir, name+".db")))
			if want := dump(t, direct); got != want {
				t.Fatalf("migrated schema differs from the contract run directly:\n%s", got)
			}
			golden := filepath.Join("testdata", "schema", name, "0001.golden.sql")
			if *update {
				if err := os.MkdirAll(filepath.Dir(golden), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatal(err)
			}
			if got != string(want) {
				t.Fatalf("schema differs from %s (go test ./internal/store/sqlitex -update)", golden)
			}
		})
	}
}

func TestFR_HUB_08_EmbeddedSQLiteIsNewEnough(t *testing.T) {
	db := openDB(t, Options{})
	v := scalar[string](t, db.Metrics.Reader, "SELECT sqlite_version()")
	var major, minor int
	if _, err := fmt.Sscanf(v, "%d.%d", &major, &minor); err != nil || major != 3 || minor < 38 {
		t.Fatalf("sqlite %q, the schema needs 3.38 or newer: %v", v, err)
	}
}

func TestFR_HUB_08_MigratingTwiceIsANoOp(t *testing.T) {
	dir := t.TempDir()
	first := openDB(t, Options{Dir: dir})
	applied := scalar[string](t, first.Hostwatch.Reader, "SELECT group_concat(version || name || checksum || applied_at) FROM schema_migrations")
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	second := openDB(t, Options{Dir: dir})
	for name, f := range files(second) {
		if n := scalar[int](t, f.Reader, "SELECT count(*) FROM schema_migrations WHERE version = 1 AND name = 'init' AND length(checksum) = 64"); n != 1 {
			t.Fatalf("%s: %d baseline rows", name, n)
		}
	}
	if got := scalar[string](t, second.Hostwatch.Reader, "SELECT group_concat(version || name || checksum || applied_at) FROM schema_migrations"); got != applied {
		t.Fatalf("schema_migrations changed: %q then %q", applied, got)
	}
}

var pragmaNames = []string{"journal_mode", "synchronous", "foreign_keys", "busy_timeout", "wal_autocheckpoint",
	"journal_size_limit", "temp_store", "cache_size", "application_id", "auto_vacuum"}

var wantPragmas = map[string]string{
	"hostwatch": "wal 2 1 5000 1000 67108864 2 -4096 1213678658 0",
	"metrics":   "wal 1 0 5000 2000 134217728 2 -8192 1213680980 2",
}

func pragmas(tx *Tx) (string, error) {
	values := make([]string, len(pragmaNames))
	for i, name := range pragmaNames {
		if err := tx.QueryRow("PRAGMA " + name).Scan(&values[i]); err != nil {
			return "", err
		}
	}
	return strings.Join(values, " "), nil
}

func checkPragmas(t *testing.T, name string, f File, readers int) {
	t.Helper()
	check := func(role string) func(*Tx) error {
		return func(tx *Tx) error {
			got, err := pragmas(tx)
			if got != wantPragmas[name] {
				t.Errorf("%s %s: pragmas %q, want %q", name, role, got, wantPragmas[name])
			}
			return err
		}
	}
	if err := f.Writer.Do(t.Context(), check("writer")); err != nil {
		t.Fatal(err)
	}
	var barrier, done sync.WaitGroup
	barrier.Add(readers)
	for range readers {
		done.Go(func() {
			err := f.Reader.Do(t.Context(), func(tx *Tx) error {
				barrier.Done()
				barrier.Wait()
				if name == "hostwatch" {
					if _, err := tx.Exec("SELECT count(*) FROM metrics.metrics_meta"); err != nil {
						return err
					}
				}
				return check("reader")(tx)
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	done.Wait()
}

func TestNFR_11_F2_02_PragmasOnEveryConnection(t *testing.T) {
	db := openDB(t, Options{Readers: 3})
	for name, f := range files(db) {
		checkPragmas(t, name, f, 3)
	}
	for name, f := range files(db) {
		t.Run(name+" connections recreated by the pool", func(t *testing.T) {
			for _, pool := range []*sql.DB{f.Writer.db, f.Reader.db} {
				pool.SetMaxIdleConns(0)
				pool.SetMaxIdleConns(3)
			}
			before := f.Writer.db.Stats().MaxIdleClosed + f.Reader.db.Stats().MaxIdleClosed
			if before == 0 {
				t.Fatal("no connection was closed, the test proves nothing")
			}
			checkPragmas(t, name, f, 3)
		})
	}
}

func count(t *testing.T, f File, table string) int {
	t.Helper()
	return scalar[int](t, f.Reader, "SELECT count(*) FROM "+table)
}

func withTable(t *testing.T) (*DB, File) {
	t.Helper()
	db := openDB(t, Options{})
	exec(t, db.Metrics.Writer, "CREATE TABLE k (n INTEGER) STRICT")
	return db, db.Metrics
}

func holdWriter(t *testing.T, w *Writer, statement string) (release func() error) {
	t.Helper()
	started, unblock, result := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		result <- w.Do(context.Background(), func(tx *Tx) error {
			_, err := tx.Exec(statement)
			close(started)
			<-unblock
			return err
		})
	}()
	select {
	case <-started:
	case err := <-result:
		t.Fatalf("writer did not start: %v", err)
	}
	return sync.OnceValue(func() error {
		close(unblock)
		return <-result
	})
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for deadline := time.After(10 * time.Second); !ok(); {
		select {
		case <-deadline:
			t.Fatal("condition never became true")
		case <-time.After(time.Millisecond):
		}
	}
}

func doAsync(ctx context.Context, d doer, fn func(*Tx) error) <-chan error {
	result := make(chan error, 1)
	go func() { result <- d.Do(ctx, fn) }()
	return result
}

func receive(t *testing.T, result <-chan error) error {
	t.Helper()
	select {
	case err := <-result:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("Do never returned")
		return nil
	}
}

func TestFR_HUB_08_F2_04_CancelWhileWaiting(t *testing.T) {
	_, f := withTable(t)
	goroutines := runtime.NumGoroutine()
	release := holdWriter(t, f.Writer, "SELECT 1")
	defer release()

	var patient []<-chan error
	for range 100 {
		patient = append(patient, doAsync(context.Background(), f.Writer, execFn("INSERT INTO k VALUES (1)")))
	}
	expired, stop := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer stop()
	ctx, cancel := context.WithCancel(context.Background())
	cancelled := doAsync(ctx, f.Writer, execFn("INSERT INTO k VALUES (99)"))
	timedOut := doAsync(expired, f.Writer, execFn("INSERT INTO k VALUES (99)"))
	time.Sleep(10 * time.Millisecond)
	cancel()
	if err := receive(t, cancelled); !errors.Is(err, context.Canceled) {
		t.Fatalf("error %v, want context.Canceled", err)
	}
	if err := receive(t, timedOut); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error %v, want context.DeadlineExceeded", err)
	}

	if err := release(); err != nil {
		t.Fatal(err)
	}
	for _, result := range patient {
		if err := receive(t, result); err != nil {
			t.Fatal(err)
		}
	}
	if got := count(t, f, "k WHERE n = 99"); got != 0 {
		t.Fatalf("%d cancelled writes committed", got)
	}
	if got := count(t, f, "k"); got != len(patient) {
		t.Fatalf("%d rows, want %d", got, len(patient))
	}
	waitFor(t, func() bool { return runtime.NumGoroutine() <= goroutines+2 })
}

func TestFR_HUB_08_GoexitInFnDoesNotHangTheCaller(t *testing.T) {
	_, f := withTable(t)
	err := receive(t, doAsync(context.Background(), f.Writer, func(tx *Tx) error {
		if _, err := tx.Exec("INSERT INTO k VALUES (1)"); err != nil {
			return err
		}
		runtime.Goexit()
		return nil
	}))
	if err == nil {
		t.Fatal("Do reported success for a write that never committed")
	}
	if err := receive(t, doAsync(context.Background(), f.Writer, execFn("SELECT 1"))); !errors.Is(err, errClosed) {
		t.Fatalf("error %v after the writer stopped, want %v", err, errClosed)
	}
	if got := count(t, f, "k"); got != 0 {
		t.Fatalf("%d rows committed", got)
	}
}

func TestFR_HUB_08_CancelDuringTransactionWritesNothing(t *testing.T) {
	_, f := withTable(t)
	boom := errors.New("boom")
	cancelled := func() (context.Context, context.CancelFunc) { return context.WithCancel(context.Background()) }
	expiring := func() (context.Context, context.CancelFunc) {
		return context.WithTimeout(context.Background(), 5*time.Millisecond)
	}
	for name, c := range map[string]struct {
		d         doer
		statement string
		context   func() (context.Context, context.CancelFunc)
		returned  error
		want      []error
	}{
		"writer cancelled": {f.Writer, "INSERT INTO k VALUES (1)", cancelled, nil, []error{context.Canceled}},
		"writer deadline":  {f.Writer, "INSERT INTO k VALUES (1)", expiring, nil, []error{context.DeadlineExceeded}},
		"writer own error": {f.Writer, "INSERT INTO k VALUES (1)", cancelled, boom, []error{context.Canceled, boom}},
		"reader cancelled": {f.Reader, "SELECT count(*) FROM k", cancelled, nil, []error{context.Canceled}},
		"reader own error": {f.Reader, "SELECT count(*) FROM k", cancelled, boom, []error{context.Canceled, boom}},
	} {
		t.Run(name, func(t *testing.T) {
			for range 30 {
				ctx, cancel := c.context()
				err := c.d.Do(ctx, func(tx *Tx) error {
					if _, err := tx.Exec(c.statement); err != nil {
						return err
					}
					if _, timed := ctx.Deadline(); !timed {
						cancel()
					}
					<-ctx.Done()
					return c.returned
				})
				cancel()
				for _, want := range c.want {
					if !errors.Is(err, want) {
						t.Fatalf("error %v, want it to be %v", err, want)
					}
				}
			}
		})
	}
	exec(t, f.Writer, "SELECT 1")
	if got := count(t, f, "k"); got != 0 {
		t.Fatalf("%d rows committed", got)
	}
}

func TestFR_HUB_08_WritesTakeTheLockWhenTheyBegin(t *testing.T) {
	dir := t.TempDir()
	db := openDB(t, Options{Dir: dir})
	for name, f := range files(db) {
		t.Run(name, func(t *testing.T) {
			release := holdWriter(t, f.Writer, "SELECT 1")
			defer release()
			other := rawDB(t, filepath.Join(dir, name+".db"))
			other.SetMaxOpenConns(1)
			if _, err := other.Exec("PRAGMA busy_timeout = 0"); err != nil {
				t.Fatal(err)
			}
			if _, err := other.Exec("BEGIN IMMEDIATE"); err == nil || !strings.Contains(err.Error(), "database is locked") {
				t.Fatalf("error %v, want database is locked", err)
			}
		})
	}
}

func TestFR_HUB_08_DoReturnsOnlyAfterARunningWriteEnds(t *testing.T) {
	_, f := withTable(t)
	ctx, cancel := context.WithCancel(t.Context())
	var finished atomic.Bool
	err := f.Writer.Do(ctx, func(tx *Tx) error {
		cancel()
		time.Sleep(20 * time.Millisecond)
		finished.Store(true)
		return nil
	})
	if !finished.Load() || err == nil {
		t.Fatalf("returned %v while fn was still running: %t", err, !finished.Load())
	}
}

func TestFR_HUB_08_F2_05_ErrorAndPanicRollBack(t *testing.T) {
	_, f := withTable(t)
	boom := errors.New("boom")
	err := f.Writer.Do(t.Context(), func(tx *Tx) error {
		if _, err := tx.Exec("INSERT INTO k VALUES (1)"); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("error %v, want boom", err)
	}
	err = f.Writer.Do(t.Context(), func(tx *Tx) error {
		if _, err := tx.Exec("INSERT INTO k VALUES (2)"); err != nil {
			return err
		}
		panic("kaboom")
	})
	if err == nil || !strings.Contains(err.Error(), "kaboom") {
		t.Fatalf("error %v, want the panic value", err)
	}
	exec(t, f.Writer, "INSERT INTO k VALUES (3)")
	if got := scalar[string](t, f.Reader, "SELECT group_concat(n) FROM k"); got != "3" {
		t.Fatalf("rows %q, want only 3", got)
	}
}

func TestFR_HUB_08_CloseWithWritesWaiting(t *testing.T) {
	dir := t.TempDir()
	db := openDB(t, Options{Dir: dir})
	f := db.Metrics
	exec(t, f.Writer, "CREATE TABLE k (n INTEGER) STRICT")
	release := holdWriter(t, f.Writer, "INSERT INTO k VALUES (0)")
	defer release()
	var waiting []<-chan error
	for range 20 {
		waiting = append(waiting, doAsync(context.Background(), f.Writer, execFn("INSERT INTO k VALUES (1)")))
	}
	time.Sleep(10 * time.Millisecond)
	closed := make(chan error, 1)
	go func() { closed <- db.Close() }()
	time.Sleep(10 * time.Millisecond)
	if err := release(); err != nil {
		t.Fatal(err)
	}
	if err := receive(t, closed); err != nil {
		t.Fatal(err)
	}
	committed := 1
	for _, result := range waiting {
		switch err := receive(t, result); {
		case err == nil:
			committed++
		case !errors.Is(err, errClosed):
			t.Fatal(err)
		}
	}
	for range 100 {
		if err := f.Writer.Do(t.Context(), execFn("SELECT 1")); !errors.Is(err, errClosed) {
			t.Fatalf("error %v, want %v", err, errClosed)
		}
	}
	if got := count(t, openDB(t, Options{Dir: dir}).Metrics, "k"); got != committed {
		t.Fatalf("%d rows, %d writes reported success", got, committed)
	}
}

func TestFR_USER_05_LockIsHeldUntilCloseEvenWhenTheDBValueIsDropped(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(t.Context(), Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	inUse := files(db)
	t.Cleanup(func() {
		for _, f := range inUse {
			f.Reader.db.Close()
			f.Writer.close()
		}
	})
	for range 5 {
		runtime.GC()
		time.Sleep(10 * time.Millisecond)
	}
	second, err := Open(t.Context(), Options{Dir: dir})
	if err == nil {
		second.Close()
		t.Fatal("a second hub opened the folder while the first one still writes")
	}
	if !strings.Contains(err.Error(), "stop the hub first") {
		t.Fatal(err)
	}
}

func TestFR_HUB_08_F2_10_ReadersCannotWrite(t *testing.T) {
	db := openDB(t, Options{})
	for name, c := range map[string]struct {
		r         *Reader
		statement string
	}{
		"hostwatch":                  {db.Hostwatch.Reader, "DELETE FROM groups"},
		"metrics":                    {db.Metrics.Reader, "INSERT INTO metrics_meta (key, value) VALUES ('a', 'b')"},
		"attached metrics":           {db.Hostwatch.Reader, "INSERT INTO metrics.metrics_meta (key, value) VALUES ('a', 'b')"},
		"schema change on hostwatch": {db.Hostwatch.Reader, "CREATE TABLE x (n)"},
	} {
		t.Run(name, func(t *testing.T) {
			err := c.r.Do(t.Context(), execFn(c.statement))
			if err == nil || !strings.Contains(err.Error(), "readonly") {
				t.Fatalf("error %v, want a readonly error", err)
			}
		})
	}
	if count(t, db.Hostwatch, "groups") != 2 || count(t, db.Metrics, "metrics_meta") != 0 {
		t.Fatal("a reader changed data")
	}
}

func TestNFR_17_F2_11_VacuumIntoWhileWriterIsActive(t *testing.T) {
	db := openDB(t, Options{})
	exec(t, db.Hostwatch.Writer, "CREATE TABLE k (n INTEGER) STRICT")
	exec(t, db.Hostwatch.Writer, "INSERT INTO k VALUES (1)")
	release := holdWriter(t, db.Hostwatch.Writer, "INSERT INTO k VALUES (2)")
	defer release()

	old := syscall.Umask(0o022)
	defer syscall.Umask(old)
	out := filepath.Join(t.TempDir(), "backup.db")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := db.Hostwatch.Reader.VacuumInto(ctx, out); err != nil {
		t.Fatal(err)
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
	if err := db.Hostwatch.Reader.VacuumInto(t.Context(), out); err == nil {
		t.Fatal("VacuumInto overwrote an existing file")
	}
	wantMode(t, out, 0o600)
	copied := rawDB(t, out)
	var check string
	var rows int
	if err := copied.QueryRow("SELECT integrity_check, (SELECT count(*) FROM k) FROM pragma_integrity_check").Scan(&check, &rows); err != nil {
		t.Fatal(err)
	}
	if check != "ok" || rows != 1 {
		t.Fatalf("integrity %q, %d rows, want ok and the one committed row", check, rows)
	}
}

func TestFR_HUB_08_F2_11_WritesDoNotWaitForVacuumInto(t *testing.T) {
	db := openDB(t, Options{})
	exec(t, db.Hostwatch.Writer, "CREATE TABLE k (b BLOB) STRICT")
	exec(t, db.Hostwatch.Writer, "WITH RECURSIVE s(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM s WHERE n < 10000) INSERT INTO k SELECT randomblob(4000) FROM s")
	backup := make(chan error, 1)
	go func() {
		backup <- db.Hostwatch.Reader.VacuumInto(context.Background(), filepath.Join(t.TempDir(), "backup.db"))
	}()
	waitFor(t, func() bool { return db.Hostwatch.Reader.db.Stats().InUse == 1 })
	for during := 0; ; during++ {
		exec(t, db.Hostwatch.Writer, "INSERT INTO k VALUES (x'00')")
		select {
		case err := <-backup:
			if err != nil {
				t.Fatal(err)
			}
			if during < 3 {
				t.Fatalf("only %d writes committed while the backup ran", during)
			}
			t.Logf("%d writes committed while the backup ran", during)
			return
		default:
		}
	}
}

func TestFR_HUB_08_CancelDuringVacuumInto(t *testing.T) {
	db := openDB(t, Options{})
	exec(t, db.Hostwatch.Writer, "CREATE TABLE k (b BLOB) STRICT")
	exec(t, db.Hostwatch.Writer, "WITH RECURSIVE s(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM s WHERE n < 2000) INSERT INTO k SELECT randomblob(4000) FROM s")
	ctx, cancel := context.WithCancel(t.Context())
	out := filepath.Join(t.TempDir(), "backup.db")
	result := make(chan error, 1)
	go func() { result <- db.Hostwatch.Reader.VacuumInto(ctx, out) }()
	waitFor(t, func() bool { return db.Hostwatch.Reader.db.Stats().InUse == 1 })
	cancel()
	if err := receive(t, result); !errors.Is(err, context.Canceled) {
		t.Fatalf("error %v, want context.Canceled", err)
	}
	if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat %v, want no file", err)
	}
}

func TestNFR_17_VacuumIntoFailureLeavesNoFile(t *testing.T) {
	db := openDB(t, Options{})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	out := filepath.Join(t.TempDir(), "backup.db")
	if err := db.Hostwatch.Reader.VacuumInto(ctx, out); err == nil {
		t.Fatal("want an error")
	}
	if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat %v, want no file", err)
	}
}

func wantMode(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != mode {
		t.Errorf("%s: mode %o, want %o", path, got, mode)
	}
}

func TestNFR_17_F2_13_FileModesUnderUmask022(t *testing.T) {
	old := syscall.Umask(0o022)
	defer syscall.Umask(old)
	dir := filepath.Join(t.TempDir(), "data")
	db := openDB(t, Options{Dir: dir})
	for _, f := range files(db) {
		exec(t, f.Writer, "CREATE TABLE k (n)")
		scalar[int](t, f.Reader, "SELECT count(*) FROM k")
	}
	wantMode(t, dir, 0o700)
	for _, name := range []string{"hostwatch.db", "hostwatch.db-wal", "hostwatch.db-shm", "metrics.db", "metrics.db-wal", "metrics.db-shm", "hub.lock"} {
		wantMode(t, filepath.Join(dir, name), 0o600)
	}
}

func TestFR_HUB_08_F2_14_DataPathWithURICharacters(t *testing.T) {
	parent := t.TempDir()
	const odd = "a b?mode=rw#c%20d%'e"
	dir := filepath.Join(parent, odd)
	db := openDB(t, Options{Dir: dir})
	for name, f := range files(db) {
		got := scalar[string](t, f.Reader, "SELECT file FROM pragma_database_list WHERE name = 'main'")
		if want := filepath.Join(dir, name+".db"); got != want {
			t.Fatalf("opened %q, want %q", got, want)
		}
		if err := f.Reader.Do(t.Context(), execFn("CREATE TABLE x (n)")); err == nil {
			t.Fatalf("%s: reader is not read-only", name)
		}
	}
	got := scalar[string](t, db.Hostwatch.Reader, "SELECT file FROM pragma_database_list WHERE name = 'metrics'")
	if want := filepath.Join(dir, "metrics.db"); got != want {
		t.Fatalf("attached %q, want %q", got, want)
	}
	entries, err := os.ReadDir(parent)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.Name()
	}
	if !slices.Equal(names, []string{odd}) {
		t.Fatalf("parent holds %q, want only %q", names, odd)
	}
}

func TestFR_HUB_08_RelativeDataDirAndZeroReaders(t *testing.T) {
	t.Chdir(t.TempDir())
	db, err := Open(t.Context(), Options{Dir: "data"})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if got := db.Metrics.Reader.db.Stats().MaxOpenConnections; got != 1 {
		t.Fatalf("reader pool of %d, want 1", got)
	}
}
