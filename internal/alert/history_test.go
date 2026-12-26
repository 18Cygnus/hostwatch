package alert

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func (w *world) resolveByHand() {
	id := w.column("SELECT id FROM incidents")[0]
	w.admin(func(tx *sqlitex.Tx) ([]storeconfig.IncidentRef, error) {
		return storeconfig.CloseIncident(context.Background(), tx, id, w.closing("manual", "resolved"))
	})
	w.exec("UPDATE incidents SET manual_latch = 1 WHERE id = ?", id)
}

func (w *world) reopenByHand() {
	id := w.column("SELECT id FROM incidents")[0]
	var i storeconfig.Incident
	if err := w.db.Hostwatch.Writer.Do(context.Background(), func(tx *sqlitex.Tx) (err error) {
		if i, err = storeconfig.IncidentByID(context.Background(), tx, id); err != nil {
			return err
		}
		return storeconfig.ReopenIncident(context.Background(), tx, i, w.clock.Now())
	}); err != nil {
		w.t.Fatal(err)
	}
	w.engine.Reopened(context.Background(), i.IncidentRef)
}

func TestFR_ALERT_05_FR_HUB_07_AHostThatDiesOrReturnsIsOneLineOfHistory(t *testing.T) {
	oneGoroutine(t)
	mute := func(w *world) {
		w.exec("INSERT INTO silences (id, host_id, starts_at, ends_at, created_at) VALUES ('sil_00000000000000000000000001', ?1, ?2, ?2 + 7200, ?2)",
			w.host("a").id, w.clock.Now().Unix())
	}
	maintain := func(w *world) {
		w.exec(`INSERT INTO maintenance_windows (id, name, kind, starts_at, ends_at, affects_json, created_at, updated_at)
			VALUES ('mnt_00000000000000000000000001', 'patching', 'once', ?1, ?1 + 7200, '{"rules":"*","hosts":"*"}', ?1, ?1)`, w.clock.Now().Unix())
	}
	off := func(w *world) { w.enable("host_offline", false) }
	for name, c := range map[string]struct {
		before, during func(*world)
		down, returned string
	}{
		"nothing in the way":      {down: "host_offline", returned: "host_offline host_online"},
		"muted":                   {before: mute, down: "host_offline", returned: "host_offline host_online"},
		"in a maintenance window": {before: maintain, down: "host_offline", returned: "host_offline host_online"},
		"a rule that only logs": {before: func(w *world) { w.exec("UPDATE alert_rules SET urgency = 'log'") },
			down: "host_offline", returned: "host_offline host_online"},
		"rule switched off while down": {during: off, down: "host_offline incident_resolved", returned: "host_offline incident_resolved"},
		"rule switched off and on while down": {during: func(w *world) { off(w); w.enable("host_offline", true); w.wait(5 * time.Minute) },
			down: "host_offline incident_resolved host_offline", returned: "host_offline incident_resolved host_offline host_online"},
		"rule deleted while down": {during: func(w *world) {
			id := w.rule("host_offline")
			w.admin(func(tx *sqlitex.Tx) ([]storeconfig.IncidentRef, error) {
				closed, err := storeconfig.CloseRuleIncidents(context.Background(), tx, id, w.closing("rule_deleted", "resolved"))
				if err != nil {
					return nil, err
				}
				_, err = tx.Exec("DELETE FROM alert_rules WHERE id = ?", id)
				return closed, err
			})
		}, down: "host_offline incident_resolved", returned: "host_offline incident_resolved"},
		"rule told to ignore missing data while down": {during: func(w *world) {
			w.exec("UPDATE alert_rules SET ignore_no_data = 1")
			w.wait(time.Minute)
		}, down: "host_offline incident_resolved", returned: "host_offline incident_resolved"},
		"host paused while down": {during: func(w *world) { w.pause("a") },
			down: "host_offline incident_resolved", returned: "host_offline incident_resolved"},
		"marked resolved while down": {during: (*world).resolveByHand,
			down: "host_offline incident_resolved", returned: "host_offline incident_resolved"},
		"reopened while down": {during: func(w *world) { w.resolveByHand(); w.reopenByHand() },
			down: "host_offline incident_resolved incident_opened", returned: "host_offline incident_resolved incident_opened host_online"},
		"two rules for the same host": {before: func(w *world) { w.newRule("host_offline", "today", `{"recover_samples":2}`, 180) },
			down: "host_offline host_offline", returned: "host_offline host_offline host_online host_online"},
		"rule already off":    {before: off},
		"host already paused": {before: func(w *world) { w.pause("a") }},
	} {
		t.Run(strings.ReplaceAll(name, " ", "_"), func(t *testing.T) {
			w := newWorld(t)
			w.only("host_offline")
			h := w.host("a")
			h.up = true
			w.wait(5 * time.Minute)
			want := func(when, kinds string) {
				t.Helper()
				if got := w.metricColumn("SELECT kind FROM hub_events ORDER BY id"); !slices.Equal(got, strings.Fields(kinds)) {
					t.Errorf("%s: %q, want %q", when, got, kinds)
				}
			}
			if c.before != nil {
				c.before(w)
			}
			h.up = false
			w.wait(5 * time.Minute)
			if c.during != nil {
				c.during(w)
			}
			want("down", c.down)
			h.up, h.due = true, w.clock.Elapsed()
			w.wait(5 * time.Minute)
			want("returned", c.returned)
		})
	}
}

func TestFR_ALERT_05_FR_HOST_07_DeletingADeadHostLeavesItsClosingLine(t *testing.T) {
	oneGoroutine(t)
	w := newWorld(t)
	w.only("host_offline")
	h := w.host("a")
	h.up = true
	w.wait(5 * time.Minute)
	h.up = false
	w.wait(5 * time.Minute)
	w.deleteHost("a")
	if got := w.metricColumn("SELECT kind FROM hub_events ORDER BY id"); !slices.Equal(got, []string{"host_offline", "incident_resolved"}) {
		t.Error(got)
	}
}
