package hub

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

func TestFR_METRIC_08_L8_TheWiredHubForecastsInTheBackgroundAndShowsIt(t *testing.T) {
	o, logs := options(t)
	fake := clock.NewFake(testkit.Epoch)
	o.Clock, o.Timers = fake, fake
	seedToken(t, o.Config.DataDir)
	db := openAt(t, o.Config.DataDir)
	statements(t, db.Hostwatch.Writer, "UPDATE enrollment_tokens SET expires_at = expires_at + 1000000000",
		`UPDATE alert_rules SET for_seconds = 0 WHERE preset_key = 'disk_will_fill'`)
	db.Close()
	var held *sqlitex.DB
	r := boot(t, o, func(ctx context.Context, db *sqlitex.DB, o Options) (http.Handler, error) {
		held = db
		return wireHTTP(ctx, db, o)
	})
	await(t, r.url+"/healthz", http.StatusOK)
	admin := setUp(t, r, logs, r.url)
	stream := openStream(t, r, admin, "")
	stream.until(t, "event: hello", time.Second)
	status, enrolled := call(t, r.url+"/agent/v1/enroll", testToken, map[string]any{
		"protocol_version": 1, "agent_version": "0.1.0", "host": map[string]any{"hostname": "app", "cores": 1, "ram_total_bytes": 1},
	})
	if status != http.StatusCreated {
		t.Fatalf("%d %v", status, enrolled)
	}
	now := testkit.Epoch.Unix()
	statements(t, held.Metrics.Writer, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 360)
		INSERT INTO host_disks_1m (host_id, mount, ts, used_bytes, total_bytes)
		SELECT '`+enrolled["host_id"].(string)+`', '/', `+strconv.FormatInt(now, 10)+` - i * 60, 8000 - i * 10, 10000 FROM n`)
	beat := func() {
		t.Helper()
		push := pushOf(fake.Now(), 1)
		push["sent_at"] = fake.Now().UTC().Format(time.RFC3339)
		push["samples"] = []map[string]any{{"ts": fake.Now().UTC().Format(time.RFC3339), "disks": []map[string]any{{"mount": "/", "total_bytes": 10000, "used_bytes": 8000}}}}
		if status, answer := call(t, r.url+"/agent/v1/push", enrolled["agent_secret"].(string), push); status != http.StatusOK {
			t.Fatalf("%d %v\n%s", status, answer, logs)
		}
		fake.Advance(15 * time.Second)
		time.Sleep(50 * time.Millisecond)
	}
	for end := time.Now().Add(20 * time.Second); len(dump(t, held.Hostwatch.Reader, "SELECT id FROM incidents WHERE rule_kind = 'disk_forecast'")) != 1; beat() {
		if time.Now().After(end) {
			t.Fatalf("no incident from the forecast\n%s", logs)
		}
	}
	got := send(t, r, "GET", "/api/v1/hosts", "", admin.header())
	if got.status != 200 || !strings.Contains(got.raw, `"full_in_seconds":`) || strings.Contains(got.raw, `"full_in_seconds":null`) {
		t.Fatal(got.status, got.raw)
	}
	for end := time.Now().Add(20 * time.Second); ; beat() {
		for len(stream.lines) > 0 {
			if line := <-stream.lines; strings.Contains(line, `"full_in_seconds":`) && !strings.Contains(line, `"full_in_seconds":null`) {
				r.stop()
				if err := r.wait(t); err != nil {
					t.Fatal(err)
				}
				return
			}
		}
		if time.Now().After(end) {
			t.Fatal("the stream never said when the disk is full")
		}
	}
}
