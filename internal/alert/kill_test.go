package alert

import (
	"bufio"
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/proto"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

const killDir = "HW_ALERT_KILL_DIR"

func openDB(t testing.TB, dir string) *sqlitex.DB {
	t.Helper()
	db, err := sqlitex.Open(context.Background(), sqlitex.Options{Dir: dir, Readers: 2})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func (w *world) outage(sick bool) {
	w.t.Helper()
	failures, passes, disk := 0, 5, 20
	if sick {
		failures, passes, disk = 5, 0, 99
	}
	for n := range 6 {
		w.metric(`INSERT OR REPLACE INTO host_samples (host_id, ts, agent_ts, disk_used_pct) VALUES (?1, ?2, ?2, ?3)`,
			testkit.HostID(n), w.clock.Now().Unix(), disk)
		w.metric("UPDATE check_state SET consecutive_failures = ?, consecutive_successes = ? WHERE check_id = ?",
			failures, passes, fmt.Sprintf("chk_%026d", n))
	}
}

func (w *world) round(alive int, sick bool) {
	w.t.Helper()
	used := int64(20)
	if sick {
		used = 99
	}
	for range 24 {
		w.clock.Advance(15 * time.Second)
		for n := range alive {
			w.engine.Poke(testkit.HostID(n), &proto.Sample{TS: w.clock.Now(), Disks: []proto.Disk{{Mount: "/", TotalBytes: 100, UsedBytes: &used}}})
		}
		w.evaluate(true)
	}
}

func TestFR_ALERT_14_L2_H3_02_ChildThatRunsTheEngine(t *testing.T) {
	dir := os.Getenv(killDir)
	if dir == "" {
		t.Skip("only as a child of the kill test")
	}
	db := openDB(t, dir)
	input := bufio.NewScanner(os.Stdin)
	if !input.Scan() {
		return
	}
	var start int64
	var sick bool
	fmt.Sscan(input.Text(), &start, &sick)
	w := &world{t: t, db: db, clock: clock.NewFake(time.Unix(start, 0))}
	w.restart()
	w.outage(sick)
	fmt.Println("running")
	w.clock.Advance(time.Minute)
	alive := 6
	if sick {
		alive = 4
	}
	w.round(alive, sick)
	fmt.Println("done")
}

func TestFR_ALERT_14_L2_H3_02_KilledAtAnyMomentNothingIsOpenedOrRecoveredTwice(t *testing.T) {
	oneGoroutine(t)
	dir := t.TempDir()
	db := openDB(t, dir)
	w := &world{t: t, db: db, clock: clock.NewFake(testkit.Epoch), hosts: map[string]*simHost{}, checks: map[string]*simCheck{}}
	w.only("host_offline", "disk_almost_full", "check_failing")
	w.exec("UPDATE alert_rules SET for_seconds = 0 WHERE kind = 'metric_threshold'")
	for n := range 6 {
		h := w.host(fmt.Sprintf("h%d", n))
		w.sample(h)
		check := w.check(fmt.Sprintf("c%d", n), h.name)
		if n >= 4 {
			w.exec("UPDATE checks SET host_id = ? WHERE id = ?", testkit.HostID(4), check.id)
		}
		w.storeCheck(check)
	}
	start := testkit.Epoch.Unix()
	db.Close()
	reopen := func() {
		w.db = openDB(t, dir)
	}
	child := func(sick bool, kill time.Duration) time.Duration {
		w.db.Close()
		defer reopen()
		cmd := exec.Command(os.Args[0], "-test.run", "^TestFR_ALERT_14_L2_H3_02_ChildThatRunsTheEngine$", "-test.v")
		cmd.Env = append(os.Environ(), killDir+"="+dir)
		orders, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		lines := bufio.NewScanner(out)
		await := func(want string) {
			var said []string
			for lines.Scan() {
				if lines.Text() == want {
					return
				}
				said = append(said, lines.Text())
			}
			t.Fatal("the child ended before it said ", want, said)
		}
		start += 3600
		fmt.Fprintln(orders, start, sick)
		await("running")
		since := clock.Stopwatch()
		if kill >= 0 {
			time.Sleep(kill)
			cmd.Process.Kill()
			cmd.Wait()
			return 0
		}
		await("done")
		took := since()
		if err := cmd.Wait(); err != nil {
			t.Fatal(err)
		}
		return took
	}
	wipe := func() {
		w.exec("DELETE FROM incidents")
	}
	for _, sick := range []bool{true, false} {
		took := child(sick, -1)
		want := w.summary()
		if len(want) == 0 {
			t.Fatal("an undisturbed run opened nothing")
		}
		if sick {
			wipe()
		}
		undo := func() {
			if sick {
				wipe()
				return
			}
			w.exec("UPDATE incidents SET status = 'open', resolved_at = NULL, resolve_reason = NULL")
			w.exec("DELETE FROM incident_events WHERE type = 'recovered'")
		}
		if !sick {
			undo()
		}
		halfway := 0
		for round := 0; round < 20 || halfway == 0 && round < 200; round++ {
			child(sick, rand.N(took))
			if n := len(w.column("SELECT id FROM incidents WHERE (status = 'open') = ?", sick)); n > 0 && n < len(want) {
				halfway++
			}
			child(sick, -1)
			if got := w.summary(); fmt.Sprint(got) != fmt.Sprint(want) {
				t.Fatalf("sick %v, kill %d:\n%q\nwant\n%q", sick, round, got, want)
			}
			undo()
		}
		if halfway == 0 {
			t.Fatal("no kill left a part of the writes behind, sick", sick)
		}
		t.Log("kills that left a part of the writes behind:", halfway)
		child(sick, -1)
	}
}
