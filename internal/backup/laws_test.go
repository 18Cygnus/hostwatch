package backup

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func setting(name string, otherwise int) int {
	if n, err := strconv.Atoi(os.Getenv(name)); err == nil {
		return n
	}
	return otherwise
}

func (w *world) pair(n int) error {
	return w.db.Hostwatch.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
		if _, err := tx.Exec("INSERT INTO tags (id, name) VALUES (printf('tag_%026d', ?), 'p-' || ?)", n, n); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT INTO audit_events (id, actor_label, action) VALUES (printf('aud_%026d', ?), ?, 'test.pair')", n, n)
		return err
	})
}

const wholePairs = `SELECT (SELECT count(*) FROM tags) || ' ' || (SELECT count(*) FROM audit_events) || ' ' ||
	(SELECT coalesce(max(CAST(substr(id, 5) AS INTEGER)), 0) FROM tags) || ' ' ||
	(SELECT count(*) FROM tags JOIN audit_events ON audit_events.id = 'aud_' || substr(tags.id, 5))`

func pairsIn(t testing.TB, archive string) int {
	t.Helper()
	db, dir := secondHubIn(t, archive)
	defer func() {
		db.Close()
		os.RemoveAll(dir)
	}()
	var got string
	if err := db.Hostwatch.Reader.Do(context.Background(), func(tx *sqlitex.Tx) error {
		return tx.QueryRow(wholePairs).Scan(&got)
	}); err != nil {
		t.Fatal(err)
	}
	f := strings.Fields(got)
	if f[0] != f[1] || f[0] != f[2] || f[0] != f[3] {
		t.Fatalf("%s holds half of a write: tags, audit rows, newest, matched = %s", archive, got)
	}
	n, _ := strconv.Atoi(f[0])
	return n
}

func (w *world) newest() (path string, ok bool) {
	w.t.Helper()
	runs := w.runs()
	for _, r := range slices.Backward(runs) {
		if r.Status == "ok" {
			if r.LocalDeletedAt != nil || r.LocalPath == nil {
				w.t.Fatalf("the newest good backup was removed: %+v", r)
			}
			return w.s.resolve(*r.LocalPath), true
		}
	}
	return "", false
}

const mostPairs = 300

func TestFR_BACKUP_02_04_B1_01_TheLawsHoldThroughRandomSequencesWithWritesGoingOn(t *testing.T) {
	disk, inside := onTmpfs(t, "size=256m")
	if !inside {
		return
	}
	t.Setenv("TMPDIR", disk)
	t.Setenv("GOTMPDIR", disk)
	seed := rand.Uint64()
	random := rand.New(rand.NewPCG(seed, 0))
	sequences := setting("HW_BACKUP_SEQUENCES", 40)
	var w *world
	var committed, stop = 0, make(chan struct{})
	var writer chan int
	halt := func() {
		if writer != nil {
			close(stop)
			committed = <-writer
			writer = nil
		}
	}
	write := func() {
		stop, writer = make(chan struct{}), make(chan int)
		go func(n int, out chan int, stop chan struct{}) {
			for {
				select {
				case <-stop:
					out <- n
					return
				case <-time.After(time.Millisecond):
				}
				if n == mostPairs {
					w.exec("UPDATE hub_settings SET updated_at = updated_at + 1")
					continue
				}
				if err := w.pair(n + 1); err != nil {
					t.Error(err)
				}
				n++
			}
		}(committed, writer, stop)
	}
	defer halt()
	for sequence := range sequences {
		if sequence%10 == 0 {
			halt()
			if w != nil {
				w.stop()
				w.must(os.RemoveAll(filepath.Dir(w.data)))
			}
			w, committed = newWorld(t), 0
			write()
		}
		for step := range 6 {
			before := files(t, w.folder())
			op := random.IntN(8)
			where := fmt.Sprintf("seed %d, sequence %d, step %d, op %d", seed, sequence, step, op)
			succeeded := false
			switch op {
			case 0, 1:
				succeeded = true
				w.must(w.backup())
			case 2:
				run, err := w.s.begin(context.Background(), "manual", nil, nil)
				w.must(err)
				ctx, cancel := context.WithTimeout(context.Background(), time.Duration(random.IntN(20000))*time.Microsecond)
				succeeded = w.s.finish(ctx, run) == nil
				cancel()
			case 3:
				w.must(os.MkdirAll(w.folder(), 0o700))
				w.must(os.Rename(w.folder(), w.folder()+".aside"))
				w.must(os.WriteFile(w.folder(), nil, 0o600))
				if err := w.backup(); err == nil {
					t.Fatal(where, "a backup was made into a file")
				}
				w.must(os.Remove(w.folder()))
				w.must(os.Rename(w.folder()+".aside", w.folder()))
			case 4:
				w.exec("UPDATE backup_settings SET keep_count = ?", 1+random.IntN(3))
			case 5:
				w.clock.Advance(time.Duration(random.IntN(40)) * time.Hour)
				count := len(w.runs())
				w.wake()
				succeeded = len(w.runs()) > count
			case 6:
				w.clock.Jump(time.Duration(random.IntN(200)-100) * time.Hour)
			case 7:
				halt()
				run, err := w.s.begin(context.Background(), "manual", nil, nil)
				w.must(err)
				if random.IntN(2) == 0 {
					_, _, _, err = w.s.archive(context.Background(), run)
					w.must(err)
					succeeded = true
				}
				w.restart()
				write()
			}
			w.laws()
			after := files(t, w.folder())
			if !succeeded && slices.ContainsFunc(before, func(n string) bool { return !slices.Contains(after, n) }) {
				t.Fatal(where, "an archive was removed without a new good backup", before, after)
			}
			if listed := w.listed(); !slices.Equal(after, listed) {
				t.Fatal(where, "the folder and the list differ", after, listed)
			}
			if path, ok := w.newest(); ok {
				if _, err := os.Stat(path); err != nil {
					t.Fatal(where, err)
				}
				if succeeded && op != 7 {
					halt()
					if n := pairsIn(t, path); n > committed {
						t.Fatal(where, "more writes than were made", n, committed)
					}
					write()
				}
			}
		}
	}
}

func TestFR_BACKUP_02_B2_TheSnapshotHoldsEveryWriteBeforeItWholeAndNoneHalf(t *testing.T) {
	w := newWorld(t)
	grow(w, 8)
	w.exec("DELETE FROM audit_events")
	n := 0
	for ; n < 50; n++ {
		w.must(w.pair(n + 1))
	}
	stop, done := make(chan struct{}), make(chan int)
	go func() {
		for i := n; ; i++ {
			select {
			case <-stop:
				done <- i
				return
			default:
			}
			if err := w.pair(i + 1); err != nil {
				t.Error(err)
			}
		}
	}()
	before := scalar[int](w, "SELECT count(*) FROM tags")
	w.must(w.backup())
	close(stop)
	after := <-done
	got := pairsIn(t, w.s.resolve(*w.last().LocalPath))
	if got < before || got > after {
		t.Fatal(before, got, after)
	}
}

const (
	victim    = "HW_BACKUP_VICTIM"
	upgrading = "HW_BACKUP_UPGRADING"
	slow      = addTable + "WITH RECURSIVE c (x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c LIMIT 100000000) INSERT INTO upgraded SELECT x FROM c;\n"
)

func TestMain(m *testing.M) {
	if data := os.Getenv(victim); data != "" {
		endless(data)
	}
	if data := os.Getenv(upgrading); data != "" {
		fmt.Println("ready")
		if upgrade(&testing.T{}, data, io.Discard, newer(&testing.T{}, slow)) != nil {
			os.Exit(3)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func endless(data string) {
	db, err := sqlitex.Open(context.Background(), sqlitex.Options{Dir: data, Readers: 2})
	if err != nil {
		os.Exit(3)
	}
	w := New(db.Hostwatch, data, clock.Real{}, slog.New(slog.DiscardHandler))
	n := 0
	if err := db.Hostwatch.Reader.Do(context.Background(), func(tx *sqlitex.Tx) error {
		return tx.QueryRow("SELECT count(*) FROM tags").Scan(&n)
	}); err != nil {
		os.Exit(3)
	}
	go func() {
		world := &world{db: db}
		for ; ; n++ {
			if world.pair(n+1) != nil {
				os.Exit(3)
			}
			time.Sleep(time.Millisecond)
		}
	}()
	w.Recover(context.Background())
	fmt.Println("ready")
	for {
		run, err := w.begin(context.Background(), "manual", nil, nil)
		if err != nil || w.finish(context.Background(), run) != nil {
			os.Exit(3)
		}
	}
}

func killWhen(t *testing.T, env string, moment func()) {
	t.Helper()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), env)
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if line, err := bufio.NewReader(out).ReadString('\n'); line != "ready\n" {
		cmd.Process.Kill()
		t.Fatal(line, err)
	}
	moment()
	cmd.Process.Signal(syscall.SIGKILL)
	cmd.Wait()
	if status := cmd.ProcessState.Sys().(syscall.WaitStatus); status.Signal() != syscall.SIGKILL {
		t.Fatal("the backups stopped by themselves", cmd.ProcessState)
	}
}

func TestFR_BACKUP_02_04_B1_03_KilledAtAnyMomentOfABackupAndItsRetention(t *testing.T) {
	seed := rand.Uint64()
	random := rand.New(rand.NewPCG(seed, 0))
	w := newWorld(t)
	grow(w, 2)
	w.exec("DELETE FROM audit_events")
	w.exec("UPDATE backup_settings SET keep_count = 2")
	w.must(w.backup())
	cut := map[string]int{}
	for round := range setting("HW_BACKUP_KILLS", 40) {
		w.stop()
		event := []string{"", ".db.tmp", ".tar.gz.tmp", "removal"}[round%4]
		killWhen(t, victim+"="+w.data, func() {
			if event == "" {
				time.Sleep(time.Duration(random.IntN(150)) * time.Millisecond)
				return
			}
			had := archives(t, w.folder())
			for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
				now := files(t, w.folder())
				if event == "removal" && slices.ContainsFunc(had, func(n string) bool { return !slices.Contains(now, n) }) {
					return
				}
				if event != "removal" && slices.ContainsFunc(now, func(n string) bool { return strings.HasSuffix(n, event) }) {
					return
				}
				had = archivesIn(now)
			}
			t.Error("never saw", event)
		})
		for _, name := range files(t, w.folder()) {
			if strings.Contains(name, ".tmp") {
				cut["temporary"]++
				break
			}
		}
		w.open()
		cut["running"] += scalar[int](w, "SELECT count(*) FROM backup_runs WHERE status = 'running'")
		w.s.Recover(context.Background())
		w.laws()
		where := fmt.Sprintf("seed %d, round %d, at %q", seed, round, event)
		if after, listed := files(t, w.folder()), w.listed(); !slices.Equal(after, listed) || len(after) == 0 {
			t.Fatal(where, after, listed)
		}
		if scalar[int](w, "SELECT count(*) FROM backup_runs WHERE status = 'running'") != 0 {
			t.Fatal(where, "a run is still shown as running")
		}
		path, ok := w.newest()
		if !ok {
			t.Fatal(where, "no good backup is left")
		}
		pairsIn(t, path)
		w.must(w.backup())
		if after, listed := files(t, w.folder()), w.listed(); !slices.Equal(after, listed) || len(after) != 2 {
			t.Fatal(where, "a backup that finishes does not leave keep_count archives", after, listed)
		}
	}
	t.Log("kills that left", cut)
	if cut["temporary"] == 0 || cut["running"] == 0 {
		t.Fatal("no kill hit a backup in the middle", cut)
	}
}

func archives(t testing.TB, dir string) []string { return archivesIn(files(t, dir)) }

func archivesIn(names []string) (out []string) {
	for _, n := range names {
		if archiveName.MatchString(filepath.Base(n)) {
			out = append(out, n)
		}
	}
	return out
}

func TestFR_BACKUP_07_B6_KilledDuringTheBackupOrTheMigration(t *testing.T) {
	for name, seen := range map[string]func(w *world) bool{
		"during the backup": func(w *world) bool {
			return slices.ContainsFunc(files(t, w.folder()), func(n string) bool { return strings.Contains(n, ".tmp") })
		},
		"during the migration": func(w *world) bool {
			return len(archives(t, w.folder())) == 1
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			grow(w, 4)
			w.stop()
			killWhen(t, upgrading+"="+w.data, func() {
				for deadline := time.Now().Add(20 * time.Second); !seen(w); {
					if time.Now().After(deadline) {
						t.Error("never happened")
						return
					}
				}
				if name == "during the migration" {
					time.Sleep(200 * time.Millisecond)
				}
			})
			w.open()
			if schema(w) != "1,2" {
				t.Fatal("a half migration stayed", schema(w))
			}
			w.stop()
			w.must(upgrade(t, w.data, w.log, newer(t, addTable)))
			w.reopen(addTable)
			if schema(w) != "1,2,3" || w.last().Status != "ok" || w.last().Trigger != "pre_upgrade" {
				t.Fatalf("%s %+v", schema(w), w.runs())
			}
			w.laws()
			if after, listed := files(t, w.folder()), w.listed(); !slices.Equal(after, listed) {
				t.Fatal(after, listed)
			}
		})
	}
}
