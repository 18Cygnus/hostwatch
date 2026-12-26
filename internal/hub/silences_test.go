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

func TestFR_ALERT_08_TheRunningHubMutesAndSpeaksOnceAfterwardsOnlyIfStillFiring(t *testing.T) {
	o, logs := options(t)
	fake := clock.NewFake(testkit.Epoch)
	o.Clock, o.Timers = fake, fake
	seedToken(t, o.Config.DataDir)
	db := openAt(t, o.Config.DataDir)
	statements(t, db.Hostwatch.Writer, "UPDATE enrollment_tokens SET expires_at = expires_at + 1000000000",
		`UPDATE alert_rules SET for_seconds = 0, params_json = '{"metric":"disk","op":"gt","threshold":90,"clear":85,"recover_for_seconds":3600}'
			WHERE preset_key = 'disk_almost_full'`, "UPDATE alert_rules SET enabled = preset_key = 'disk_almost_full'")
	db.Close()
	var held *sqlitex.DB
	r := boot(t, o, func(ctx context.Context, db *sqlitex.DB, o Options) (http.Handler, error) {
		held = db
		return wireHTTP(ctx, db, o)
	})
	await(t, r.url+"/healthz", http.StatusOK)
	admin := setUp(t, r, logs, r.url)
	if created := send(t, r, "POST", "/api/v1/channels", `{"name":"nowhere","type":"ntfy","config":{"base_url":"http://ntfy.invalid"},"default_urgencies":["today"]}`, admin.header()); created.status != 201 {
		t.Fatal(created.raw)
	}
	status, enrolled := call(t, r.url+"/agent/v1/enroll", testToken, map[string]any{
		"protocol_version": 1, "agent_version": "0.1.0", "host": map[string]any{"hostname": "app", "cores": 1, "ram_total_bytes": 1},
	})
	if status != http.StatusCreated {
		t.Fatalf("%d %v", status, enrolled)
	}
	secret, sequence := enrolled["agent_secret"].(string), 0
	push := func(used int) {
		t.Helper()
		sequence++
		body := pushOf(fake.Now(), sequence)
		body["sent_at"] = fake.Now().UTC().Format(time.RFC3339)
		body["samples"] = []map[string]any{{"ts": fake.Now().UTC().Format(time.RFC3339), "disks": []map[string]any{{"mount": "/", "total_bytes": 100, "used_bytes": used}}}}
		if status, answer := call(t, r.url+"/agent/v1/push", secret, body); status != http.StatusOK {
			t.Fatalf("%d %v", status, answer)
		}
	}
	read := func(query string) []string { return dump(t, held.Hostwatch.Reader, query) }
	until := func(what, query string, used int, want ...string) {
		t.Helper()
		var got []string
		for range 200 {
			push(used)
			time.Sleep(20 * time.Millisecond)
			if got = read(query); slices.Equal(got, want) {
				return
			}
			fake.Advance(15 * time.Second)
		}
		t.Fatalf("%s: %q, want %q\n%s", what, got, want, logs)
	}
	until("an incident", "SELECT status FROM incidents WHERE rule_kind = 'metric_threshold'", 99, "open")
	incident := read("SELECT id FROM incidents")[0]
	mute := func() {
		t.Helper()
		if muted := send(t, r, "POST", "/api/v1/incidents/"+incident+"/mute", `{"duration_seconds":60}`, admin.header()); muted.status != 201 {
			t.Fatal(muted.raw)
		}
	}
	released := "SELECT count(*) FROM incident_events WHERE type = 'unmuted'"
	mute()
	until("the engine looked again while muted", released, 99, "0")
	for range 20 {
		fake.Advance(15 * time.Second)
		push(50)
		time.Sleep(20 * time.Millisecond)
	}
	if got := read(released); !slices.Equal(got, []string{"0"}) {
		t.Fatalf("a mute that ends while the value is back down says nothing yet: %s", fmt.Sprint(got))
	}
	until("released once the value is up again", released, 99, "1")
	until("the message", "SELECT count(*) > 0 FROM incident_events WHERE text LIKE 'Sending the mute ended message to nowhere failed%'", 99, "1")
	r.stop()
	if err := r.wait(t); err != nil {
		t.Fatal(err)
	}
}
