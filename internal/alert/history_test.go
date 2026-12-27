package alert

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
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
	w.reopenClosed()
	id := w.column("SELECT id FROM incidents")[0]
	var i storeconfig.Incident
	if err := w.db.Hostwatch.Reader.Do(context.Background(), func(tx *sqlitex.Tx) (err error) {
		i, err = storeconfig.IncidentByID(context.Background(), tx, id)
		return err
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

func TestFR_ALERT_05_FR_HUB_07_ARY107_ACheckThatFailsOrRecoversIsOneLineOfHistory(t *testing.T) {
	oneGoroutine(t)
	says := func(w *world, c *simCheck, level, text string) {
		w.t.Helper()
		if err := w.db.Metrics.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
			return storemetrics.CheckEvent(context.Background(), tx, level, "", c.id, text, w.clock.Now().Unix())
		}); err != nil {
			w.t.Fatal(err)
		}
	}
	fails := func(w *world, c *simCheck, line string) {
		w.t.Helper()
		c.failing = true
		if line != "" {
			says(w, c, "crit", line)
		}
		w.wait(3 * time.Minute)
	}
	passes := func(w *world, c *simCheck, line string) {
		w.t.Helper()
		c.failing = false
		if line != "" {
			says(w, c, "ok", line)
		}
		w.wait(3 * time.Minute)
	}
	const down, back = "web is failing: no answer in time", "web recovered"
	for name, c := range map[string]struct {
		then func(*world, *simCheck)
		want []string
	}{
		"fails": {then: func(w *world, web *simCheck) { fails(w, web, down) }, want: []string{down + " +incident"}},
		"fails and recovers": {then: func(w *world, web *simCheck) { fails(w, web, down); passes(w, web, back) },
			want: []string{down + " +incident", back + " +incident"}},
		"another check spoke last": {then: func(w *world, web *simCheck) {
			says(w, web, "crit", down)
			says(w, w.check("db", ""), "ok", "db recovered")
			fails(w, web, "")
		}, want: []string{down + " +incident", "db recovered"}},
		"the failing line is gone": {then: func(w *world, web *simCheck) { fails(w, web, ""); passes(w, web, "") },
			want: []string{"web is failing +incident", "Resolved: web is failing +incident"}},
		"the rule comes on after the check failed and recovered": {then: func(w *world, web *simCheck) {
			says(w, web, "crit", down)
			says(w, web, "ok", back)
			fails(w, web, "")
		}, want: []string{down, back, "web is failing +incident"}},
		"slow before it is resolved": {then: func(w *world, web *simCheck) {
			fails(w, web, down)
			says(w, web, "warn", "web is slow")
			passes(w, web, "")
		},
			want: []string{down + " +incident", "web is slow", "Resolved: web is failing +incident"}},
		"closed by hand": {then: func(w *world, web *simCheck) { fails(w, web, down); w.resolveByHand() },
			want: []string{down + " +incident", "Resolved: web is failing +incident"}},
		"rule switched off and on while failing": {then: func(w *world, web *simCheck) {
			fails(w, web, down)
			w.enable("check_failing", false)
			w.enable("check_failing", true)
			w.wait(3 * time.Minute)
		}, want: []string{down + " +incident", "Resolved: web is failing +incident", "web is failing +incident"}},
		"two rules": {then: func(w *world, web *simCheck) {
			w.newRule("check_failing", "today", `{"fail_count":2,"recover_count":2}`, 0)
			fails(w, web, down)
			passes(w, web, back)
		}, want: []string{down + " +incident", back + " +incident"}},
		"two rules and no line from the check": {then: func(w *world, web *simCheck) {
			w.newRule("check_failing", "today", `{"fail_count":2,"recover_count":2}`, 0)
			fails(w, web, "")
		}, want: []string{"web is failing +incident", "web is failing +incident"}},
		"a certificate that runs out on a failing check": {then: func(w *world, web *simCheck) {
			w.enable("tls_expiring", true)
			w.exec("UPDATE checks SET type = 'http', target = 'https://example.test'")
			fails(w, web, down)
			w.certificateEnds(4 * 24 * time.Hour)
			w.wait(time.Minute)
		}, want: []string{down + " +incident", "web certificate"}},
	} {
		t.Run(strings.ReplaceAll(name, " ", "_"), func(t *testing.T) {
			w := newWorld(t)
			w.only("check_failing")
			web := w.check("web", "")
			web.runs = true
			w.wait(time.Minute)
			c.then(w, web)
			got := w.metricColumn("SELECT text || iif(incident_id IS NULL, '', ' +incident') FROM hub_events ORDER BY id")
			if !slices.EqualFunc(got, c.want, strings.HasPrefix) {
				t.Errorf("%q, want %q", got, c.want)
			}
		})
	}
}

func TestFR_ALERT_05_FR_HOST_07_TheEngineWritesOneClosingLineForADeletedDeadHost(t *testing.T) {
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
