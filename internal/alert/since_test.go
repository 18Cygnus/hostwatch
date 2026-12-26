package alert

import (
	"strconv"
	"testing"
	"time"
)

func TestFR_INC_01_AnOfflineIncidentKeepsWhenTheHostWasLastHeard(t *testing.T) {
	w := newWorld(t)
	w.only("host_offline")
	h := w.host("a")
	h.up = true
	w.wait(5 * time.Minute)
	h.up = false
	heard := w.column("SELECT last_seen_at FROM metrics.host_presence")[0]
	w.wait(10 * time.Minute)
	w.want("SELECT meta_json ->> 'since' FROM incident_events WHERE type = 'opened'", heard)
	h.up, h.due = true, w.clock.Elapsed()
	w.wait(5 * time.Minute)
	w.want("SELECT text FROM incident_events WHERE type = 'recovered'", "Recovered after 10m 30s")
}

func TestFR_INC_01_ACheckIncidentKeepsWhenTheFailuresStartedUnlessTheCheckWasChangedSince(t *testing.T) {
	for name, changed := range map[string]bool{"untouched": false, "changed or resumed since": true} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.only("check_failing")
			c := w.check("shop", "")
			w.wait(5 * time.Minute)
			started, kept := w.clock.Now().Unix(), "{}"
			updated := started
			if changed {
				updated++
			} else {
				kept = `{"since":` + strconv.FormatInt(started, 10) + `}`
			}
			w.exec("UPDATE checks SET updated_at = ?", updated)
			w.metric(`INSERT INTO check_state (check_id, state, state_since, consecutive_failures, last_result_at) VALUES (?1, 'crit', ?2, 3, ?2 + 1)
				ON CONFLICT (check_id) DO UPDATE SET state = 'crit', state_since = ?2, consecutive_failures = 3, last_result_at = ?2 + 1`, c.id, started)
			w.wait(time.Minute)
			w.want("SELECT meta_json FROM incident_events WHERE type = 'opened'", kept)
		})
	}
}

func TestFR_INC_01_AMetricIncidentHasNoStartToKeep(t *testing.T) {
	w := newWorld(t)
	w.only("disk_almost_full")
	h := w.host("a")
	h.up, h.disk = true, 99
	w.wait(10 * time.Minute)
	w.want("SELECT meta_json FROM incident_events WHERE type = 'opened'", "{}")
}

func TestFR_INC_01_AReopenedIncidentIsTimedFromWhenItWasReopened(t *testing.T) {
	w := newWorld(t)
	w.only("host_offline")
	h := w.host("a")
	h.up = true
	w.wait(5 * time.Minute)
	h.up = false
	w.wait(10 * time.Minute)
	w.resolve("host_offline", "a")
	w.wait(time.Minute)
	w.reopen("host_offline", "a")
	w.exec("UPDATE incidents SET reopened_count = 1")
	w.exec("INSERT INTO incident_events (id, incident_id, ts, type, text) SELECT 'iev_' || substr(id, 5), id, ?, 'reopened', 'Reopened' FROM incidents", w.clock.Now().Unix())
	w.wait(2 * time.Minute)
	h.up, h.due = true, w.clock.Elapsed()
	w.wait(5 * time.Minute)
	w.want("SELECT text FROM incident_events WHERE type = 'recovered'", "Recovered. The alert was open for 2m 16s")
}

func TestFR_INC_01_AStartInTheFutureIsNotKept(t *testing.T) {
	w := newWorld(t)
	w.only("host_offline")
	h := w.host("a")
	h.up = true
	w.wait(5 * time.Minute)
	h.up = false
	w.metric("UPDATE host_presence SET last_seen_at = ?", w.clock.Now().Add(time.Hour).Unix())
	w.wait(10 * time.Minute)
	w.want("SELECT meta_json FROM incident_events WHERE type = 'opened'", "{}")
}

func TestFR_BACKUP_11_FR_INC_01_AServerARestoredHubNeverHeardHasNoStart(t *testing.T) {
	w := newWorld(t)
	w.only("host_offline")
	w.host("a")
	w.exec("UPDATE hosts SET created_at = created_at - 1000")
	w.exec("UPDATE hub_settings SET restored_at = ?, restore_grace_seconds = 60", w.clock.Now().Unix())
	w.restart()
	w.wait(20 * time.Minute)
	w.want("SELECT meta_json FROM incident_events WHERE type = 'opened'", "{}")
}
