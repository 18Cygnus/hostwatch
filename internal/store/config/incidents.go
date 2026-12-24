package config

import (
	"context"
	"database/sql"
	"time"

	"github.com/18cygnus/hostwatch/internal/ids"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type ClosedIncident struct {
	ID, Severity, Title, Kind string
	HostID, CheckID           *string
}

type Closing struct {
	Reason, Event, Text, ActorUserID, ActorLabel string
	At                                           time.Time
}

func CloseRuleIncidents(ctx context.Context, tx *sqlitex.Tx, ruleOrScopeID string, c Closing) ([]ClosedIncident, error) {
	return closeIncidents(ctx, tx, "rule_id IN (SELECT id FROM alert_rules WHERE ?1 IN (id, scope_id))", ruleOrScopeID, c)
}

func CloseHostIncidents(ctx context.Context, tx *sqlitex.Tx, hostID string, c Closing) ([]ClosedIncident, error) {
	return closeIncidents(ctx, tx, "subject_type = 'host' AND host_id = ?1", hostID, c)
}

func CloseCheckIncidents(ctx context.Context, tx *sqlitex.Tx, checkID string, c Closing) ([]ClosedIncident, error) {
	return closeIncidents(ctx, tx, "subject_type = 'check' AND check_id = ?1", checkID, c)
}

func CloseIncident(ctx context.Context, tx *sqlitex.Tx, id string, c Closing) ([]ClosedIncident, error) {
	return closeIncidents(ctx, tx, "id = ?1", id, c)
}

func closeIncidents(ctx context.Context, tx *sqlitex.Tx, where, id string, c Closing) ([]ClosedIncident, error) {
	if _, err := tx.ExecContext(ctx, "UPDATE incidents SET manual_latch = 0 WHERE manual_latch = 1 AND "+where, id); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `UPDATE incidents SET status = 'resolved', resolved_at = ?2, resolve_reason = ?3,
			next_repeat_at = NULL, held_since = NULL
		WHERE status IN ('open', 'ack') AND `+where+` RETURNING id, severity, title, rule_kind, host_id, check_id`,
		id, c.At.Unix(), c.Reason)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var closed []ClosedIncident
	for rows.Next() {
		var i ClosedIncident
		if err := rows.Scan(&i.ID, &i.Severity, &i.Title, &i.Kind, &i.HostID, &i.CheckID); err != nil {
			return nil, err
		}
		closed = append(closed, i)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, i := range closed {
		if _, err := tx.ExecContext(ctx, `INSERT INTO incident_events (id, incident_id, ts, type, text, actor_user_id, actor_label)
			VALUES (?, ?, ?, ?, ?, nullif(?, ''), ?)`,
			ids.New(ids.IncidentEvent, c.At), i.ID, c.At.Unix(), c.Event, c.Text, c.ActorUserID, c.ActorLabel); err != nil {
			return nil, err
		}
	}
	return closed, nil
}

func ClearLatch(ctx context.Context, tx *sqlitex.Tx, key string) error {
	_, err := tx.ExecContext(ctx, "UPDATE incidents SET manual_latch = 0 WHERE dedup_key = ? AND manual_latch = 1", key)
	return err
}

type Alarm struct {
	RuleID, Key, SubjectType, HostID, CheckID string
	Title, Lede, MetricKey, MetricLabel, Note string
	Threshold, Observed                       *float64
	At                                        time.Time
}

const stillJudged = `r.id = @rule AND r.enabled
	AND (@type <> 'host' OR EXISTS (SELECT 1 FROM hosts WHERE id = @host AND paused_at IS NULL))
	AND (@type <> 'check' OR EXISTS (SELECT 1 FROM checks WHERE id = @check AND paused_at IS NULL AND coalesce(host_id, '') = @host))`

func (a Alarm) args(id string) []any {
	return []any{sql.Named("id", id), sql.Named("rule", a.RuleID), sql.Named("key", a.Key), sql.Named("type", a.SubjectType),
		sql.Named("host", a.HostID), sql.Named("check", a.CheckID), sql.Named("at", a.At.Unix())}
}

func OpenIncident(ctx context.Context, tx *sqlitex.Tx, a Alarm) (ClosedIncident, bool, error) {
	id := ids.New(ids.Incident, a.At)
	out := ClosedIncident{ID: id, Title: a.Title}
	rows, err := tx.QueryContext(ctx, `INSERT INTO incidents (id, rule_id, rule_name, rule_kind, urgency, severity, dedup_key, subject_type,
			host_id, host_name, check_id, check_name, title, lede, metric_key, metric_label, threshold, observed_value, note,
			runbook_snapshot, opened_at)
		SELECT @id, r.id, r.name, r.kind, r.urgency, iif(r.urgency = 'wake', 'crit', 'warn'), @key, @type,
			nullif(@host, ''), (SELECT name FROM hosts WHERE id = @host), nullif(@check, ''), (SELECT name FROM checks WHERE id = @check),
			@title, @lede, @metric, @label, @threshold, @observed, nullif(@note, ''), r.runbook, @at
		FROM alert_rules r WHERE `+stillJudged+`
			AND NOT EXISTS (SELECT 1 FROM incidents WHERE dedup_key = @key AND status IN ('open', 'ack'))
			AND NOT EXISTS (SELECT 1 FROM incidents WHERE dedup_key = @key AND manual_latch = 1)
			AND NOT EXISTS (SELECT 1 FROM incidents h WHERE r.kind <> 'host_offline' AND h.host_id = @host AND h.rule_kind = 'host_offline'
				AND (h.status IN ('open', 'ack') OR h.manual_latch = 1)
				AND instr('wake today log', h.urgency) <= instr('wake today log', r.urgency))
		RETURNING severity, rule_kind, host_id, check_id`,
		append(a.args(id), sql.Named("title", a.Title), sql.Named("lede", a.Lede), sql.Named("metric", a.MetricKey),
			sql.Named("label", a.MetricLabel), sql.Named("threshold", a.Threshold), sql.Named("observed", a.Observed),
			sql.Named("note", a.Note))...)
	if err != nil {
		return out, false, err
	}
	defer rows.Close()
	if !rows.Next() {
		return out, false, rows.Err()
	}
	if err := rows.Scan(&out.Severity, &out.Kind, &out.HostID, &out.CheckID); err != nil {
		return out, false, err
	}
	if err := rows.Close(); err != nil {
		return out, false, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO incident_events (id, incident_id, ts, type, text, hot, actor_label)
		VALUES (?, ?, ?, 'opened', ?, 1, 'system')`, ids.New(ids.IncidentEvent, a.At), id, a.At.Unix(), a.Lede)
	return out, true, err
}

func HoldBack(ctx context.Context, tx *sqlitex.Tx, holderID string, a Alarm) (ClosedIncident, bool, error) {
	out := ClosedIncident{ID: holderID}
	rows, err := tx.QueryContext(ctx, `INSERT INTO incident_events (id, incident_id, ts, type, text, actor_label, meta_json)
		SELECT @id, i.id, @at, 'held_back', r.name || ' held back by host offline', 'system',
			json_object('rule_id', r.id, 'rule_name', r.name, 'host_id', @host, 'check_id', nullif(@check, ''))
		FROM incidents i, alert_rules r WHERE i.id = @holder AND i.status IN ('open', 'ack') AND `+stillJudged+`
			AND NOT EXISTS (SELECT 1 FROM incident_events e WHERE e.incident_id = i.id AND e.type = 'held_back'
				AND e.meta_json ->> 'rule_id' = r.id AND coalesce(e.meta_json ->> 'check_id', '') = @check)
		RETURNING (SELECT severity FROM incidents WHERE id = incident_id), (SELECT host_id FROM incidents WHERE id = incident_id)`,
		append(a.args(ids.New(ids.IncidentEvent, a.At)), sql.Named("holder", holderID))...)
	if err != nil {
		return out, false, err
	}
	defer rows.Close()
	if !rows.Next() {
		return out, false, rows.Err()
	}
	return out, true, rows.Scan(&out.Severity, &out.HostID)
}
