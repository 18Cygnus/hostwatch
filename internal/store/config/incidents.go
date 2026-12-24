package config

import (
	"context"
	"time"

	"github.com/18cygnus/hostwatch/internal/ids"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type ClosedIncident struct {
	ID, Severity    string
	HostID, CheckID *string
}

type Closing struct {
	Reason, Text, ActorUserID, ActorLabel string
	At                                    time.Time
}

func CloseRuleIncidents(ctx context.Context, tx *sqlitex.Tx, ruleOrScopeID string, c Closing) ([]ClosedIncident, error) {
	if _, err := tx.ExecContext(ctx, `UPDATE incidents SET manual_latch = 0
		WHERE rule_id IN (SELECT id FROM alert_rules WHERE ?1 IN (id, scope_id)) AND manual_latch = 1`, ruleOrScopeID); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `UPDATE incidents SET status = 'resolved', resolved_at = ?2, resolve_reason = ?3,
			next_repeat_at = NULL, held_since = NULL
		WHERE rule_id IN (SELECT id FROM alert_rules WHERE ?1 IN (id, scope_id)) AND status IN ('open', 'ack')
		RETURNING id, severity, host_id, check_id`, ruleOrScopeID, c.At.Unix(), c.Reason)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var closed []ClosedIncident
	for rows.Next() {
		var i ClosedIncident
		if err := rows.Scan(&i.ID, &i.Severity, &i.HostID, &i.CheckID); err != nil {
			return nil, err
		}
		closed = append(closed, i)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, i := range closed {
		if _, err := tx.ExecContext(ctx, `INSERT INTO incident_events (id, incident_id, ts, type, text, actor_user_id, actor_label)
			VALUES (?, ?, ?, 'resolved', ?, nullif(?, ''), ?)`,
			ids.New(ids.IncidentEvent, c.At), i.ID, c.At.Unix(), c.Text, c.ActorUserID, c.ActorLabel); err != nil {
			return nil, err
		}
	}
	return closed, nil
}
