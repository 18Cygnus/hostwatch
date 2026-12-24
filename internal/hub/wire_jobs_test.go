package hub

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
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
	ran := dump(t, db.Metrics.Reader, "SELECT key, value FROM metrics_meta WHERE key LIKE 'job.retention_raw.%' OR key LIKE 'job.purge_auth.%' ORDER BY key")
	if want := []string{fmt.Sprint("job.purge_auth.last_run_at", testkit.Epoch.Unix()), fmt.Sprint("job.retention_raw.last_run_at", fake.Now().Unix())}; !slices.Equal(ran, want) {
		t.Fatalf("%q, want %q", ran, want)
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

func TestFR_INC_09_1_2_L3_10_OldResolvedIncidentsLeaveWithTheirTimelineAndOpenAndLatchedOnesStay(t *testing.T) {
	db, fake := openAt(t, t.TempDir()), testkit.NewClock()
	for n, row := range []struct {
		days    int64
		latched bool
		open    bool
	}{{366, false, false}, {364, false, false}, {28, false, false}, {730, false, true}, {730, true, false}} {
		id := fmt.Sprintf("inc_%026d", n)
		status, resolved, reason := "resolved", fmt.Sprint(testkit.Epoch.Unix()-row.days*86400), "'recovered'"
		if row.open {
			status, resolved, reason = "open", "NULL", "NULL"
		}
		statements(t, db.Hostwatch.Writer, fmt.Sprintf(`INSERT INTO incidents (id, rule_name, rule_kind, urgency, severity, dedup_key, subject_type, title, status, opened_at, resolved_at, resolve_reason, manual_latch)
			VALUES ('%s', 'r', 'k', 'wake', 'crit', '%s', 'hub', '%d', '%s', 1, %s, %s, %t)`, id, id, row.days, status, resolved, reason, row.latched),
			fmt.Sprintf("INSERT INTO incident_events (id, incident_id, ts, type, text) VALUES ('iev_%026d', '%s', 1, 'opened', '%d')", n, id, row.days))
	}
	left := func(want ...string) {
		t.Helper()
		for _, query := range []string{"SELECT title FROM incidents ORDER BY id", "SELECT text FROM incident_events ORDER BY id"} {
			if got := dump(t, db.Hostwatch.Reader, query); !slices.Equal(got, want) {
				t.Error(query, got, want)
			}
		}
	}
	jobs := newJobs(db, fake, slog.New(slog.DiscardHandler))
	jobs.tick(t.Context())
	left("364", "28", "730", "730")
	statements(t, db.Hostwatch.Writer, "UPDATE hub_settings SET retention_incident_days = 30")
	fake.Advance(25 * time.Hour)
	jobs.tick(t.Context())
	left("28", "730", "730")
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
	for end := time.Now().Add(10 * time.Second); count(t, hub.Metrics.Reader, "host_presence") != "1"; time.Sleep(20 * time.Millisecond) {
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

const checkID = "chk_01AAAAAAAAAAAAAAAAAAAAAAAA"

func TestFR_METRIC_03_P2_01_AHubClockThatWasAheadStopsNoJob(t *testing.T) {
	db, fake := openAt(t, t.TempDir()), testkit.NewClock()
	host := testkit.HostID(1)
	statements(t, db.Hostwatch.Writer, "INSERT INTO hosts (id, name, agent_secret_hash) VALUES ('"+host+"', 'h', printf('%064d', 1))",
		"INSERT INTO checks (id, name, type, target) VALUES ('"+checkID+"', 'c', 'tcp', 'h:1')")
	statements(t, db.Metrics.Writer,
		"INSERT INTO host_presence (host_id, last_seen_at) VALUES ('"+host+"', 1)",
		"INSERT INTO check_state (check_id, state_since) VALUES ('"+checkID+"', 1)")
	logs := &syncBuffer{}
	j := newJobs(db, fake, slog.New(slog.NewTextHandler(logs, nil)))
	fake.Advance(6 * time.Hour)
	j.tick(t.Context())
	fake.Advance(-6 * time.Hour)
	for range 5 * 60 {
		fake.Advance(time.Minute)
		now := fake.Now().Unix()
		statements(t, db.Metrics.Writer,
			fmt.Sprintf("INSERT INTO host_samples (host_id, ts, agent_ts) VALUES ('%s', %d, %d)", host, now-30, now-30),
			fmt.Sprintf("INSERT INTO check_results (check_id, ts, ok) VALUES ('%s', %d, 1)", checkID, now-30))
		j.tick(t.Context())
	}
	if got := count(t, db.Metrics.Reader, "host_rollups_1m"); got != "299" {
		t.Error("minute buckets", got)
	}
	if got := count(t, db.Metrics.Reader, "host_rollups_1h"); got != "4" {
		t.Error("hour buckets", got)
	}
	if got := count(t, db.Metrics.Reader, "check_rollups_1h"); got != "4" {
		t.Error("check hours", got)
	}
	if logs.String() != "" {
		t.Fatal(logs)
	}
}

func TestFR_METRIC_03_P2_01_NoMinutesRolledLeavesTheHoursAlone(t *testing.T) {
	db := openAt(t, t.TempDir())
	now := testkit.Epoch.Unix()
	if err := storemetrics.RollupHours(t.Context(), db.Metrics.Writer, now, now-86400); err != nil {
		t.Fatal(err)
	}
	if got := count(t, db.Metrics.Reader, "metrics_meta"); got != "0" {
		t.Fatal("a watermark was written without minutes", got)
	}
}

func TestFR_METRIC_04_P2_03_ADayOfTheScheduleKeepsWhatIsFreshAndDropsWhatIsNot(t *testing.T) {
	db, fake := openAt(t, t.TempDir()), testkit.NewClock()
	end := testkit.Epoch.Add(24 * time.Hour)
	ago := func(d time.Duration) int64 { return end.Add(-d).Unix() }
	live, gone := testkit.HostID(1), testkit.HostID(2)
	statements(t, db.Hostwatch.Writer, "UPDATE hub_settings SET timezone = 'Asia/Jakarta'",
		"INSERT INTO hosts (id, name, agent_secret_hash) VALUES ('"+live+"', 'h', printf('%064d', 1))",
		"INSERT INTO checks (id, name, type, target) VALUES ('"+checkID+"', 'c', 'tcp', 'h:1')")
	for _, host := range []string{live, gone} {
		statements(t, db.Metrics.Writer,
			fmt.Sprintf("INSERT INTO host_presence (host_id, last_seen_at) VALUES ('%s', 1)", host),
			fmt.Sprintf("INSERT INTO host_samples (host_id, ts, agent_ts) VALUES ('%[1]s', %[2]d, %[2]d), ('%[1]s', %[3]d, %[3]d)", host, ago(49*time.Hour), ago(2*time.Hour)),
			fmt.Sprintf("INSERT INTO host_disks_1m (host_id, mount, ts, used_bytes, total_bytes) VALUES ('%[1]s', '/', %[2]d, 1, 2), ('%[1]s', '/', %[3]d, 1, 2)", host, ago(73*time.Hour), ago(2*time.Hour)),
			fmt.Sprintf("INSERT INTO host_rollups_1m (host_id, ts, n) VALUES ('%s', %d, 1)", host, ago(16*24*time.Hour)),
			fmt.Sprintf("INSERT INTO host_rollups_1h (host_id, ts, n) VALUES ('%s', %d, 1)", host, ago(92*24*time.Hour)))
	}
	statements(t, db.Metrics.Writer,
		"INSERT INTO check_state (check_id, state_since) VALUES ('"+checkID+"', 1)",
		fmt.Sprintf("INSERT INTO check_results (check_id, ts, ok) VALUES ('%[1]s', %[2]d, 1), ('%[1]s', %[3]d, 1)", checkID, ago(9*24*time.Hour), ago(2*time.Hour)),
		fmt.Sprintf("INSERT INTO check_rollups_1h (check_id, ts, runs, ok_runs, fail_runs, slow_runs) VALUES ('%[1]s', %[2]d, 1, 1, 0, 0), ('%[1]s', %[3]d, 1, 1, 0, 0)",
			checkID, ago(121*24*time.Hour), ago(10*24*time.Hour)),
		fmt.Sprintf(`WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM n WHERE i < 39999)
			INSERT INTO hub_events (ts, kind, text) SELECT %d, 'host_online', printf('%%.*c', 300, 'x') FROM n`, ago(9*24*time.Hour)),
		fmt.Sprintf("INSERT INTO hub_events (ts, kind, text) VALUES (%d, 'host_online', 'fresh')", ago(24*time.Hour)),
		fmt.Sprintf(`INSERT INTO notification_outbox (kind, channel_id, payload_json, state, next_attempt_at, created_at)
			VALUES ('firing', 'c', '{}', 'sent', 0, %d), ('firing', 'c', '{}', 'sent', 0, %d)`, ago(9*24*time.Hour), ago(24*time.Hour)))
	pages := func() int {
		n, err := strconv.Atoi(dump(t, db.Metrics.Reader, "SELECT page_count FROM pragma_page_count")[0])
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := pages()
	logs := &syncBuffer{}
	j := newJobs(db, fake, slog.New(slog.NewTextHandler(logs, nil)))
	for !fake.Now().After(end) {
		j.tick(t.Context())
		fake.Advance(5 * time.Minute)
	}
	if logs.String() != "" {
		t.Fatal(logs)
	}
	for from, want := range map[string]string{
		"host_samples": "1", "host_disks_1m": "1", "host_rollups_1m": "2", "host_rollups_1h": "2",
		"check_results": "1", "check_rollups_1h": "2", "hub_events": "1", "notification_outbox": "1", "host_presence": "1", "check_state": "1",
	} {
		if got := count(t, db.Metrics.Reader, from); got != want {
			t.Error(from, got, "want", want)
		}
	}
	if freed := before - pages(); freed < 1800 {
		t.Error("the daily vacuum gave back", freed, "pages")
	}
	jakarta, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		t.Fatal(err)
	}
	for name, at := range map[string]string{"purge_auth": "03:15", "retention_audit": "03:20", "retention_incidents": "03:25",
		"retention_rollup_1h": "03:30", "orphan_sweep": "03:40", "incremental_vacuum": "03:50", "optimize": "04:00"} {
		last, err := strconv.ParseInt(dump(t, db.Metrics.Reader, "SELECT value FROM metrics_meta WHERE key = 'job."+name+".last_run_at'")[0], 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		if got := time.Unix(last, 0).In(jakarta).Format("2 15:04"); got != "2 "+at {
			t.Error(name, "last ran at", got, "want 2", at)
		}
	}
}

func TestFR_METRIC_04_P2_03_ZeroDaysKeepsAuditAndIncidentsForever(t *testing.T) {
	db, fake := openAt(t, t.TempDir()), testkit.NewClock()
	statements(t, db.Hostwatch.Writer, "UPDATE hub_settings SET retention_audit_days = 0, retention_incident_days = 0",
		"INSERT INTO audit_events (id, ts, actor_label, action) VALUES ('aud_00000000000000000000000001', 1, 'system', 'a.b')",
		`INSERT INTO incidents (id, rule_name, rule_kind, urgency, severity, dedup_key, subject_type, title, status, opened_at, resolved_at, resolve_reason)
			VALUES ('inc_00000000000000000000000001', 'r', 'k', 'wake', 'crit', 'k', 'hub', 't', 'resolved', 1, 1, 'recovered')`)
	logs := &syncBuffer{}
	newJobs(db, fake, slog.New(slog.NewTextHandler(logs, nil))).tick(t.Context())
	for _, table := range []string{"audit_events", "incidents"} {
		if got := count(t, db.Hostwatch.Reader, table); got != "1" {
			t.Error(table, got)
		}
	}
	if logs.String() != "" {
		t.Fatal(logs)
	}
}

func TestFR_METRIC_03_P2_01_V2_AClockCorrectedByMoreThanAnHourLosesNoHour(t *testing.T) {
	db, fake := openAt(t, t.TempDir()), testkit.NewClock()
	host := testkit.HostID(1)
	statements(t, db.Hostwatch.Writer, "INSERT INTO hosts (id, name, agent_secret_hash) VALUES ('"+host+"', 'h', printf('%064d', 1))")
	statements(t, db.Metrics.Writer, "INSERT INTO host_presence (host_id, last_seen_at) VALUES ('"+host+"', 1)")
	logs := &syncBuffer{}
	j := newJobs(db, fake, slog.New(slog.NewTextHandler(logs, nil)))
	fake.Advance(time.Hour + 90*time.Second)
	j.tick(t.Context())
	fake.Advance(testkit.Epoch.Add(-20 * time.Minute).Sub(fake.Now()))
	for fake.Now().Before(testkit.Epoch.Add(2*time.Hour + 3*time.Minute)) {
		now := fake.Now().Unix()
		statements(t, db.Metrics.Writer, fmt.Sprintf("INSERT INTO host_samples (host_id, ts, agent_ts) VALUES ('%s', %d, %d)", host, now-30, now-30))
		j.tick(t.Context())
		fake.Advance(time.Minute)
	}
	closed := testkit.Epoch.Add(2 * time.Hour).Unix()
	got := dump(t, db.Metrics.Reader, "SELECT sum(n) FROM host_rollups_1h")[0]
	want := dump(t, db.Metrics.Reader, fmt.Sprintf("SELECT count(*) FROM host_samples WHERE ts < %d", closed))[0]
	if got != want {
		t.Fatalf("the hours hold %s of %s samples", got, want)
	}
	if logs.String() != "" {
		t.Fatal(logs)
	}
}
