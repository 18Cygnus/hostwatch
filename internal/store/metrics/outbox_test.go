package metrics_test

import (
	"context"
	"testing"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func TestFR_ALERT_08_OneMuteExpiredRowPerIncidentChannelAndRelease(t *testing.T) {
	db := open(t)
	const insert = `INSERT INTO notification_outbox (kind, incident_id, channel_id, held_since, payload_json, next_attempt_at)
		VALUES (?, ?, ?, ?, '{}', 0)`
	for _, c := range []struct {
		name, kind string
		incident   any
		channel    string
		heldSince  any
		stored     bool
	}{
		{"first channel", "mute_expired", "inc_a", "chn_a", 100, true},
		{"second channel of the same incident", "mute_expired", "inc_a", "chn_b", 100, true},
		{"the same row again", "mute_expired", "inc_a", "chn_a", 100, false},
		{"a later release", "mute_expired", "inc_a", "chn_a", 200, true},
		{"another incident", "mute_expired", "inc_b", "chn_a", 100, true},
		{"mute_expired without held_since", "mute_expired", "inc_c", "chn_a", nil, false},
		{"mute_expired without an incident", "mute_expired", nil, "chn_a", 100, false},
		{"another kind with held_since", "firing", "inc_c", "chn_a", 100, false},
		{"another kind", "firing", "inc_a", "chn_a", nil, true},
		{"the same other kind again", "firing", "inc_a", "chn_a", nil, true},
		{"a digest has no incident", "digest", nil, "chn_a", nil, true},
	} {
		err := db.Metrics.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
			_, err := tx.Exec(insert, c.kind, c.incident, c.channel, c.heldSince)
			return err
		})
		if (err == nil) != c.stored {
			t.Error(c.name, "stored:", err == nil, err)
		}
	}
}
