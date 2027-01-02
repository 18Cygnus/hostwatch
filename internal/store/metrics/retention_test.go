package metrics_test

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func series(t testing.TB, db *sqlitex.DB, insert string, from, to, step int64, args ...any) {
	t.Helper()
	exec(t, db, "WITH RECURSIVE at(ts) AS (SELECT ?1 UNION ALL SELECT ts + ?2 FROM at WHERE ts + ?2 < ?3) "+insert+" FROM at",
		append([]any{from, step, to}, args...)...)
}

func prune(t testing.TB, db *sqlitex.DB, table metrics.Table, owner string, before int64) {
	t.Helper()
	if err := table.Prune(context.Background(), db.Metrics.Writer, owner, before); err != nil {
		t.Fatal(err)
	}
}

func one(t testing.TB, db *sqlitex.DB, query string) string {
	t.Helper()
	return table(t, db, query)[0]
}

func span(t testing.TB, db *sqlitex.DB, name, owner string) string {
	t.Helper()
	return one(t, db, fmt.Sprintf("SELECT printf('%%d %%d %%d', count(*), min(ts), max(ts)) FROM %s WHERE %s", name, owner))
}

const sampleRows = "INSERT INTO host_samples (host_id, ts, agent_ts) SELECT ?4, ts, ts"

func TestFR_METRIC_04_1_RowsPastTheRetentionGoAndOthersStay(t *testing.T) {
	db := open(t)
	for _, host := range []string{"hst_a", "hst_b"} {
		series(t, db, sampleRows, 0, 9000, 1, host)
		series(t, db, "INSERT INTO host_disks_1m (host_id, mount, ts, used_bytes, total_bytes) SELECT ?4, '/', ts, 1, 2", 0, 9000, 1, host)
		series(t, db, "INSERT INTO host_disks_1m (host_id, mount, ts, used_bytes, total_bytes) SELECT ?4, '/data', ts, 1, 2", 0, 9000, 1, host)
		series(t, db, "INSERT INTO host_rollups_1m (host_id, ts, n) SELECT ?4, ts, 1", 0, 9000, 1, host)
		series(t, db, "INSERT INTO host_rollups_1h (host_id, ts, n) SELECT ?4, ts, 1", 0, 9000, 1, host)
	}
	exec(t, db, "INSERT INTO metrics_meta (key, value) VALUES ('rollup_1m.watermark', 100000), ('rollup_1h.watermark', 100000)")
	for _, c := range []struct {
		table  metrics.Table
		name   string
		before int64
		left   string
	}{
		{metrics.Samples, "host_samples", 7230, "1800 7200 8999"},
		{metrics.DiskPoints, "host_disks_1m", 7230, "3540 7230 8999"},
		{metrics.MinuteRollups, "host_rollups_1m", 7300, "1800 7200 8999"},
		{metrics.HourRollups, "host_rollups_1h", 7300, "1700 7300 8999"},
	} {
		prune(t, db, c.table, "hst_a", c.before)
		if got := span(t, db, c.name, "host_id = 'hst_a'"); got != c.left {
			t.Fatal(c.name, got, "want", c.left)
		}
		want := "9000 0 8999"
		if c.table == metrics.DiskPoints {
			want = "18000 0 8999"
		}
		if got := span(t, db, c.name, "host_id = 'hst_b'"); got != want {
			t.Fatal(c.name, "other host", got)
		}
	}
}

func TestFR_METRIC_04_H3_04_NothingIsDeletedBeforeItIsRolledUp(t *testing.T) {
	db := open(t)
	cases := []struct {
		table      metrics.Table
		name, mark string
		insert     string
		kept       string
	}{
		{metrics.Samples, "host_samples", "rollup_1m.watermark", sampleRows, "2460 2460 4919"},
		{metrics.MinuteRollups, "host_rollups_1m", "rollup_1h.watermark", "INSERT INTO host_rollups_1m (host_id, ts, n) SELECT ?4, ts, 1", "2460 2460 4919"},
		{metrics.CheckResults, "check_results", "check_rollup_1h.watermark", "INSERT INTO check_results (check_id, ts, ok) SELECT ?4, ts, 1", "2460 2460 4919"},
	}
	for _, c := range cases {
		series(t, db, c.insert, 0, 4920, 1, "x")
		prune(t, db, c.table, "x", math.MaxInt32)
		if got := span(t, db, c.name, "true"); got != "4920 0 4919" {
			t.Fatal(c.name, "deleted without a watermark", got)
		}
		exec(t, db, "INSERT INTO metrics_meta (key, value) VALUES (?, 2460)", c.mark)
		prune(t, db, c.table, "x", math.MaxInt32)
		if got := span(t, db, c.name, "true"); got != c.kept {
			t.Fatal(c.name, got, "want", c.kept)
		}
	}
}

func TestFR_METRIC_04_EventsChecksAndSentNotificationsExpire(t *testing.T) {
	db := open(t)
	series(t, db, "INSERT INTO hub_events (ts, kind, host_id, text) SELECT ts, 'host_online', CASE WHEN ts % 2 = 0 THEN 'hst_a' END, ''", 0, 5000, 1)
	series(t, db, "INSERT INTO check_rollups_1h (check_id, ts, runs, ok_runs, fail_runs, slow_runs) SELECT 'chk_a', ts, 1, 1, 0, 0", 0, 5000, 1)
	for _, state := range []string{"pending", "held", "sent", "failed", "dropped"} {
		series(t, db, `INSERT INTO notification_outbox (kind, channel_id, payload_json, state, next_attempt_at, hold_until, created_at)
			SELECT 'firing', 'c', '{}', ?4, 0, 0, ts`, 0, 100, 10, state)
	}
	prune(t, db, metrics.Events, "", 4000)
	prune(t, db, metrics.CheckRollups, "chk_a", 4000)
	prune(t, db, metrics.Outbox, "", 50)
	if got := span(t, db, "hub_events", "true"); got != "1000 4000 4999" {
		t.Fatal(got)
	}
	if got := span(t, db, "check_rollups_1h", "true"); got != "1000 4000 4999" {
		t.Fatal(got)
	}
	got := table(t, db, "SELECT state, count(*), min(created_at) FROM notification_outbox GROUP BY state ORDER BY state")
	if !slices.Equal(got, []string{"dropped5 50", "failed5 50", "held10 0", "pending10 0", "sent5 50"}) {
		t.Fatalf("%q", got)
	}
}

func TestFR_HOST_07_2_H3_08_RowsOfOwnersThatAreGoneAreRemoved(t *testing.T) {
	db := open(t)
	for _, host := range []string{"hst_gone", "hst_live"} {
		series(t, db, sampleRows, 0, 3000, 1, host)
		series(t, db, "INSERT INTO host_disks_1m (host_id, mount, ts, used_bytes, total_bytes) SELECT ?4, '/', ts, 1, 2", 0, 3000, 1, host)
		series(t, db, "INSERT INTO host_rollups_1m (host_id, ts, n) SELECT ?4, ts, 1", 0, 100, 1, host)
		series(t, db, "INSERT INTO host_rollups_1h (host_id, ts, n) SELECT ?4, ts, 1", 0, 100, 1, host)
		series(t, db, "INSERT INTO hub_events (ts, kind, host_id, text) SELECT ts, 'host_online', ?4, ''", 0, 3000, 1, host)
		exec(t, db, "INSERT INTO host_presence (host_id, last_seen_at) VALUES (?, 1)", host)
	}
	for _, check := range []string{"chk_gone", "chk_live"} {
		series(t, db, "INSERT INTO check_results (check_id, ts, ok) SELECT ?4, ts, 1", 0, 3000, 1, check)
		series(t, db, "INSERT INTO check_rollups_1h (check_id, ts, runs, ok_runs, fail_runs, slow_runs) SELECT ?4, ts, 1, 1, 0, 0", 0, 100, 1, check)
		exec(t, db, "INSERT INTO check_state (check_id, state_since) VALUES (?, 1)", check)
	}
	ctx := context.Background()
	hosts, checks, err := metrics.Owners(ctx, db.Metrics.Reader)
	if err != nil || !slices.Equal(hosts, []string{"hst_gone", "hst_live"}) || !slices.Equal(checks, []string{"chk_gone", "chk_live"}) {
		t.Fatal(hosts, checks, err)
	}
	if err := metrics.Forget(ctx, db.Metrics.Writer, []string{"hst_gone"}, []string{"chk_gone"}); err != nil {
		t.Fatal(err)
	}
	hosts, checks, err = metrics.Owners(ctx, db.Metrics.Reader)
	if err != nil || !slices.Equal(hosts, []string{"hst_live"}) || !slices.Equal(checks, []string{"chk_live"}) {
		t.Fatal(hosts, checks, err)
	}
	for table, rows := range map[string]int{"host_samples": 3000, "host_disks_1m": 3000, "host_rollups_1m": 100, "host_rollups_1h": 100,
		"hub_events": 3000, "host_presence": 1, "check_results": 3000, "check_rollups_1h": 100, "check_state": 1} {
		if got := one(t, db, "SELECT count(*) FROM "+table); got != strconv.Itoa(rows) {
			t.Fatal(table, got)
		}
	}
}

func TestFR_CHECK_07_1_FR_CHECK_08_2_SixtyProbesMakeOneHourlyRowWithMaintenanceApart(t *testing.T) {
	db := open(t)
	exec(t, db, "INSERT INTO check_state (check_id, state_since) VALUES ('chk_a', 1), ('chk_b', 1)")
	write(t, db, func(tx *sqlitex.Tx) error {
		for i := range int64(60) {
			latency, ok, tls := any(100-i), 1, any(30+i)
			if i%10 == 0 {
				ok, tls = 0, nil
			}
			if _, err := tx.Exec("INSERT INTO check_results (check_id, ts, ok, slow, latency_ms, in_maintenance, tls_days_left) VALUES ('chk_a', ?, ?, ?, ?, ?, ?)",
				base+i*60, ok, i%2, latency, i/30, tls); err != nil {
				return err
			}
		}
		_, err := tx.Exec("INSERT INTO check_results (check_id, ts, ok) VALUES ('chk_b', ?, 0)", base+5)
		return err
	})
	roll := func() {
		if err := metrics.RollupChecks(context.Background(), db.Metrics.Writer, base+3720, base-7*86400); err != nil {
			t.Fatal(err)
		}
	}
	roll()
	roll()
	got := table(t, db, `SELECT check_id, ts - ?, runs, ok_runs, fail_runs, slow_runs, maint_runs, round(latency_avg_ms, 3),
		latency_min_ms, latency_max_ms, latency_p95_ms, tls_days_left_min FROM check_rollups_1h ORDER BY check_id`, base)
	want := []string{"chk_a0 60 27 3 30 30 70.5 41 100 97 31", "chk_b0 1 0 1 0 0 <nil> <nil> <nil> <nil> <nil>"}
	if !slices.Equal(got, want) {
		t.Fatalf("%q", got)
	}
}

func TestFR_METRIC_04_VacuumReturnsFreePages(t *testing.T) {
	db := open(t)
	series(t, db, "INSERT INTO hub_events (ts, kind, text) SELECT ts, 'host_online', printf('%.*c', 300, 'x')", 0, 20000, 1)
	prune(t, db, metrics.Events, "", math.MaxInt32)
	free := func() int {
		n, err := strconv.Atoi(one(t, db, "SELECT freelist_count FROM pragma_freelist_count"))
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := free()
	if err := metrics.Vacuum(context.Background(), db.Metrics.Writer); err != nil {
		t.Fatal(err)
	}
	if after := free(); before < 1500 || before-after != 1000 {
		t.Fatal(before, after)
	}
	if err := metrics.Optimize(context.Background(), db.Metrics.Writer); err != nil {
		t.Fatal(err)
	}
}

func TestFR_CHECK_07_08_AManualRunIsNotInTheHourlyRollup(t *testing.T) {
	db := open(t)
	exec(t, db, "INSERT INTO check_state (check_id, state_since) VALUES ('chk_a', 1), ('chk_b', 1)")
	write(t, db, func(tx *sqlitex.Tx) error {
		_, err := tx.Exec(`INSERT INTO check_results (check_id, ts, ok, latency_ms, tls_days_left, trigger) VALUES
			('chk_a', ?1, 1, 10, 30, 'scheduled'), ('chk_a', ?1 + 1, 0, 900, 2, 'manual'), ('chk_b', ?1, 0, 5, 1, 'manual')`, base)
		return err
	})
	if err := metrics.RollupChecks(context.Background(), db.Metrics.Writer, base+3720, base-7*86400); err != nil {
		t.Fatal(err)
	}
	got := table(t, db, `SELECT check_id, runs, ok_runs, fail_runs, latency_max_ms, tls_days_left_min FROM check_rollups_1h ORDER BY check_id`)
	if !slices.Equal(got, []string{"chk_a1 1 0 10 30"}) {
		t.Fatalf("%q", got)
	}
}

func TestFR_METRIC_04_ARY128_CompactingWaitsForACheckpointToEnd(t *testing.T) {
	db := open(t)
	compacted := make(chan error, 1)
	if err := db.Metrics.Writer.WithoutCheckpoints(func() error {
		go func() { compacted <- metrics.Vacuum(context.Background(), db.Metrics.Writer) }()
		select {
		case err := <-compacted:
			t.Error("compacted beside a checkpoint: ", err)
		case <-time.After(100 * time.Millisecond):
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := <-compacted; err != nil {
		t.Fatal(err)
	}
}
