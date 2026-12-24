package config

import (
	"context"
	"encoding/json/v2"
	"time"

	"github.com/18cygnus/hostwatch/internal/ids"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type Subject struct {
	Status, Severity string
	HostID, CheckID  *string
}

func Subjects(ctx context.Context, tx *sqlitex.Tx, incidentIDs []string) (map[string]Subject, error) {
	wanted, err := json.Marshal(incidentIDs)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id, status, severity, host_id, check_id FROM incidents
		WHERE id IN (SELECT value FROM json_each(?))`, string(wanted))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Subject{}
	for rows.Next() {
		var id string
		var s Subject
		if err := rows.Scan(&id, &s.Status, &s.Severity, &s.HostID, &s.CheckID); err != nil {
			return nil, err
		}
		out[id] = s
	}
	return out, rows.Err()
}

type Told struct{ IncidentID, ChannelID string }

func ToldOf(ctx context.Context, tx *sqlitex.Tx, incidentIDs []string) (map[Told]bool, error) {
	wanted, err := json.Marshal(incidentIDs)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT incident_id, channel_id FROM incident_events
		WHERE incident_id IN (SELECT value FROM json_each(?)) AND type IN ('notified', 'repeated') AND channel_id IS NOT NULL`, string(wanted))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[Told]bool{}
	for rows.Next() {
		var t Told
		if err := rows.Scan(&t.IncidentID, &t.ChannelID); err != nil {
			return nil, err
		}
		out[t] = true
	}
	return out, rows.Err()
}

type DeliveryEvent struct {
	IncidentID, ChannelID, Type, Text string
	At                                time.Time
}

func AddDeliveryEvent(ctx context.Context, tx *sqlitex.Tx, e DeliveryEvent) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO incident_events (id, incident_id, ts, type, text, hot, actor_label, channel_id)
		SELECT ?1, id, ?3, ?4, ?5, ?4 = 'notification_failed', 'system', (SELECT id FROM notification_channels WHERE id = ?6)
		FROM incidents WHERE id = ?2`, ids.New(ids.IncidentEvent, e.At), e.IncidentID, e.At.Unix(), e.Type, e.Text, e.ChannelID)
	return err
}

func CountNotification(ctx context.Context, tx *sqlitex.Tx, incidentID string, now int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE incidents SET notify_count = notify_count + 1, last_notified_at = ?2,
		next_repeat_at = (SELECT ?2 + remind_every_seconds FROM alert_rules
			WHERE id = incidents.rule_id AND remind_every_seconds > 0 AND incidents.status = 'open')
		WHERE id = ?1`, incidentID, now)
	return err
}

func RecordChannelDelivery(ctx context.Context, tx *sqlitex.Tx, channelID, failure string, now int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE notification_channels SET last_success_at = iif(?2 = '', ?3, last_success_at),
		last_error = nullif(?2, ''), last_error_at = iif(?2 = '', NULL, ?3) WHERE id = ?1`, channelID, failure, now)
	return err
}
