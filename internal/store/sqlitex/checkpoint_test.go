package sqlitex

import (
	"bytes"
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"math/rand/v2"
	"os"
	osexec "os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

const (
	noop    = "PRAGMA wal_checkpoint(NOOP)"
	passive = "PRAGMA wal_checkpoint(PASSIVE)"
	frame   = 4096 + 24
)

type checkpointWatch struct {
	around func(statement string, run func() (driver.Rows, error)) (driver.Rows, error)

	mu     sync.Mutex
	events []string
}

func (w *checkpointWatch) saw(event string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.events = append(w.events, event)
}

func (w *checkpointWatch) count(event string) (n int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, e := range w.events {
		if e == event {
			n++
		}
	}
	return n
}

func (w *checkpointWatch) all() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.events)
}

type watchedConnector struct {
	driver.Connector
	watch *checkpointWatch
	apart bool
}

func (c watchedConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &watchedConn{conn.(sqliteConn), c}, nil
}

type watchedConn struct {
	sqliteConn
	c watchedConnector
}

func (c *watchedConn) Close() error {
	c.c.watch.saw(fmt.Sprintf("closed, apart %t", c.c.apart))
	return c.sqliteConn.Close()
}

func (c *watchedConn) BeginTx(ctx context.Context, o driver.TxOptions) (driver.Tx, error) {
	if c.c.apart {
		c.c.watch.saw("BEGIN")
	}
	return c.sqliteConn.BeginTx(ctx, o)
}

func (c *watchedConn) PrepareContext(ctx context.Context, statement string) (driver.Stmt, error) {
	if c.c.apart {
		c.c.watch.saw(statement)
	}
	return c.sqliteConn.PrepareContext(ctx, statement)
}

func (c *watchedConn) ExecContext(ctx context.Context, statement string, args []driver.NamedValue) (driver.Result, error) {
	if c.c.apart {
		c.c.watch.saw(statement)
	}
	return c.sqliteConn.ExecContext(ctx, statement, args)
}

func (c *watchedConn) QueryContext(ctx context.Context, statement string, args []driver.NamedValue) (driver.Rows, error) {
	run := func() (driver.Rows, error) { return c.sqliteConn.QueryContext(ctx, statement, args) }
	if !c.c.apart {
		return run()
	}
	c.c.watch.saw(statement)
	if c.c.watch.around != nil {
		return c.c.watch.around(statement, run)
	}
	return run()
}

func watchCheckpoints(w *checkpointWatch) (restore func()) {
	original := newConnector
	newConnector = func(dsn string) (driver.Connector, error) {
		base, err := original(dsn)
		if err != nil || !strings.Contains(dsn, "metrics.db") || strings.Contains(dsn, "mode=ro") {
			return base, err
		}
		return watchedConnector{base, w, strings.Contains(dsn, "mode=rw")}, nil
	}
	return func() { newConnector = original }
}

func openWatched(t *testing.T, w *checkpointWatch) (db *DB, dir string) {
	t.Helper()
	t.Cleanup(watchCheckpoints(w))
	dir = t.TempDir()
	db = openDB(t, Options{Dir: dir})
	exec(t, db.Metrics.Writer, "CREATE TABLE pages (x BLOB)")
	return db, dir
}

func writeFrames(t *testing.T, w *Writer, n int) {
	t.Helper()
	const each = 200
	for range n / each {
		exec(t, w, "INSERT INTO pages VALUES (zeroblob(?))", each*4096)
	}
}

func walSize(t *testing.T, dir string) int64 {
	t.Helper()
	info, err := os.Stat(filepath.Join(dir, "metrics.db-wal"))
	if err != nil {
		t.Fatal(err)
	}
	return info.Size()
}

func TestFR_HUB_08_ARY128_TheSecondConnectionOnlyCheckpoints(t *testing.T) {
	w := &checkpointWatch{}
	db, _ := openWatched(t, w)
	waitFor(t, func() bool { return w.count(noop) > 0 })
	if w.count(passive) != 0 {
		t.Fatal("a few pages were checkpointed, every checkpoint costs the disk two syncs")
	}
	writeFrames(t, db.Metrics.Writer, 2*checkpointFrames)
	waitFor(t, func() bool { return w.count(passive) > 0 })
	closeDB(t, db)
	for _, event := range w.all() {
		if event != noop && event != passive && !strings.HasPrefix(event, "closed") {
			t.Errorf("the connection beside the writer ran %q", event)
		}
	}
}

func TestFR_HUB_08_ARY128_CheckpointsBesideTheWriterKeepTheLogSmall(t *testing.T) {
	w := &checkpointWatch{}
	db, dir := openWatched(t, w)
	for range 4 {
		before := w.count(passive)
		writeFrames(t, db.Metrics.Writer, checkpointFrames+400)
		waitFor(t, func() bool { return w.count(passive) > before })
		if err := db.Metrics.Writer.WithoutCheckpoints(func() error { return nil }); err != nil {
			t.Fatal(err)
		}
	}
	if got, most := walSize(t, dir), int64(2*checkpointFrames*frame); got > most {
		t.Fatalf("the log has %d bytes after four rounds, want at most %d", got, most)
	}
}

func TestFR_HUB_08_ARY128_TheLogStaysBoundedWhenCheckpointsHangOrFail(t *testing.T) {
	for name, fail := range map[string]bool{"hang": false, "fail": true} {
		t.Run(name, func(t *testing.T) {
			var logs bytes.Buffer
			was := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
			defer slog.SetDefault(was)
			release := make(chan struct{})
			w := &checkpointWatch{around: func(statement string, run func() (driver.Rows, error)) (driver.Rows, error) {
				switch {
				case statement == noop:
				case fail:
					return nil, errors.New("disk I/O error")
				default:
					<-release
				}
				return run()
			}}
			db, dir := openWatched(t, w)
			writeFrames(t, db.Metrics.Writer, checkpointFrames)
			waitFor(t, func() bool { return w.count(passive) > 0 })
			for walSize(t, dir) <= largestLog {
				writeFrames(t, db.Metrics.Writer, 200)
			}
			write := doAsync(t.Context(), db.Metrics.Writer, execFn("INSERT INTO pages VALUES (1)"))
			if !fail {
				select {
				case err := <-write:
					t.Error("written to a full log that is still being copied: ", err)
				case <-time.After(200 * time.Millisecond):
				}
			}
			close(release)
			if err := receive(t, write); err != nil {
				t.Error(err)
			}
			writeFrames(t, db.Metrics.Writer, holdWriterFrames)
			if got, most := walSize(t, dir), int64(largestLog+1000*frame); got > most {
				t.Errorf("the log has %d bytes, want at most %d", got, most)
			}
			if fail {
				waitFor(t, func() bool { return w.count(passive) > 1 })
			}
			closeDB(t, db)
			if got := strings.Count(logs.String(), "checkpoint of metrics.db failed"); (got == 1) != fail {
				t.Errorf("%d warnings\n%s", got, &logs)
			}
		})
	}
}

func TestFR_HUB_08_ARY128_OnlyALargeLogHoldsTheWriterForTheLastPages(t *testing.T) {
	for name, large := range map[string]bool{"small": false, "large": true} {
		t.Run(name, func(t *testing.T) {
			second, release := make(chan struct{}), make(chan struct{})
			reading, finish := make(chan struct{}), make(chan struct{})
			w := &checkpointWatch{}
			w.around = func(statement string, run func() (driver.Rows, error)) (driver.Rows, error) {
				switch {
				case statement != passive:
				case w.count(passive) == 1:
					defer close(finish)
				case w.count(passive) == 2:
					close(second)
					<-release
				}
				return run()
			}
			db, dir := openWatched(t, w)
			var read <-chan error
			if err := db.Metrics.Writer.WithoutCheckpoints(func() error {
				writeFrames(t, db.Metrics.Writer, checkpointFrames)
				if large {
					writeFrames(t, db.Metrics.Writer, holdWriterFrames-checkpointFrames)
				}
				read = doAsync(t.Context(), db.Metrics.Reader, func(tx *Tx) error {
					_, err := tx.Exec("SELECT count(*) FROM pages")
					close(reading)
					<-finish
					return err
				})
				<-reading
				writeFrames(t, db.Metrics.Writer, checkpointFrames/2)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			<-second
			write := doAsync(t.Context(), db.Metrics.Writer, execFn("INSERT INTO pages VALUES (2)"))
			select {
			case err := <-write:
				if large || err != nil {
					t.Error("written during the last pages: ", err)
				}
			case <-time.After(200 * time.Millisecond):
				if !large {
					t.Error("a small log held the writer")
				}
			}
			if err := receive(t, read); err != nil {
				t.Error(err)
			}
			close(release)
			if large {
				if err := receive(t, write); err != nil {
					t.Fatal(err)
				}
				before := walSize(t, dir)
				writeFrames(t, db.Metrics.Writer, checkpointFrames/2)
				if after := walSize(t, dir); after != before {
					t.Errorf("the log grew from %d to %d bytes instead of starting again", before, after)
				} else if most := int64(checkpointFrames * frame); after > most {
					t.Errorf("the log keeps %d bytes of the disk after it started again, want at most %d", after, most)
				}
			}
		})
	}
}

func TestFR_HUB_08_ARY128_AFullDiskEmptiesTheLogForTheNextWrite(t *testing.T) {
	db, dir := openWatched(t, &checkpointWatch{})
	writeFrames(t, db.Metrics.Writer, checkpointFrames/2)
	before := walSize(t, dir)
	full := func(*Tx) error { return syscall.ENOSPC }
	if err := db.Metrics.Writer.Do(t.Context(), full); !errors.Is(err, syscall.ENOSPC) {
		t.Fatal(err)
	}
	writeFrames(t, db.Metrics.Writer, checkpointFrames/2-200)
	if after := walSize(t, dir); after != before {
		t.Errorf("the log grew from %d to %d bytes, on a full disk every write would be refused until the hub starts again", before, after)
	}
}

func TestFR_HUB_12_ARY128_TheRoomOnADiskIsCountedInItsFragments(t *testing.T) {
	for room, want := range map[uint64]bool{roomForCheckpointsBeside - 4096: true, roomForCheckpointsBeside: false} {
		if got := nearlyFull(syscall.Statfs_t{Bavail: room / 4096, Frsize: 4096, Bsize: 1 << 20}); got != want {
			t.Errorf("%d bytes free: nearly full %t", room, got)
		}
	}
}

func TestFR_HUB_08_ARY128_TheLogStartsAgainUnderAWriterThatNeverPauses(t *testing.T) {
	var copying atomic.Bool
	w := &checkpointWatch{around: func(statement string, run func() (driver.Rows, error)) (driver.Rows, error) {
		copying.Store(statement == passive)
		defer copying.Store(false)
		return run()
	}}
	db, dir := openWatched(t, w)
	const each = 20
	for written := 0; written < writerCheckpointFrames+holdWriterFrames; {
		if copying.Load() {
			exec(t, db.Metrics.Writer, "INSERT INTO pages VALUES (1)")
			time.Sleep(3 * time.Millisecond)
			continue
		}
		exec(t, db.Metrics.Writer, "INSERT INTO pages VALUES (zeroblob(?))", each*4096)
		written += each
		time.Sleep(8 * time.Millisecond)
	}
	if got := walSize(t, dir); got >= writerCheckpointFrames*frame {
		t.Fatalf("the log grew to %d bytes, where the writer checkpoints itself", got)
	}
}

func TestFR_HUB_08_ARY128_NoCheckpointRunsWhileTheFileIsCompacted(t *testing.T) {
	w := &checkpointWatch{}
	db, _ := openWatched(t, w)
	if err := db.Metrics.Writer.WithoutCheckpoints(func() error {
		before := len(w.all())
		writeFrames(t, db.Metrics.Writer, 2*checkpointFrames)
		time.Sleep(2 * checkpointPause)
		if after := w.all(); len(after) != before {
			t.Error("ran while it was held off: ", after[before:])
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return w.count(passive) > 0 })
}

func TestFR_HUB_12_ARY128_CheckpointsStopBeforeTheWriterCloses(t *testing.T) {
	started, release := make(chan struct{}, 2), make(chan struct{})
	w := &checkpointWatch{around: func(statement string, run func() (driver.Rows, error)) (driver.Rows, error) {
		if statement == passive {
			started <- struct{}{}
			<-release
		}
		return run()
	}}
	db, dir := openWatched(t, w)
	writeFrames(t, db.Metrics.Writer, checkpointFrames)
	<-started
	closed := make(chan error, 1)
	go func() { closed <- db.Close() }()
	waitFor(t, func() bool { return db.Metrics.Reader.db.Ping() != nil })
	select {
	case err := <-closed:
		t.Fatal("closed during a checkpoint: ", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	if err := receive(t, closed); err != nil {
		t.Fatal(err)
	}
	if events := w.all(); !slices.Equal(events[len(events)-2:], []string{"closed, apart true", "closed, apart false"}) {
		t.Error("closed in another order: ", events)
	}
	if _, err := os.Stat(filepath.Join(dir, "metrics.db-wal")); !errors.Is(err, fs.ErrNotExist) {
		t.Error("the log was not folded into the database: ", err)
	}
}

func growOnSmallDisk(ctx context.Context, dir, size string) error {
	if err := syscall.Mount("none", dir, "tmpfs", 0, "size="+size); err != nil {
		fmt.Println("no disk")
		return nil
	}
	beside := &checkpointWatch{}
	watchCheckpoints(beside)
	db, err := Open(ctx, Options{Dir: dir})
	if err != nil {
		return err
	}
	for _, f := range files(db) {
		if err := f.Writer.Do(ctx, execFn("CREATE TABLE k (n INTEGER PRIMARY KEY, pad BLOB)")); err != nil {
			return err
		}
	}
	if err := db.Metrics.Reader.Do(ctx, func(tx *Tx) error {
		if _, err := tx.Exec("SELECT count(*) FROM k"); err != nil {
			return err
		}
		for range checkpointFrames + 400 {
			if err := db.Metrics.Writer.Do(ctx, execFn("INSERT OR REPLACE INTO k VALUES (1, 'x')")); err != nil {
				return err
			}
		}
		time.Sleep(checkpointPause + checkpointPause/2)
		return nil
	}); err != nil {
		return err
	}
	if n := beside.count(passive); n > 0 {
		return fmt.Errorf("%d checkpoints ran beside the writer on a nearly full disk, want none", n)
	}
	var wait sync.WaitGroup
	var failed atomic.Pointer[error]
	for range 4 {
		wait.Go(func() {
			for n := range writerCheckpointFrames / 2 {
				err := db.Metrics.Writer.Do(ctx, func(tx *Tx) error {
					if _, err := tx.Exec("INSERT OR REPLACE INTO k VALUES (?, randomblob(3000))", n%100); err != nil {
						return err
					}
					_, err := tx.Exec("INSERT INTO k (pad) VALUES (randomblob(40))")
					return err
				})
				if err == nil && n%100 == 0 {
					err = db.Hostwatch.Writer.Do(ctx, execFn("INSERT INTO k (pad) VALUES (randomblob(40))"))
				}
				if err != nil {
					failed.Store(&err)
					return
				}
			}
		})
	}
	wait.Wait()
	if err := failed.Load(); err != nil {
		return *err
	}
	if err := db.Close(); err != nil {
		return err
	}
	if db, err = Open(ctx, Options{Dir: dir}); err != nil {
		return err
	}
	fmt.Println("kept every write")
	return db.Close()
}

func TestFR_HUB_12_ARY128_ANearlyFullDiskIsNotFilledByTheLog(t *testing.T) {
	cmd := osexec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), childDir+"="+t.TempDir(), smallDisk+"=20m")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags:  syscall.CLONE_NEWUSER | syscall.CLONE_NEWNS,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}},
		Pdeathsig:   syscall.SIGKILL,
	}
	output, err := cmd.CombinedOutput()
	if len(output) == 0 && err != nil {
		t.Skip("no user namespace here: ", err)
	}
	if strings.Contains(string(output), "no disk") {
		t.Skip("cannot mount a tmpfs here")
	}
	if !strings.Contains(string(output), "kept every write") {
		t.Fatalf("%v\n%s", err, output)
	}
}

func checkpointingChild(ctx context.Context, dir string) error {
	watchCheckpoints(&checkpointWatch{around: func(statement string, run func() (driver.Rows, error)) (driver.Rows, error) {
		if statement == passive {
			fmt.Println("checkpoint 0")
			defer fmt.Println("checkpointed 0")
		}
		return run()
	}})
	db, err := Open(ctx, Options{Dir: dir})
	if err != nil {
		return err
	}
	w := db.Metrics.Writer
	if err := w.Do(ctx, execFn("CREATE TABLE IF NOT EXISTS k (n INTEGER PRIMARY KEY, pad BLOB)")); err != nil {
		return err
	}
	var n int
	if err := w.Do(ctx, func(tx *Tx) error { return tx.QueryRow("SELECT coalesce(max(n), 0) FROM k").Scan(&n) }); err != nil {
		return err
	}
	fmt.Println("ready 0")
	for {
		n++
		if err := w.Do(ctx, execFn("INSERT INTO k VALUES (?, randomblob(200000))", n)); err != nil {
			return err
		}
		fmt.Println("row", n)
		if n > 20 {
			if err := w.Do(ctx, execFn("UPDATE k SET pad = randomblob(2000) WHERE n = ?", n-20)); err != nil {
				return err
			}
		}
	}
}

func TestNFR_11_ARY128_SIGKILLDuringACheckpointBesideTheWriter(t *testing.T) {
	dir := t.TempDir()
	acked, during := 0, 0
	for round := range 15 {
		cmd, lines := startChild(t, dir, checkpointing+"=1")
		running := false
		read := func() {
			if !lines.Scan() {
				t.Fatalf("round %d: child stopped: %v", round, lines.Err())
			}
			what, n, _ := strings.Cut(lines.Text(), " ")
			switch what {
			case "checkpoint":
				running = true
			case "checkpointed":
				running = false
			case "row":
				acked, _ = strconv.Atoi(n)
			}
		}
		for !running {
			read()
		}
		for range rand.IntN(4) {
			read()
		}
		if running {
			during++
		}
		if err := cmd.Process.Kill(); err != nil {
			t.Fatal(err)
		}
		cmd.Wait()
		for lines.Scan() {
			if n, ok := strings.CutPrefix(lines.Text(), "row "); ok {
				acked, _ = strconv.Atoi(n)
			}
		}
		db, err := Open(t.Context(), Options{Dir: dir})
		if err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
		if got := scalar[string](t, db.Metrics.Reader, "SELECT integrity_check FROM pragma_integrity_check"); got != "ok" {
			t.Fatalf("round %d: integrity_check %q", round, got)
		}
		last, rows := scalar[int](t, db.Metrics.Reader, "SELECT max(n) FROM k"), count(t, db.Metrics, "k")
		if last < acked || rows != last {
			t.Fatalf("round %d: max %d, %d rows, %d was acknowledged", round, last, rows, acked)
		}
		closeDB(t, db)
	}
	if during < 5 {
		t.Fatalf("only %d of 15 kills fell into a checkpoint", during)
	}
}
