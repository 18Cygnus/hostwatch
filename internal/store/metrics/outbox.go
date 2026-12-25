package metrics

import (
	"context"
	"time"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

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
	ID                          int64
	Kind, IncidentID, ChannelID string
	Held                        bool
	Attempts, Wakes             int
	NextAttemptAt, CreatedAt    int64
}

func Waiting(ctx context.Context, tx *sqlitex.Tx) ([]Queued, error) {
	const columns = "SELECT id, kind, coalesce(incident_id, ''), channel_id, state = 'held', attempts, next_attempt_at, created_at, kind <> 'resolved' AND coalesce(payload_json ->> 'urgency' = 'wake', 0) FROM notification_outbox"
	rows, err := tx.QueryContext(ctx, columns+" WHERE state = 'pending' UNION ALL "+columns+" WHERE state = 'held' ORDER BY 1")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Queued
	for rows.Next() {
		var q Queued
		if err := rows.Scan(&q.ID, &q.Kind, &q.IncidentID, &q.ChannelID, &q.Held, &q.Attempts, &q.NextAttemptAt, &q.CreatedAt, &q.Wakes); err != nil {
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
	_, err := tx.ExecContext(ctx, `UPDATE notification_outbox SET state = ?2, attempts = ?3, next_attempt_at = ?4,
		last_error = nullif(?5, ''), sent_at = iif(?2 = 'sent', ?6, NULL) WHERE id = ?1`,
		id, s.State, s.Attempts, s.NextAttemptAt, s.Reason, now)
	return err
}

func SentBetween(ctx context.Context, tx *sqlitex.Tx, after, upTo int64) (map[string][]int64, error) {
	rows, err := tx.QueryContext(ctx, "SELECT channel_id, sent_at FROM notification_outbox WHERE state = 'sent' AND sent_at > ? AND sent_at <= ?", after, upTo)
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
