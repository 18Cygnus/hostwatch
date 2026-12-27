package alert

import (
	"context"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/alert/dispatch"
	"github.com/18cygnus/hostwatch/internal/ids"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type meanwhile struct{ then func() }

func (m *meanwhile) Load(ctx context.Context, tx *sqlitex.Tx, now time.Time, incidentIDs []string) (func(string, time.Time) bool, error) {
	covered, err := Silencer{}.Load(ctx, tx, now, incidentIDs)
	return func(id string, at time.Time) bool {
		if then := m.then; then != nil {
			m.then = nil
			then()
		}
		return covered(id, at)
	}, err
}

func TestFR_ALERT_08_ARY107_AnIncidentThatRecoversWhileItIsDecidedIsNotHeld(t *testing.T) {
	oneGoroutine(t)
	for name, unmutedAndMutedAgain := range map[string]bool{"first hold": false, "held again after the mute ended": true} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.only("host_offline")
			phone := ids.New(ids.Channel, w.clock.Now())
			w.exec("INSERT INTO notification_channels (id, name, type, enabled, key_id, config_enc) VALUES (?, 'phone', 'ntfy', 1, 'test', x'00')", phone)
			w.exec("INSERT INTO alert_rule_channels (rule_id, channel_id) SELECT id, ? FROM alert_rules", phone)
			h := w.host("a")
			h.up = true
			w.wait(5 * time.Minute)
			h.up = false
			w.wait(5 * time.Minute)
			w.exec("INSERT INTO silences (id, host_id, starts_at, ends_at, created_at) VALUES ('sil_00000000000000000000000001', ?1, ?2, ?2 + 600, ?2)",
				h.id, w.clock.Now().Unix())
			between := &meanwhile{}
			d := dispatch.New(w.db, w.clock, between, func() {}, func(string, any) {}, slog.New(slog.NewTextHandler(testLog{t}, nil)))
			id := w.column("SELECT id FROM incidents")[0]
			if unmutedAndMutedAgain {
				d.Dispatch(t.Context())
				w.metric(`INSERT INTO notification_outbox (kind, incident_id, channel_id, payload_json, state, next_attempt_at, held_since, created_at)
					SELECT 'mute_expired', ?1, ?2, '{}', 'sent', ?3, ?4, ?3`, id, phone, w.clock.Now().Unix(), w.column("SELECT held_since FROM incidents")[0])
			}
			const muting = "SELECT type FROM incident_events WHERE type IN ('muted', 'unmuted') AND incident_id = ? ORDER BY ts, type"
			before := w.column(muting, id)
			between.then = func() {
				w.admin(func(tx *sqlitex.Tx) ([]storeconfig.IncidentRef, error) {
					return storeconfig.CloseIncident(t.Context(), tx, id, w.closing("recovered", "recovered"))
				})
			}
			d.Dispatch(t.Context())
			w.wait(15 * time.Minute)
			d.Dispatch(t.Context())
			if between.then != nil || !slices.Equal(w.column(muting, id), before) {
				t.Error(before, "then", w.column(muting, id))
			}
			if got := w.column("SELECT coalesce(held_since, 'free') FROM incidents WHERE id = ?", id); got[0] != "free" {
				t.Error("a recovered incident is held since", got)
			}
		})
	}
}
