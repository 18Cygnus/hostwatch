package api

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/ingest"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

func benchFleet(b *testing.B, hosts int) map[string]http.Handler {
	b.Helper()
	db, err := sqlitex.Open(b.Context(), sqlitex.Options{Dir: b.TempDir(), Readers: 2})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { db.Close() })
	clock := testkit.NewClock()
	exec := func(w *sqlitex.Writer, query string, args ...any) {
		if err := w.Do(b.Context(), func(tx *sqlitex.Tx) error {
			_, err := tx.Exec(query, args...)
			return err
		}); err != nil {
			b.Fatal(err)
		}
	}
	now := clock.Now().Unix()
	for i := range hosts {
		id := fmt.Sprintf("hst_%026d", i)
		exec(db.Hostwatch.Writer, "INSERT INTO hosts (id, name, agent_secret_hash) VALUES (?, ?, ?)", id, fmt.Sprintf("h%d", i), fmt.Sprintf("%064d", i))
		exec(db.Metrics.Writer, "INSERT INTO host_presence (host_id, first_seen_at, last_seen_at) VALUES (?1, ?2, ?2)", id, now)
		exec(db.Metrics.Writer, `WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM n WHERE i < 48 * 120 - 1)
			INSERT INTO host_samples (host_id, ts, agent_ts, cpu_pct) SELECT ?1, ?2 - i * 30, ?2 - i * 30, 1 FROM n`, id, now)
		exec(db.Metrics.Writer, `WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM n WHERE i < 72 * 60 - 1),
			m(mount) AS (VALUES ('/'), ('/var'))
			INSERT INTO host_disks_1m (host_id, mount, ts, used_bytes, total_bytes) SELECT ?1, mount, ?2 - ?2 % 60 - i * 60, 1, 100 FROM n, m`, id, now)
	}
	log := slog.New(slog.DiscardHandler)
	service, err := ingest.New(b.Context(), db, clock, log)
	if err != nil {
		b.Fatal(err)
	}
	clock.Advance(time.Second)
	return InventoryHandlers(db, service, nil, clock, log)
}

func BenchmarkA6_ListHosts(b *testing.B) {
	for _, c := range []struct{ hosts, limit int }{{30, 50}, {300, 200}} {
		b.Run(fmt.Sprintf("hosts=%d/limit=%d", c.hosts, c.limit), func(b *testing.B) {
			list := benchFleet(b, c.hosts)["listHosts"]
			b.ReportAllocs()
			for b.Loop() {
				rec := httptest.NewRecorder()
				list.ServeHTTP(rec, httptest.NewRequest("GET", fmt.Sprintf("/api/v1/hosts?limit=%d", c.limit), nil))
				if rec.Code != 200 {
					b.Fatal(rec.Code, rec.Body)
				}
			}
		})
	}
}
