//go:build !race

package hub

import (
	"context"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

func TestFR_INC_09_L3_10_Timing_RemovingFiftyThousandIncidentsNeverHoldsUpAWrite(t *testing.T) {
	db := openAt(t, t.TempDir())
	statements(t, db.Hostwatch.Writer, `WITH RECURSIVE n(i) AS (VALUES (0) UNION ALL SELECT i + 1 FROM n WHERE i < 49999)
		INSERT INTO incidents (id, rule_name, rule_kind, urgency, severity, dedup_key, subject_type, title, status, opened_at, resolved_at, resolve_reason)
		SELECT printf('inc_%026d', i), 'r', 'k', 'wake', 'crit', printf('k%d', i), 'hub', 't', 'resolved', 1, 1, 'recovered' FROM n`,
		`INSERT INTO incident_events (id, incident_id, ts, type, text) SELECT printf('iev_%026d', rowid), id, 1, 'opened', 'o' FROM incidents`)
	purged := make(chan error, 1)
	total := clock.Stopwatch()
	go func() {
		purged <- storeconfig.PurgeIncidents(context.Background(), db.Hostwatch.Writer, testkit.Epoch.Unix(), 365)
	}()
	var worst time.Duration
	writes := 0
	for {
		select {
		case err := <-purged:
			t.Logf("50000 incidents removed in %v, %d other writes, the slowest waited %v", total(), writes, worst)
			if err != nil || count(t, db.Hostwatch.Reader, "incidents") != "0" || count(t, db.Hostwatch.Reader, "incident_events") != "0" {
				t.Fatal(err)
			}
			if writes < 50 || worst > 500*time.Millisecond {
				t.Error("other writes were held up")
			}
			return
		default:
		}
		sw := clock.Stopwatch()
		if err := db.Hostwatch.Writer.Do(t.Context(), func(*sqlitex.Tx) error { return nil }); err != nil {
			t.Fatal(err)
		}
		worst = max(worst, sw())
		writes++
		time.Sleep(time.Millisecond)
	}
}
