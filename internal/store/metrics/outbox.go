package metrics

import (
	"context"
	"encoding/json/v2"
	"time"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const Hostless = "hub"

type Notice struct {
	Kind, IncidentID, ChannelID, GroupKey string
	Payload                               []byte
	HeldSince                             int64
	Created, NotBefore, HoldUntil         time.Time
}

func Enqueue(ctx context.Context, tx *sqlitex.Tx, n Notice) error {
	var hold any
	if !n.HoldUntil.IsZero() {
		hold = n.HoldUntil.Unix()
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO notification_outbox (kind, incident_id, channel_id, group_key, payload_json, state,
			next_attempt_at, hold_until, held_since, created_at)
		VALUES (?1, nullif(?2, ''), ?3, nullif(?4, ''), ?5, iif(?7 IS NULL, 'pending', 'held'), ?6, ?7, nullif(?8, 0), ?9)
		ON CONFLICT DO NOTHING`, n.Kind, n.IncidentID, n.ChannelID, n.GroupKey, string(n.Payload), n.NotBefore.Unix(), hold, n.HeldSince,
		n.Created.Unix())
	return err
}

type Queued struct {
	ID                                    int64
	Kind, IncidentID, ChannelID, GroupKey string
	Held, Digest                          bool
	Attempts, Wakes                       int
	NextAttemptAt, CreatedAt, HeldSince   int64
}

func Waiting(ctx context.Context, tx *sqlitex.Tx) ([]Queued, error) {
	const columns = "SELECT id, kind, coalesce(incident_id, ''), channel_id, coalesce(group_key, ''), state = 'held', attempts, next_attempt_at, created_at, kind <> 'resolved' AND coalesce(payload_json ->> 'urgency' = 'wake', 0), coalesce(held_since, 0), hold_until IS NOT NULL FROM notification_outbox"
	rows, err := tx.QueryContext(ctx, columns+" WHERE state = 'pending' UNION ALL "+columns+" WHERE state = 'held' ORDER BY 1")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Queued
	for rows.Next() {
		var q Queued
		if err := rows.Scan(&q.ID, &q.Kind, &q.IncidentID, &q.ChannelID, &q.GroupKey, &q.Held, &q.Attempts, &q.NextAttemptAt, &q.CreatedAt, &q.Wakes, &q.HeldSince, &q.Digest); err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

func Payload(ctx context.Context, tx *sqlitex.Tx, id int64) (payload []byte, err error) {
	err = tx.QueryRowContext(ctx, "SELECT payload_json FROM notification_outbox WHERE id = ?", id).Scan(&payload)
	return payload, err
}

type Settlement struct {
	State, Reason string
	Attempts      int
	NextAttemptAt int64
}

func Settle(ctx context.Context, tx *sqlitex.Tx, id int64, s Settlement, now int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE notification_outbox SET state = ?2, attempts = ?3, next_attempt_at = iif(?2 IN ('failed', 'dropped'), ?6, ?4),
		last_error = nullif(?5, ''), sent_at = iif(?2 = 'sent', ?6, NULL) WHERE id = ?1`,
		id, s.State, s.Attempts, s.NextAttemptAt, s.Reason, now)
	return err
}

func ForgiveFailure(ctx context.Context, tx *sqlitex.Tx, channelID string, failedAt, succeededAt, now int64, cancelled []string) error {
	reasons, err := json.Marshal(cancelled)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO metrics_meta (key, value, updated_at)
		SELECT 'channel.forgiven:' || ?1, ?2, ?4 WHERE EXISTS (SELECT 1 FROM notification_outbox
			WHERE channel_id = ?1 AND state = 'dropped' AND attempts > 0 AND next_attempt_at >= ?3 AND last_error IN (SELECT value FROM json_each(?5)))
		AND NOT EXISTS (SELECT 1 FROM notification_outbox WHERE channel_id = ?1 AND (state IN ('pending', 'held')
			OR state <> 'sent' AND attempts > 0 AND next_attempt_at >= ?3 AND last_error NOT IN (SELECT value FROM json_each(?5))))
		ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		channelID, failedAt, succeededAt, now, string(reasons))
	return err
}

func SentBetween(ctx context.Context, tx *sqlitex.Tx, after, upTo int64) (map[string][]int64, error) {
	rows, err := tx.QueryContext(ctx, `SELECT channel_id, sent_at FROM notification_outbox
		WHERE state = 'sent' AND attempts > 0 AND sent_at > ? AND sent_at <= ?`, after, upTo)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]int64{}
	for rows.Next() {
		var channel string
		var at int64
		if err := rows.Scan(&channel, &at); err != nil {
			return nil, err
		}
		out[channel] = append(out[channel], at)
	}
	return out, rows.Err()
}

type GroupSent struct {
	ChannelID, GroupKey string
	Wakes               int
	At                  int64
}

func GroupsSent(ctx context.Context, tx *sqlitex.Tx, after, upTo int64) ([]GroupSent, error) {
	rows, err := tx.QueryContext(ctx, `SELECT channel_id, group_key, coalesce(payload_json ->> 'urgency' = 'wake', 0), max(sent_at)
		FROM notification_outbox WHERE state = 'sent' AND kind <> 'resolved' AND group_key IS NOT NULL AND hold_until IS NULL
			AND sent_at > ? AND sent_at <= ?
		GROUP BY 1, 2, 3`, after, upTo)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []GroupSent
	for rows.Next() {
		var g GroupSent
		if err := rows.Scan(&g.ChannelID, &g.GroupKey, &g.Wakes, &g.At); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

const Reopened = "the incident was reopened"

type Earlier struct {
	ChannelID, Kind, State, Urgency, Reason string
	CreatedAt, HeldSince, SentAt            int64
	Digest                                  bool
}

func (e Earlier) Waiting() bool { return e.State == "pending" || e.State == "held" }

func History(ctx context.Context, tx *sqlitex.Tx) (map[string][]Earlier, error) {
	rows, err := tx.QueryContext(ctx, `SELECT coalesce(incident_id, ''), channel_id, kind, state, coalesce(payload_json ->> 'urgency', ''), coalesce(last_error, ''), created_at, coalesce(held_since, 0),
		coalesce(sent_at, 0), hold_until IS NOT NULL FROM notification_outbox ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]Earlier{}
	for rows.Next() {
		var incident string
		var e Earlier
		if err := rows.Scan(&incident, &e.ChannelID, &e.Kind, &e.State, &e.Urgency, &e.Reason, &e.CreatedAt, &e.HeldSince, &e.SentAt, &e.Digest); err != nil {
			return nil, err
		}
		out[incident] = append(out[incident], e)
	}
	return out, rows.Err()
}

func Reword(ctx context.Context, tx *sqlitex.Tx, incidentID, urgency string) error {
	_, err := tx.ExecContext(ctx, `UPDATE notification_outbox SET payload_json = json_set(payload_json, '$.urgency', ?2)
		WHERE incident_id = ?1 AND state IN ('pending', 'held')`, incidentID, urgency)
	return err
}

func Hasten(ctx context.Context, tx *sqlitex.Tx, channelID string, now int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE notification_outbox SET next_attempt_at = ?2
		WHERE channel_id = ?1 AND state = 'pending' AND attempts > 0 AND next_attempt_at > ?2`, channelID, now)
	return err
}

func ReleaseHeld(ctx context.Context, tx *sqlitex.Tx, now, due, today int64) (int64, error) {
	if _, err := tx.ExecContext(ctx, "UPDATE notification_outbox SET created_at = ?1 WHERE state = 'held' AND created_at > ?1", now); err != nil {
		return 0, err
	}
	result, err := tx.ExecContext(ctx, `UPDATE notification_outbox SET state = 'pending' WHERE state = 'held'
		AND channel_id IN (SELECT channel_id FROM notification_outbox WHERE state = 'held' AND (created_at < ?1 OR hold_until <= ?3))
		AND channel_id NOT IN (SELECT channel_id FROM notification_outbox WHERE hold_until IS NOT NULL
			AND (state = 'pending' OR state = 'sent' AND sent_at BETWEEN ?2 AND ?3))`, due, today, now)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func HoldAgain(ctx context.Context, tx *sqlitex.Tx, channelID string) error {
	_, err := tx.ExecContext(ctx, `UPDATE notification_outbox SET state = 'held', attempts = 0
		WHERE channel_id = ? AND state = 'pending' AND hold_until IS NOT NULL`, channelID)
	return err
}

func Wake(ctx context.Context, tx *sqlitex.Tx, incidentID string) error {
	_, err := tx.ExecContext(ctx, "UPDATE notification_outbox SET state = 'pending', hold_until = NULL WHERE incident_id = ? AND state IN ('pending', 'held')",
		incidentID)
	return err
}
