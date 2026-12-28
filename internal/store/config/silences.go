package config

import (
	"context"
	"encoding/json/v2"
	"time"

	"github.com/18cygnus/hostwatch/internal/ids"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type Silence struct {
	ID, RuleID, HostID, IncidentID, CreatedBy string
	Reason                                    *string
	StartsAt, EndsAt                          int64
}

func InsertSilence(ctx context.Context, tx *sqlitex.Tx, s Silence) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO silences (id, rule_id, host_id, incident_id, starts_at, ends_at, reason, created_by, created_at)
		VALUES (?1, nullif(?2, ''), nullif(?3, ''), nullif(?4, ''), ?5, ?6, ?7, nullif(?8, ''), ?5)`,
		s.ID, s.RuleID, s.HostID, s.IncidentID, s.StartsAt, s.EndsAt, s.Reason, s.CreatedBy)
	return err
}

const running = "ended_at IS NULL AND ends_at > ?2"

func EndSilence(ctx context.Context, tx *sqlitex.Tx, id string, now int64) (bool, error) {
	var live bool
	if err := tx.QueryRowContext(ctx, "SELECT "+running+" FROM silences WHERE id = ?1", id, now).Scan(&live); err != nil || !live {
		return false, missing(err)
	}
	_, err := tx.ExecContext(ctx, "UPDATE silences SET ended_at = ?2 WHERE id = ?1", id, now)
	return true, err
}

func UnmuteRule(ctx context.Context, tx *sqlitex.Tx, ruleID string, now int64) (int64, error) {
	return affected(tx.ExecContext(ctx, `UPDATE silences SET ended_at = ?2
		WHERE rule_id = ?1 AND host_id IS NULL AND incident_id IS NULL AND `+running, ruleID, now))
}

type Span struct {
	IncidentID  string
	From, Until int64
}

func SilencedSpans(ctx context.Context, tx *sqlitex.Tx, since, now int64, incidentIDs []string) ([]Span, error) {
	wanted, err := json.Marshal(incidentIDs)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT i.id, s.starts_at, iif(s.ended_at IS NULL, s.ends_at, min(s.ends_at, s.ended_at, ?2))
		FROM json_each(?3) j CROSS JOIN incidents i ON i.id = j.value CROSS JOIN silences s
		WHERE s.ends_at > ?1 AND i.id = coalesce(s.incident_id, i.id) AND i.rule_id IS coalesce(s.rule_id, i.rule_id)
			AND i.host_id IS coalesce(s.host_id, i.host_id)`, since, now, string(wanted))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Span
	for rows.Next() {
		var s Span
		if err := rows.Scan(&s.IncidentID, &s.From, &s.Until); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func OpenIncidentIDs(ctx context.Context, tx *sqlitex.Tx) ([]string, error) {
	return column(ctx, tx, "SELECT id FROM incidents WHERE status <> 'resolved'")
}

func HoldIncident(ctx context.Context, tx *sqlitex.Tx, id string, at time.Time, seenResolved, asked bool) error {
	rows, err := tx.QueryContext(ctx, `UPDATE incidents AS i SET held_since = max(?2, coalesce((SELECT max(ts) + 1 FROM incident_events
			WHERE incident_id = ?1 AND type = 'muted'), 0))
		WHERE id = ?1 AND held_since IS NULL AND urgency <> 'log' AND (status <> 'resolved' OR ?3 AND (resolve_reason = 'recovered' OR `+closedForGoneDisk+`))
		RETURNING held_since`, id, at.Unix(), seenResolved)
	if err != nil {
		return err
	}
	defer rows.Close()
	if !rows.Next() {
		return rows.Err()
	}
	var held int64
	if err := rows.Scan(&held); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO incident_events (id, incident_id, ts, type, text, actor_label)
		SELECT ?1, id, ?3, 'muted', 'Notifications muted', 'system' FROM incidents WHERE id = ?2 AND (?4 OR status = 'open'
			OR 'muted' IS NOT (SELECT type FROM incident_events WHERE incident_id = ?2 AND type IN ('muted', 'unmuted') ORDER BY rowid DESC LIMIT 1))`,
		ids.New(ids.IncidentEvent, at), id, held, asked)
	return err
}

func ReleaseIncident(ctx context.Context, tx *sqlitex.Tx, id string, held int64, at time.Time) (bool, error) {
	released, err := changedOne(tx.ExecContext(ctx, `UPDATE incidents SET held_since = NULL, next_repeat_at = iif(status = 'open',
			(SELECT ?3 + max(remind_every_seconds, ?4) FROM alert_rules WHERE id = incidents.rule_id AND remind_every_seconds > 0), NULL)
		WHERE id = ?1 AND held_since = ?2`, id, held, at.Unix(), MinRemindSeconds))
	if err != nil || !released {
		return false, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO incident_events (id, incident_id, ts, type, text, actor_label)
		SELECT ?1, id, ?3, 'unmuted', 'Mute ended', 'system' FROM incidents WHERE id = ?2 AND status <> 'ack'`,
		ids.New(ids.IncidentEvent, at), id, at.Unix())
	return true, err
}
