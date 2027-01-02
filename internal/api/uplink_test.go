package api

import (
	"testing"
	"time"

	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/readmodel"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func TestFR_HUB_07_ARY110_EveryRoleSeesSinceWhenTheHubHasHadNoInternetAndTheHistoryLines(t *testing.T) {
	w := newHubWorld(t)
	admin, viewer := w.people(t)
	w.exec(t, "UPDATE hub_settings SET created_at = ?, public_url = 'http://localhost'", w.clock.Now().Unix())
	since := w.clock.Now().Add(-time.Minute).UTC().Truncate(time.Second)
	save := func(key string, o storemetrics.Outage) {
		t.Helper()
		if err := w.db.Metrics.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
			return storemetrics.SaveOutage(t.Context(), tx, key, o, since.Unix())
		}); err != nil {
			t.Fatal(err)
		}
	}
	field := func(as cred, name string) any {
		t.Helper()
		return into[map[string]any](t, w.call(t, "/api/v1/hub/status", request{method: "GET", as: as}), 200)[name]
	}
	read := func(as cred) any { return field(as, "offline_since") }
	if got := read(admin); got != nil {
		t.Fatal("offline on a new hub", got)
	}
	cut := storemetrics.Outage{Since: since.Unix(), Cut: since.Unix(), Times: 1}
	save(storemetrics.NamesOutage, cut)
	if got := field(viewer, "dns_failing_since"); got != since.Format(time.RFC3339) || read(viewer) != nil {
		t.Errorf("dns_failing_since %v, offline_since %v", got, read(viewer))
	}
	save(storemetrics.LineOutage, cut)
	if got := field(viewer, "dns_failing_since"); got != nil {
		t.Error("without internet the DNS is not the news", got)
	}
	for _, as := range []cred{admin, viewer} {
		if got := read(as); got != since.Format(time.RFC3339) {
			t.Errorf("offline_since %v, want %s", got, since.Format(time.RFC3339))
		}
	}
	save(storemetrics.LineOutage, storemetrics.Outage{Since: since.Unix(), Back: since.Unix(), Times: 1})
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

func TestFR_HOST_05_ARY110_V5_AServerOutsideIsNotDownForItsSilenceWhileTheHubHasNoInternet(t *testing.T) {
	for _, address := range []struct {
		ip     string
		judged bool
	}{{"198.51.100.7", false}, {"100.64.0.7", false}, {"10.0.0.7", true}} {
		t.Run(address.ip, func(t *testing.T) {
			f := newFleet(t)
			host := f.enroll(t, f.invite(t, ""), "app")
			if err := f.push(t, host.HostID); err != nil {
				t.Fatal(err)
			}
			write := func(query string, args ...any) {
				t.Helper()
				if err := f.db.Metrics.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
					_, err := tx.Exec(query, args...)
					return err
				}); err != nil {
					t.Fatal(err)
				}
			}
			write("UPDATE host_presence SET last_remote_ip = ?", address.ip)
			f.clock.Advance(time.Hour)
			cut := f.clock.Now().Add(-50 * time.Minute)
			status := func(step string, want readmodel.Status, reason string) {
				t.Helper()
				got := f.host(t, host.HostID)
				have := ""
				if got.StatusReason != nil {
					have = *got.StatusReason
				}
				if got.Status != want || have != reason || got.Presence.State != readmodel.Offline {
					t.Errorf("%s: %s %q %s, want %s %q", step, got.Status, have, got.Presence.State, want, reason)
				}
			}
			silent := "No heartbeat since " + f.clock.Now().Add(-time.Hour).Format("15:04")
			status("with internet", readmodel.StatusCrit, silent)
			if err := f.db.Metrics.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
				return storemetrics.SaveOutage(t.Context(), tx, storemetrics.LineOutage, storemetrics.Outage{Since: cut.Unix(), Cut: cut.Unix(), Times: 1}, cut.Unix())
			}); err != nil {
				t.Fatal(err)
			}
			if address.judged {
				status("a server at home", readmodel.StatusCrit, silent)
				return
			}
			status("without internet", readmodel.StatusPending, "Not judged since "+cut.Format("15:04"))
			f.incident(t, "1", host.HostID, "wake", "open", "app stopped reporting")
			status("with an alert from before", readmodel.StatusCrit, "app stopped reporting")
		})
	}
}
