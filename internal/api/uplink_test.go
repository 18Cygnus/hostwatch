package api

import (
	"testing"
	"time"

	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func TestFR_HUB_07_ARY110_EveryRoleSeesSinceWhenTheHubHasHadNoInternetAndTheHistoryLines(t *testing.T) {
	w := newHubWorld(t)
	admin, viewer := w.people(t)
	w.exec(t, "UPDATE hub_settings SET created_at = ?, public_url = 'http://localhost'", w.clock.Now().Unix())
	since := w.clock.Now().Add(-time.Minute).UTC().Truncate(time.Second)
	save := func(o storemetrics.Outage) {
		t.Helper()
		if err := w.db.Metrics.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
			return storemetrics.SaveOutage(t.Context(), tx, o, since.Unix())
		}); err != nil {
			t.Fatal(err)
		}
	}
	read := func(as cred) any {
		t.Helper()
		return into[map[string]any](t, w.call(t, "/api/v1/hub/status", request{method: "GET", as: as}), 200)["offline_since"]
	}
	if got := read(admin); got != nil {
		t.Fatal("offline on a new hub", got)
	}
	save(storemetrics.Outage{Since: since.Unix(), Cut: since.Unix(), Times: 1})
	for _, as := range []cred{admin, viewer} {
		if got := read(as); got != since.Format(time.RFC3339) {
			t.Errorf("offline_since %v, want %s", got, since.Format(time.RFC3339))
		}
	}
	save(storemetrics.Outage{Since: since.Unix(), Back: since.Unix(), Times: 1})
	if got := read(admin); got != nil {
		t.Error("still offline once the internet is back", got)
	}
	if err := w.db.Metrics.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
		return storemetrics.HubEvent(t.Context(), tx, "hub_offline", "warn", "The hub lost its internet connection", since.Unix())
	}); err != nil {
		t.Fatal(err)
	}
	events := into[map[string]any](t, w.call(t, "/api/v1/events", request{method: "GET", as: viewer}), 200)["items"].([]any)
	if len(events) != 1 || events[0].(map[string]any)["kind"] != "hub_offline" || events[0].(map[string]any)["host"] != nil {
		t.Errorf("events %v", events)
	}
}
