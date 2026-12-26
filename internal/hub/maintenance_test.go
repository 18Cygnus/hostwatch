package hub

import (
	"context"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

func TestFR_CHECK_08_FR_ALERT_09_TheRunningHubMarksProbesInsideAWindow(t *testing.T) {
	o, logs := options(t)
	fake := clock.NewFake(testkit.Epoch)
	o.Clock, o.Timers = fake, fake
	var held *sqlitex.DB
	r := boot(t, o, func(ctx context.Context, db *sqlitex.DB, o Options) (http.Handler, error) {
		held = db
		return wireHTTP(ctx, db, o)
	})
	await(t, r.url+"/healthz", http.StatusOK)
	admin := setUp(t, r, logs, r.url)
	if allowed := send(t, r, "PATCH", "/api/v1/hub/settings", `{"allow_private_targets":true}`, admin.header()); allowed.status != 200 {
		t.Fatal(allowed.raw)
	}
	if made := send(t, r, "POST", "/api/v1/maintenance-windows", `{"name":"a","kind":"once","starts_at":"2027-01-01T00:00:01Z","ends_at":"2027-01-01T01:00:00Z","affects":{"rules":"*","hosts":"*"}}`, admin.header()); made.status != 201 {
		t.Fatal(made.raw)
	}
	fake.Advance(2 * time.Second)
	if made := send(t, r, "POST", "/api/v1/checks", `{"name":"near","type":"tcp","target":"10.0.0.5:80","interval_seconds":30,"timeout_seconds":2,"retries":0}`, admin.header()); made.status != 201 {
		t.Fatal(made.raw)
	}
	if refused := send(t, r, "PATCH", "/api/v1/hub/settings", `{"allow_private_targets":false}`, admin.header()); refused.status != 200 {
		t.Fatal(refused.raw)
	}
	var got []string
	for range 100 {
		fake.Advance(5 * time.Second)
		time.Sleep(50 * time.Millisecond)
		if got = dump(t, held.Metrics.Reader, "SELECT in_maintenance FROM check_results LIMIT 1"); len(got) > 0 {
			break
		}
	}
	if !slices.Equal(got, []string{"1"}) {
		t.Fatal(got, logs)
	}
	r.stop()
	if err := r.wait(t); err != nil {
		t.Fatal(err)
	}
}
