//go:build !race

package api

import (
	"encoding/json/v2"
	"slices"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
)

func TestFR_INC_07_L3_06_Timing_APageOfTenThousandIncidentsTakesUnder50ms(t *testing.T) {
	w := newWatched(t)
	w.exec(t, `WITH RECURSIVE n(i) AS (VALUES (0) UNION ALL SELECT i + 1 FROM n WHERE i < 9999)
		INSERT INTO incidents (id, rule_name, rule_kind, urgency, severity, dedup_key, subject_type, title, status, opened_at, resolved_at, resolve_reason)
		SELECT printf('inc_%026d', i), 'r', 'k', 'wake', 'crit', printf('k%d', i), 'hub', printf('incident %d', i), 'resolved', i, i, 'recovered' FROM n`)
	w.exec(t, `INSERT INTO incident_events (id, incident_id, ts, type, text) SELECT printf('iev_%026d', opened_at), id, 1, 'held_back', 'h' FROM incidents`)
	var took []time.Duration
	for _, filter := range []string{"limit=200", "status=resolved&limit=200", "severity=crit&q=incident&limit=50"} {
		url, seen := "/api/v1/incidents?"+filter, 0
		for range 60 {
			w.clock.Advance(2 * time.Second)
			sw := clock.Stopwatch()
			rec := w.do(request{method: "GET", url: url, as: w.viewer})
			took = append(took, sw())
			var page incidentPage
			if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || rec.Code != 200 {
				t.Fatal(rec.Code, rec.Body)
			}
			seen += len(page.Items)
			if page.NextCursor == nil {
				break
			}
			url = "/api/v1/incidents?" + filter + "&cursor=" + *page.NextCursor
		}
		if seen < 3000 {
			t.Fatal(filter, seen)
		}
	}
	slices.Sort(took)
	p95 := took[len(took)*95/100]
	t.Logf("pages=%d median=%v p95=%v max=%v", len(took), took[len(took)/2], p95, took[len(took)-1])
	if p95 > 50*time.Millisecond {
		t.Error("a page took", p95)
	}
}
