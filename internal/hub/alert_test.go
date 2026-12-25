package hub

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

func TestFR_ALERT_04_L2_TheWiredHubJudgesAPushAtOnceAndTicksOnItsTimers(t *testing.T) {
	o, logs := options(t)
	fake := clock.NewFake(testkit.Epoch)
	o.Clock, o.Timers = fake, fake
	seedToken(t, o.Config.DataDir)
	db := openAt(t, o.Config.DataDir)
	statements(t, db.Hostwatch.Writer, "UPDATE enrollment_tokens SET expires_at = expires_at + 1000000000",
		`UPDATE alert_rules SET for_seconds = 0 WHERE preset_key = 'disk_almost_full'`,
		fmt.Sprintf("UPDATE backup_settings SET last_success_at = %d", testkit.Epoch.Unix()))
	db.Close()
	var held *sqlitex.DB
	r := boot(t, o, func(ctx context.Context, db *sqlitex.DB, o Options) (http.Handler, error) {
		held = db
		return wireHTTP(ctx, db, o)
	})
	await(t, r.url+"/healthz", http.StatusOK)
	status, enrolled := call(t, r.url+"/agent/v1/enroll", testToken, map[string]any{
		"protocol_version": 1, "agent_version": "0.1.0", "host": map[string]any{"hostname": "app", "cores": 1, "ram_total_bytes": 1},
	})
	if status != http.StatusCreated {
		t.Fatalf("%d %v", status, enrolled)
	}
	push := pushOf(fake.Now(), 1)
	push["sent_at"] = fake.Now().UTC().Format(time.RFC3339)
	push["samples"] = []map[string]any{{"ts": fake.Now().UTC().Format(time.RFC3339), "disks": []map[string]any{{"mount": "/", "total_bytes": 100, "used_bytes": 99}}}}
	if status, answer := call(t, r.url+"/agent/v1/push", enrolled["agent_secret"].(string), push); status != http.StatusOK || answer["accepted"] != 1.0 {
		t.Fatalf("%d %v\n%s", status, answer, logs)
	}
	incidents := func(want ...string) {
		t.Helper()
		var got []string
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			if got = dump(t, held.Hostwatch.Reader, "SELECT rule_kind FROM incidents ORDER BY 1"); slices.Equal(got, want) {
				return
			}
		}
		t.Fatalf("incidents %q, want %q\n%s", got, want, logs)
	}
	incidents("metric_threshold")
	statements(t, held.Hostwatch.Writer, "UPDATE backup_settings SET last_success_at = 1")
	for range 4 {
		fake.Advance(15 * time.Second)
		time.Sleep(50 * time.Millisecond)
	}
	incidents("backup_stale", "metric_threshold")
	r.stop()
	if err := r.wait(t); err != nil {
		t.Fatal(err)
	}
}
