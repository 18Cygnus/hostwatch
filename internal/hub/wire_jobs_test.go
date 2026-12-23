package hub

import (
	"bufio"
	"context"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

func openAt(t testing.TB, dir string) *sqlitex.DB {
	t.Helper()
	db, err := sqlitex.Open(context.Background(), sqlitex.Options{Dir: dir, Readers: 2})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func statements(t testing.TB, w *sqlitex.Writer, list ...string) {
	t.Helper()
	if err := w.Do(context.Background(), func(tx *sqlitex.Tx) error {
		for _, s := range list {
			if _, err := tx.Exec(s); err != nil {
				return fmt.Errorf("%s: %w", s, err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func dump(t testing.TB, r *sqlitex.Reader, query string) (rows []string) {
	t.Helper()
	if err := r.Do(context.Background(), func(tx *sqlitex.Tx) error {
		found, err := tx.Query(query)
		if err != nil {
			return err
		}
		defer found.Close()
		columns, err := found.Columns()
		if err != nil {
			return err
		}
		values, into := make([]any, len(columns)), make([]any, len(columns))
		for i := range values {
			into[i] = &values[i]
		}
		for found.Next() {
			if err := found.Scan(into...); err != nil {
				return err
			}
			rows = append(rows, fmt.Sprint(values...))
		}
		return found.Err()
	}); err != nil {
		t.Fatal(err)
	}
	return rows
}

func count(t testing.TB, r *sqlitex.Reader, from string) string {
	t.Helper()
	return dump(t, r, "SELECT count(*) FROM "+from)[0]
}

func TestFR_METRIC_04_JobsRunAtStartAndThenOnTheirSchedule(t *testing.T) {
	zone, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		t.Fatal(err)
	}
	at := func(day, hour, minute, second int) time.Time {
		return time.Date(2027, 1, day, hour, minute, second, 0, zone)
	}
	for _, c := range []struct {
		now       time.Time
		every, at time.Duration
		want      time.Time
	}{
		{at(1, 10, 0, 0), time.Minute, 5 * time.Second, at(1, 10, 0, 5)},
		{at(1, 10, 0, 5), time.Minute, 5 * time.Second, at(1, 10, 1, 5)},
		{at(1, 10, 1, 0), time.Hour, 2 * time.Minute, at(1, 10, 2, 0)},
		{at(1, 10, 2, 0), time.Hour, 2 * time.Minute, at(1, 11, 2, 0)},
		{at(1, 10, 3, 0), 10 * time.Minute, 0, at(1, 10, 10, 0)},
		{at(1, 3, 0, 0), day, 3*time.Hour + 30*time.Minute, at(1, 3, 30, 0)},
		{at(1, 3, 30, 0), day, 3*time.Hour + 30*time.Minute, at(2, 3, 30, 0)},
	} {
		if got := next(c.now, c.every, c.at); !got.Equal(c.want) {
			t.Errorf("next(%s, %s, %s) = %s, want %s", c.now, c.every, c.at, got, c.want)
		}
	}
}

func TestFR_METRIC_04_3_AChangedRetentionAppliesAtTheNextRun(t *testing.T) {
	db, fake := openAt(t, t.TempDir()), testkit.NewClock()
	if err := testkit.Fill(t.Context(), db, testkit.Epoch, 1, testkit.Spans{Samples: 24 * time.Hour, Disks: 24 * time.Hour, Minutes: 24 * time.Hour, Hours: 48 * time.Hour}); err != nil {
		t.Fatal(err)
	}
	logs := &syncBuffer{}
	j := newJobs(db, fake, slog.New(slog.NewTextHandler(logs, nil)))
	j.tick(t.Context())
	if got := count(t, db.Metrics.Reader, "host_samples"); got != "5760" {
		t.Fatal("deleted within the default retention", got)
	}
	statements(t, db.Hostwatch.Writer, "UPDATE hub_settings SET retention_samples_hours = 6, retention_disk_points_hours = 12")
	fake.Advance(10 * time.Minute)
	j.tick(t.Context())
	if got := count(t, db.Metrics.Reader, "host_samples"); got != "1400" {
		t.Fatal("samples", got)
	}
	if got := count(t, db.Metrics.Reader, "host_disks_1m"); got != "1420" {
		t.Fatal("disk points", got)
	}
	if logs.String() != "" {
		t.Fatal(logs)
	}
	for _, column := range []string{"retention_samples_hours = 5", "retention_rollup_1m_days = 0", "retention_rollup_1h_days = 6", "retention_audit_days = 89"} {
		err := db.Hostwatch.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
			_, err := tx.Exec("UPDATE hub_settings SET " + column)
			return err
		})
		if err == nil {
			t.Fatal("FR-METRIC-04 4: accepted", column)
		}
	}
}

func TestFR_METRIC_04_OldHostwatchRowsAreRemovedAndOpenIncidentsKept(t *testing.T) {
	db, fake := openAt(t, t.TempDir()), testkit.NewClock()
	now := testkit.Epoch.Unix()
	ago := func(days int64) int64 { return now - days*86400 }
	err := db.Hostwatch.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
		exec := func(query string, args ...any) {
			if _, err := tx.Exec(query, args...); err != nil {
				t.Fatal(query, err)
			}
		}
		exec("INSERT INTO users (id, email, display_name, role, created_via) VALUES ('usr_01AAAAAAAAAAAAAAAAAAAAAAAA', 'a@b.c', 'a', 'admin', 'bootstrap')")
		month := []int64{400, 31, 29, 6}
		for i, days := range []int64{400, 30, 8, 6} {
			id := func(prefix string) string { return fmt.Sprintf("%s_%026d", prefix, i) }
			exec("INSERT INTO audit_events (id, ts, actor_label, action) VALUES (?, ?, 'system', 'a.b')", id("aud"), ago(days))
			exec("INSERT INTO sessions (id, user_id, token_hash, csrf_token, expires_at) VALUES (?, 'usr_01AAAAAAAAAAAAAAAAAAAAAAAA', ?, ?, ?)",
				id("ses"), fmt.Sprintf("%064d", i), strings.Repeat("c", 32), ago(days))
			exec("INSERT INTO invites (id, token_hash, token_prefix, role, expires_at) VALUES (?, ?, 'p', 'viewer', ?)", id("inv"), fmt.Sprintf("%064d", i), ago(month[i]))
			exec("INSERT INTO enrollment_tokens (id, token_hash, token_prefix, expires_at, revoked_at) VALUES (?, ?, 'p', ?, ?)", id("tok"), fmt.Sprintf("%064d", i), ago(-1), ago(month[i]))
			exec("INSERT INTO silences (id, rule_id, starts_at, ends_at) SELECT ?, id, 0, ? FROM alert_rules LIMIT 1", id("sil"), ago(month[i]))
			exec(`INSERT INTO incidents (id, rule_name, rule_kind, urgency, severity, dedup_key, subject_type, title, status, opened_at, resolved_at, resolve_reason)
				VALUES (?, 'r', 'k', 'wake', 'crit', ?, 'hub', 't', 'resolved', 1, ?, 'recovered')`, id("inc"), id("key"), ago(days))
		}
		exec(`INSERT INTO incidents (id, rule_name, rule_kind, urgency, severity, dedup_key, subject_type, title, opened_at)
			VALUES ('inc_99999999999999999999999999', 'r', 'k', 'wake', 'crit', 'open', 'hub', 't', 1)`)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	logs := &syncBuffer{}
	newJobs(db, fake, slog.New(slog.NewTextHandler(logs, nil))).tick(t.Context())
	for table, want := range map[string]string{"audit_events": "3", "sessions": "1", "invites": "2", "enrollment_tokens": "2", "silences": "2", "incidents": "4"} {
		if got := count(t, db.Hostwatch.Reader, table); got != want {
			t.Error(table, got, "want", want)
		}
	}
	if logs.String() != "" {
		t.Fatal(logs)
	}
}

func TestFR_HOST_07_2_H3_08_TheSweepRunsWhenTheHubStarts(t *testing.T) {
	o, logs := options(t)
	db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: o.Config.DataDir})
	if err != nil {
		t.Fatal(err)
	}
	if err := testkit.Fill(t.Context(), db, time.Now(), 2, testkit.Spans{Samples: time.Hour, Disks: time.Hour, Minutes: time.Hour, Hours: 2 * time.Hour}); err != nil {
		t.Fatal(err)
	}
	statements(t, db.Hostwatch.Writer, "DELETE FROM hosts WHERE id = '"+testkit.HostID(0)+"'")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	running := make(chan *sqlitex.DB, 1)
	r := boot(t, o, func(ctx context.Context, db *sqlitex.DB, o Options) (http.Handler, error) {
		running <- db
		return wireHTTP(ctx, db, o)
	})
	hub := <-running
	for end := time.Now().Add(10 * time.Second); count(t, hub.Metrics.Reader, "host_samples") != "240"; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the rows of the deleted host are still there", logs)
		}
	}
	await(t, r.url+"/healthz", http.StatusOK)
	r.stop()
	if err := r.wait(t); err != nil {
		t.Fatal(err)
	}
	db = openAt(t, o.Config.DataDir)
	for _, table := range []string{"host_samples", "host_disks_1m", "host_presence", "host_rollups_1m", "host_rollups_1h"} {
		got := dump(t, db.Metrics.Reader, "SELECT DISTINCT host_id FROM "+table)
		if !slices.Equal(got, []string{testkit.HostID(1)}) {
			t.Fatal(table, got)
		}
	}
}

const jobsChild = "HW_JOBS_CHILD_DIR"

const (
	killStep  = 7 * time.Minute
	killSpan  = 36 * time.Hour
	killHosts = 4
)

func playJobs(db *sqlitex.DB, log *slog.Logger) {
	start := testkit.Epoch.Add(-killSpan + time.Hour)
	db.Metrics.Reader.Do(context.Background(), func(tx *sqlitex.Tx) error {
		var mark int64
		err := tx.QueryRow("SELECT CAST(value AS INTEGER) FROM metrics_meta WHERE key = 'rollup_1m.watermark'").Scan(&mark)
		if err == nil {
			start = start.Add(max(0, time.Unix(mark, 0).Sub(start)).Truncate(killStep))
		}
		return err
	})
	fake := clock.NewFake(start)
	for fake.Now().Before(testkit.Epoch.Add(3 * time.Hour)) {
		newJobs(db, fake, log).tick(context.Background())
		fake.Advance(killStep)
	}
}

func TestFR_METRIC_03_H3_02_ChildThatRunsTheJobs(t *testing.T) {
	dir := os.Getenv(jobsChild)
	if dir == "" {
		t.Skip("only as a child of the kill test")
	}
	db := openAt(t, dir)
	fmt.Println("ready")
	playJobs(db, slog.New(slog.NewTextHandler(os.Stdout, nil)))
	fmt.Println("done")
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
	sw := clock.Stopwatch()
	playJobs(clean, slog.New(slog.NewTextHandler(logs, nil)))
	whole := sw()
	if logs.String() != "" {
		t.Fatal(logs)
	}

	interrupted := 0
	for round := range 50 {
		cmd := exec.Command(os.Args[0], "-test.run", "^TestFR_METRIC_03_H3_02_ChildThatRunsTheJobs$", "-test.v")
		cmd.Env = append(os.Environ(), jobsChild+"="+killed)
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		lines := bufio.NewScanner(out)
		for lines.Scan() && lines.Text() != "ready" {
		}
		stop := time.AfterFunc(rand.N(whole/30+time.Millisecond), func() { cmd.Process.Kill() })
		finished := false
		for lines.Scan() {
			if strings.Contains(lines.Text(), "background job failed") {
				t.Fatal(round, lines.Text())
			}
			finished = finished || lines.Text() == "done"
		}
		cmd.Wait()
		stop.Stop()
		if !finished {
			interrupted++
		}
	}
	db := openAt(t, killed)
	t.Log("hourly buckets the children left behind:", count(t, db.Metrics.Reader, "host_rollups_1h"))
	playJobs(db, slog.New(slog.NewTextHandler(logs, nil)))
	if logs.String() != "" {
		t.Fatal(logs)
	}
	t.Logf("%d of 50 children were killed before they finished; one undisturbed run takes %s", interrupted, whole)
	if interrupted < 10 {
		t.Fatal("too few children were killed in the middle", interrupted)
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
