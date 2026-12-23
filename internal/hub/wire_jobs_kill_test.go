//go:build !race

package hub

import (
	"bufio"
	"context"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

const jobsChild = "HW_JOBS_CHILD_DIR"

const (
	killStep  = 7 * time.Minute
	killSpan  = 36 * time.Hour
	killHosts = 4
)

func playJobs(db *sqlitex.DB, log *slog.Logger, between func()) {
	start := testkit.Epoch.Add(-killSpan + time.Hour)
	db.Metrics.Reader.Do(context.Background(), func(tx *sqlitex.Tx) error {
		var mark int64
		err := tx.QueryRow("SELECT CAST(value AS INTEGER) FROM metrics_meta WHERE key = 'rollup_1m.watermark'").Scan(&mark)
		if err == nil {
			start = start.Add(max(0, time.Unix(mark, 0).Sub(start)).Truncate(killStep) + killStep)
		}
		return err
	})
	fake := clock.NewFake(start)
	for fake.Now().Before(testkit.Epoch.Add(3 * time.Hour)) {
		newJobs(db, fake, log).tick(context.Background())
		fake.Advance(killStep)
		between()
	}
}

func TestFR_METRIC_03_H3_02_ChildThatRunsTheJobs(t *testing.T) {
	dir := os.Getenv(jobsChild)
	if dir == "" {
		t.Skip("only as a child of the kill test")
	}
	db := openAt(t, dir)
	orders := bufio.NewScanner(os.Stdin)
	if !orders.Scan() {
		return
	}
	playJobs(db, slog.New(slog.NewTextHandler(os.Stdout, nil)), func() {
		fmt.Println("ticked")
		if !orders.Scan() {
			os.Exit(1)
		}
	})
}

func killSeed(t *testing.T, dir string) {
	t.Helper()
	db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for h := range killHosts {
		id := testkit.HostID(h)
		statements(t, db.Hostwatch.Writer, fmt.Sprintf("INSERT INTO hosts (id, name, agent_secret_hash) VALUES ('%s', 'h%d', '%064d')", id, h, h))
		statements(t, db.Metrics.Writer,
			fmt.Sprintf("INSERT INTO host_presence (host_id, last_seen_at) VALUES ('%s', 1)", id),
			fmt.Sprintf(`WITH RECURSIVE at(ts) AS (SELECT %d UNION ALL SELECT ts + 30 FROM at WHERE ts + 30 < %d)
				INSERT INTO host_samples (host_id, ts, agent_ts, cpu_pct, load1) SELECT '%s', ts, ts, (ts / 30 %% 997) / 10.0, ts %% 13 FROM at`,
				testkit.Epoch.Add(-killSpan).Unix(), testkit.Epoch.Unix(), id))
	}
	statements(t, db.Hostwatch.Writer, "UPDATE hub_settings SET retention_samples_hours = 6, retention_rollup_1m_days = 1")
}

func TestFR_METRIC_03_H3_02_KilledInTheMiddleFiftyTimesLosesAndDoublesNothing(t *testing.T) {
	undisturbed, killed := t.TempDir(), t.TempDir()
	killSeed(t, undisturbed)
	killSeed(t, killed)
	logs := &syncBuffer{}
	clean := openAt(t, undisturbed)
	playJobs(clean, slog.New(slog.NewTextHandler(logs, nil)), func() {})
	if logs.String() != "" {
		t.Fatal(logs)
	}

	for round := range 50 {
		cmd := exec.Command(os.Args[0], "-test.run", "^TestFR_METRIC_03_H3_02_ChildThatRunsTheJobs$", "-test.v")
		cmd.Env = append(os.Environ(), jobsChild+"="+killed)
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
		tick := func() time.Duration {
			sw := clock.Stopwatch()
			fmt.Fprintln(orders)
			for lines.Scan() && lines.Text() != "ticked" {
				if strings.Contains(lines.Text(), "background job failed") {
					t.Fatal(round, lines.Text())
				}
			}
			if lines.Text() != "ticked" {
				t.Fatal(round, "the child stopped before it was killed", lines.Err())
			}
			return sw()
		}
		last := tick()
		for range 1 + rand.N(5) {
			last = tick()
		}
		fmt.Fprintln(orders)
		time.Sleep(rand.N(last))
		cmd.Process.Kill()
		for lines.Scan() {
			if strings.Contains(lines.Text(), "background job failed") {
				t.Fatal(round, lines.Text())
			}
		}
		cmd.Wait()
	}
	db := openAt(t, killed)
	left, err := strconv.Atoi(count(t, db.Metrics.Reader, "host_rollups_1h"))
	if err != nil {
		t.Fatal(err)
	}
	t.Log("hourly buckets the children left behind:", left)
	if left < 4*killHosts || left >= killHosts*int(killSpan/time.Hour) {
		t.Fatal("the children were not killed in the middle of the work", left)
	}
	playJobs(db, slog.New(slog.NewTextHandler(logs, nil)), func() {})
	if logs.String() != "" {
		t.Fatal(logs)
	}
	for _, query := range []string{
		"SELECT * FROM host_samples ORDER BY host_id, ts",
		"SELECT * FROM host_rollups_1m ORDER BY host_id, ts",
		"SELECT * FROM host_rollups_1h ORDER BY host_id, ts",
		"SELECT key, value FROM metrics_meta ORDER BY key",
	} {
		got, want := dump(t, db.Metrics.Reader, query), dump(t, clean.Metrics.Reader, query)
		if !slices.Equal(got, want) {
			t.Fatalf("%s: %d rows, want %d", query, len(got), len(want))
		}
	}
	hours := int(killSpan / time.Hour)
	if got := count(t, db.Metrics.Reader, "host_rollups_1h"); got != fmt.Sprint(killHosts*hours) {
		t.Fatal("hourly buckets", got, killHosts*hours)
	}
	if got := dump(t, db.Metrics.Reader, "SELECT sum(n) FROM host_rollups_1h")[0]; got != fmt.Sprint(killHosts*hours*120) {
		t.Fatal("samples counted in the hourly buckets", got)
	}
}
