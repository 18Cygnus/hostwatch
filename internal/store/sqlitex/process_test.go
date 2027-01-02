package sqlitex

import (
	"bufio"
	"context"
	"database/sql/driver"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	osexec "os/exec"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"modernc.org/sqlite"

	"github.com/18cygnus/hostwatch/internal/store/migrations"
)

const (
	childDir       = "HW_SQLITEX_CHILD_DIR"
	hangingUpgrade = "HW_SQLITEX_HANGING_UPGRADE"
	checkpointing  = "HW_SQLITEX_CHECKPOINTING"
	smallDisk      = "HW_SQLITEX_SMALL_DISK"
)

func TestMain(m *testing.M) {
	if dir := os.Getenv(childDir); dir != "" {
		fmt.Fprintln(os.Stderr, child(dir))
		os.Exit(1)
	}
	os.Exit(m.Run())
}

func child(dir string) error {
	ctx := context.Background()
	if os.Getenv(hangingUpgrade) != "" {
		return hangInTheUpgrade(ctx, dir)
	}
	if os.Getenv(checkpointing) != "" {
		return checkpointingChild(ctx, dir)
	}
	if size := os.Getenv(smallDisk); size != "" {
		return growOnSmallDisk(ctx, dir, size)
	}
	db, err := Open(ctx, Options{Dir: dir})
	if err != nil {
		return err
	}
	next := map[string]int{}
	for name, f := range files(db) {
		err := f.Writer.Do(ctx, execFn("CREATE TABLE IF NOT EXISTS k (n INTEGER PRIMARY KEY, pad BLOB)"))
		if err != nil {
			return err
		}
		err = f.Reader.Do(ctx, func(tx *Tx) error {
			var last int
			err := tx.QueryRow("SELECT coalesce(max(n), 0) FROM k").Scan(&last)
			next[name] = last + 1
			return err
		})
		if err != nil {
			return err
		}
	}
	fmt.Println("ready 0")
	for {
		for name, f := range files(db) {
			if err := f.Writer.Do(ctx, execFn("INSERT INTO k VALUES (?, randomblob(8000))", next[name])); err != nil {
				return err
			}
			fmt.Println(name, next[name])
			next[name]++
		}
	}
}

func hangInTheUpgrade(ctx context.Context, dir string) error {
	sqlite.MustRegisterScalarFunction("hang", 0, func(*sqlite.FunctionContext, []driver.Value) (driver.Value, error) {
		fmt.Println("ready 0")
		time.Sleep(time.Hour)
		return nil, nil
	})
	upgrade := fstest.MapFS{}
	err := fs.WalkDir(migrations.FS, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := fs.ReadFile(migrations.FS, path)
		if strings.HasPrefix(path, os.Getenv(hangingUpgrade)) {
			data = append(data, "SELECT hang();\n"...)
		}
		upgrade[path] = &fstest.MapFile{Data: data}
		return err
	})
	if err != nil {
		return err
	}
	_, err = open(ctx, Options{Dir: dir}, upgrade)
	return err
}

func startChild(t *testing.T, dir string, env ...string) (*osexec.Cmd, *bufio.Scanner) {
	t.Helper()
	cmd := osexec.Command(os.Args[0])
	cmd.Env = append(append(os.Environ(), childDir+"="+dir), env...)
	cmd.Stderr = os.Stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
	})
	lines := bufio.NewScanner(out)
	if !lines.Scan() || lines.Text() != "ready 0" {
		t.Fatalf("child did not start: %q %v", lines.Text(), lines.Err())
	}
	return cmd, lines
}

func TestNFR_11_F2_06_SIGKILLDuringWrites(t *testing.T) {
	dir := t.TempDir()
	acked := map[string]int{}
	for round := range 20 {
		cmd, lines := startChild(t, dir)
		for range 1 + rand.IntN(60) {
			if !lines.Scan() {
				t.Fatalf("round %d: child stopped: %v", round, lines.Err())
			}
			name, n, _ := strings.Cut(lines.Text(), " ")
			v, err := strconv.Atoi(n)
			if err != nil {
				t.Fatalf("round %d: line %q", round, lines.Text())
			}
			acked[name] = v
		}
		if err := cmd.Process.Kill(); err != nil {
			t.Fatal(err)
		}
		cmd.Wait()

		db, err := Open(t.Context(), Options{Dir: dir})
		if err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
		for name, f := range files(db) {
			if got := scalar[string](t, f.Reader, "SELECT integrity_check FROM pragma_integrity_check"); got != "ok" {
				t.Fatalf("round %d %s: integrity_check %q", round, name, got)
			}
			last, rows := scalar[int](t, f.Reader, "SELECT coalesce(max(n), 0) FROM k"), count(t, f, "k")
			if last < acked[name] || rows != last {
				t.Fatalf("round %d %s: max %d, %d rows, %d was acknowledged", round, name, last, rows, acked[name])
			}
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range fileNames {
		if acked[name] == 0 {
			t.Fatalf("%s: nothing was ever acknowledged", name)
		}
	}
}

func TestFR_USER_05_F2_09_SecondProcessIsRejectedUntilTheFirstDies(t *testing.T) {
	dir := t.TempDir()
	cmd, lines := startChild(t, dir)
	go func() {
		for lines.Scan() {
		}
	}()
	db, err := Open(t.Context(), Options{Dir: dir})
	if err == nil {
		db.Close()
		t.Fatal("second process opened a locked data directory")
	}
	for _, want := range []string{"hub.lock", "another hostwatch process", "stop the hub first"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not mention %q", err, want)
		}
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	cmd.Wait()
	openDB(t, Options{Dir: dir})
}
