//go:build !race

package api

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func TestNFR_06_C2_10_Timing_AHundredChecksWithNinetyDaysListUnder200ms(t *testing.T) {
	if os.Getenv("HW_TIMING") == "" {
		t.Skip("the limit holds only with the machine to itself: run this package alone with HW_TIMING=1")
	}
	w := newCheckWorld(t)
	w.clock.Advance(100 * day)
	w.signIn(t)
	now := w.clock.Now().Unix()
	hour := now / 3600 * 3600
	const numbers = "WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM n WHERE i + 1 < ?) "
	const id = "printf('chk_%026d', c.i)"
	if err := w.db.Hostwatch.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
		_, err := tx.Exec(numbers+"INSERT INTO checks (id, name, type, target) SELECT "+id+", 'check ' || c.i, 'tcp', '203.0.113.5:22' FROM n c", 100)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	series := func(name string) string {
		return "WITH RECURSIVE " + name + "(j) AS (SELECT 0 UNION ALL SELECT j + 1 FROM " + name + " WHERE j + 1 < ?) "
	}
	w.metrics(t, numbers+"INSERT INTO check_state (check_id, state, state_since, last_result_at) SELECT "+id+", 'ok', 1, 1 FROM n c", 100)
	w.metrics(t, series("h")+`, c(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM c WHERE i + 1 < 100)
		INSERT INTO check_rollups_1h (check_id, ts, runs, ok_runs, fail_runs, slow_runs, latency_avg_ms)
		SELECT printf('chk_%026d', c.i), ? - (j + 1) * 3600, 60, 59, 1, 0, 20 + abs(random() % 100) FROM c, h`, 90*24, hour)
	w.metrics(t, series("m")+`, c(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM c WHERE i + 1 < 100)
		INSERT INTO check_results (check_id, ts, ok, latency_ms) SELECT printf('chk_%026d', c.i), ? - j * 60, j % 90 > 0, 20 + abs(random() % 100) FROM c, m`,
		7*24*60, now)
	w.metrics(t, "INSERT INTO metrics_meta (key, value) VALUES ('check_rollup_1h.watermark', ?)", hour-3600)
	var bytes int64
	for _, name := range []string{"metrics.db", "metrics.db-wal"} {
		if info, err := os.Stat(filepath.Join(w.dbDir, name)); err == nil {
			bytes += info.Size()
		}
	}
	t.Log("metrics database and its WAL:", bytes>>20, "MiB")
	p95 := func(name, url string, calls int) {
		t.Helper()
		var took []time.Duration
		for range calls {
			sw := clock.Stopwatch()
			rec := w.do(request{method: "GET", url: url, as: w.viewer})
			took = append(took, sw())
			if rec.Code != 200 {
				t.Fatal(url, rec.Code, rec.Body)
			}
			w.clock.Advance(2 * time.Second)
		}
		slices.Sort(took)
		worst := took[len(took)*95/100]
		t.Log(name, "p95", worst, "median", took[len(took)/2], "of", len(took))
		if worst > 200*time.Millisecond && name[0] == 'l' {
			t.Error(name, "p95", worst)
		}
	}
	p95("list of 50", "/api/v1/checks", 40)
	p95("list of 100", "/api/v1/checks?limit=100", 40)
	p95("detail", "/api/v1/checks/chk_00000000000000000000000007", 40)
	p95("sparklines", "/api/v1/checks/sparklines", 20)
	p95("summary 24h", "/api/v1/checks/summary?range=24h", 10)
	p95("summary 7d", "/api/v1/checks/summary?range=7d", 10)
	p95("summary 90d", "/api/v1/checks/summary?range=90d", 10)
}
