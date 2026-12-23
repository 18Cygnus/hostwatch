//go:build !race

package hub

import (
	"cmp"
	"context"
	"log/slog"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

const writerBudget = 100 * time.Millisecond

var probed int64

func longestWait(t *testing.T, db *sqlitex.DB, work func()) (worst time.Duration, probes int) {
	t.Helper()
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			case <-clock.After(time.Millisecond):
			}
			for _, w := range []*sqlitex.Writer{db.Metrics.Writer, db.Hostwatch.Writer} {
				sw := clock.Stopwatch()
				err := w.Do(context.Background(), func(tx *sqlitex.Tx) error {
					if w != db.Metrics.Writer {
						return nil
					}
					probed++
					_, err := tx.Exec("INSERT INTO host_samples (host_id, ts, agent_ts) VALUES ('probe', ?1, ?1)", probed)
					return err
				})
				worst, probes = max(worst, sw()), probes+1
				if err != nil {
					t.Error(err)
				}
			}
		}
	}()
	work()
	close(stop)
	<-done
	return worst, probes
}

func rows(t *testing.T, db *sqlitex.DB, from string) int {
	t.Helper()
	n, err := strconv.Atoi(count(t, db.Metrics.Reader, from))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestFR_METRIC_04_2_H3_03_P3_02_Timing_BackgroundJobsHoldTheWriterUnder100ms(t *testing.T) {
	dir, err := os.MkdirTemp(cmp.Or(os.Getenv("HW_TIMING_DIR"), "/dev/shm"), "hw-timing-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	db := openAt(t, dir)
	if err := testkit.Fill(t.Context(), db, testkit.Epoch, 30, testkit.FullRetention); err != nil {
		t.Fatal(err)
	}
	stopped := testkit.Epoch.Add(-48*time.Hour + 2*time.Minute).Unix()
	statements(t, db.Metrics.Writer,
		"UPDATE metrics_meta SET value = "+strconv.FormatInt(stopped, 10)+" WHERE key = 'rollup_1m.watermark'",
		"UPDATE metrics_meta SET value = "+strconv.FormatInt(stopped/3600*3600-3600, 10)+" WHERE key = 'rollup_1h.watermark'",
		"DELETE FROM host_rollups_1m WHERE ts > "+strconv.FormatInt(stopped, 10),
		"DELETE FROM host_rollups_1h WHERE ts > "+strconv.FormatInt(stopped/3600*3600-3600, 10))
	logs := &syncBuffer{}
	fake := clock.NewFake(testkit.Epoch.Add(3 * time.Hour))
	j := newJobs(db, fake, slog.New(slog.NewTextHandler(logs, nil)))
	worst, probes := longestWait(t, db, func() {
		sw := clock.Stopwatch()
		j.tick(t.Context())
		t.Log("catch-up of 48 hours took", sw())
	})
	t.Log("catch-up: longest wait for the writer", worst, "over", probes, "probes")
	if worst > writerBudget {
		t.Error("the writer was held for", worst)
	}
	if built := rows(t, db, "host_rollups_1m WHERE ts > "+strconv.FormatInt(stopped, 10)); built < 30*2800 {
		t.Error("minute buckets built", built)
	}

	statements(t, db.Hostwatch.Writer,
		"UPDATE hub_settings SET retention_samples_hours = 6, retention_disk_points_hours = 6, retention_rollup_1m_days = 1, retention_rollup_1h_days = 7")
	stored := func() int {
		return rows(t, db, "host_samples") + rows(t, db, "host_disks_1m") + rows(t, db, "host_rollups_1m") + rows(t, db, "host_rollups_1h")
	}
	before := stored()
	fake.Advance(day)
	worst, probes = longestWait(t, db, func() {
		sw := clock.Stopwatch()
		j.tick(t.Context())
		t.Log("bulk retention took", sw())
	})
	deleted := before - stored()
	t.Log("bulk retention: deleted", deleted, "rows, longest wait for the writer", worst, "over", probes, "probes")
	if worst > writerBudget {
		t.Error("the writer was held for", worst)
	}
	if deleted < 1_000_000 {
		t.Error("deleted only", deleted)
	}
	if logs.String() != "" {
		t.Fatal(logs)
	}
}
