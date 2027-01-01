package config

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/18cygnus/hostwatch/internal/ids"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type IncidentRef struct {
	ID, RuleID, Severity, Title, Kind, Reason string
	HostID, CheckID                           *string
	Said                                      string
}

func RetitleIncident(ctx context.Context, tx *sqlitex.Tx, id, was, title, lede string) (status string, incident IncidentRef, err error) {
	incident.ID = id
	err = tx.QueryRowContext(ctx, `UPDATE incidents SET title = ?3, lede = ?4 WHERE id = ?1 AND title = ?2 AND status IN ('open', 'ack')
		RETURNING status, severity, host_id, check_id`, id, was, title, lede).Scan(&status, &incident.Severity, &incident.HostID, &incident.CheckID)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return status, incident, err
}

type Closing struct {
	Reason, Event, Text, ActorUserID, ActorLabel string
	Hot                                          bool
	At                                           time.Time
}

func CloseRuleIncidents(ctx context.Context, tx *sqlitex.Tx, ruleOrScopeID string, c Closing) ([]IncidentRef, error) {
	return closeIncidents(ctx, tx, "rule_id IN (SELECT id FROM alert_rules WHERE ?1 IN (id, scope_id))", ruleOrScopeID, c)
}

func CloseHostIncidents(ctx context.Context, tx *sqlitex.Tx, hostID string, c Closing) ([]IncidentRef, error) {
	return closeIncidents(ctx, tx, "subject_type = 'host' AND host_id = ?1", hostID, c)
}

func CloseCheckIncidents(ctx context.Context, tx *sqlitex.Tx, checkID string, c Closing) ([]IncidentRef, error) {
	return closeIncidents(ctx, tx, "subject_type = 'check' AND check_id = ?1", checkID, c)
}

func CloseIncident(ctx context.Context, tx *sqlitex.Tx, id string, c Closing) ([]IncidentRef, error) {
	return closeIncidents(ctx, tx, "id = ?1", id, c)
}

func closeIncidents(ctx context.Context, tx *sqlitex.Tx, where, id string, c Closing) ([]IncidentRef, error) {
	if _, err := tx.ExecContext(ctx, "UPDATE incidents SET manual_latch = 0 WHERE manual_latch = 1 AND "+where, id); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `UPDATE incidents SET status = 'resolved', resolved_at = ?2, resolve_reason = ?3,
			next_repeat_at = NULL, held_since = NULL
		WHERE status IN ('open', 'ack') AND `+where+` RETURNING id, coalesce(rule_id, ''), severity, title, rule_kind, host_id, check_id`,
		id, c.At.Unix(), c.Reason)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var closed []IncidentRef
	for rows.Next() {
		i := IncidentRef{Reason: c.Reason}
		if err := rows.Scan(&i.ID, &i.RuleID, &i.Severity, &i.Title, &i.Kind, &i.HostID, &i.CheckID); err != nil {
			return nil, err
		}
		closed = append(closed, i)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, i := range closed {
		if err := AddIncidentEvent(ctx, tx, i.ID, c); err != nil {
			return nil, err
		}
	}
	return closed, nil
}

func AddIncidentEvent(ctx context.Context, tx *sqlitex.Tx, incidentID string, c Closing) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO incident_events (id, incident_id, ts, type, text, hot, actor_user_id, actor_label)
		VALUES (?, ?, ?, ?, ?, ?, nullif(?, ''), ?)`,
		ids.New(ids.IncidentEvent, c.At), incidentID, c.At.Unix(), c.Event, c.Text, c.Hot, c.ActorUserID, c.ActorLabel)
	return err
}

type Incident struct {
	IncidentRef
	Status, Key, Metric, Runbook, Checked string
	SubjectType, Other                    string
}

func IncidentByID(ctx context.Context, tx *sqlitex.Tx, id string) (i Incident, err error) {
	err = tx.QueryRowContext(ctx, `SELECT i.id, coalesce(i.rule_id, ''), i.severity, i.title, i.rule_kind, i.host_id, i.check_id,
			i.status, i.dedup_key, coalesce(i.metric_key, ''), i.runbook_snapshot, i.runbook_checked_json,
			i.subject_type,
			coalesce((SELECT o.id FROM incidents o WHERE o.dedup_key = i.dedup_key AND o.status IN ('open', 'ack') AND o.id <> i.id), '')
		FROM incidents i WHERE i.id = ?`, id).
		Scan(&i.ID, &i.RuleID, &i.Severity, &i.Title, &i.Kind, &i.HostID, &i.CheckID,
			&i.Status, &i.Key, &i.Metric, &i.Runbook, &i.Checked, &i.SubjectType, &i.Other)
	return i, missing(err)
}

func AcknowledgeIncident(ctx context.Context, tx *sqlitex.Tx, id, userID string, at time.Time) (bool, error) {
	return changedOne(tx.ExecContext(ctx, `UPDATE incidents SET status = 'ack', acked_at = ?2, acked_by = ?3,
		next_repeat_at = NULL, held_since = NULL WHERE id = ?1 AND status = 'open'`, id, at.Unix(), userID))
}

func ResolveIncident(ctx context.Context, tx *sqlitex.Tx, id string, c Closing) ([]IncidentRef, error) {
	closed, err := CloseIncident(ctx, tx, id, c)
	if err != nil || len(closed) == 0 {
		return nil, err
	}
	_, err = tx.ExecContext(ctx, "UPDATE incidents SET manual_latch = 1, resolved_by = ? WHERE id = ?", c.ActorUserID, id)
	return closed, err
}

func ReopenIncident(ctx context.Context, tx *sqlitex.Tx, i Incident, at time.Time) error {
	if _, err := tx.ExecContext(ctx, `UPDATE incidents AS i SET status = 'open', acked_at = NULL, acked_by = NULL,
		resolved_at = NULL, resolved_by = NULL, resolve_reason = NULL, held_since = NULL, reopened_count = reopened_count + 1,
		lede = iif(`+closedForGoneDisk+` OR `+closedForOffDisk+`, coalesce((SELECT text FROM incident_events WHERE incident_id = i.id AND type = 'opened'), i.lede), i.lede),
		next_repeat_at = (SELECT ?2 + max(r.remind_every_seconds, ?3) FROM alert_rules r
			WHERE r.id = i.rule_id AND r.remind_every_seconds > 0 AND i.urgency <> 'log')
		WHERE id = ?1`, i.ID, at.Unix(), MinRemindSeconds); err != nil {
		return err
	}
	return ClearLatch(ctx, tx, i.Key)
}

func SetRunbookChecked(ctx context.Context, tx *sqlitex.Tx, id, checkedJSON string) error {
	_, err := tx.ExecContext(ctx, "UPDATE incidents SET runbook_checked_json = ? WHERE id = ?", checkedJSON, id)
	return err
}

func changedOne(result sql.Result, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

func ClearLatch(ctx context.Context, tx *sqlitex.Tx, key string) error {
	_, err := tx.ExecContext(ctx, "UPDATE incidents SET manual_latch = 0 WHERE dedup_key = ? AND manual_latch = 1", key)
	return err
}

type Alarm struct {
	RuleID, Key, SubjectType, HostID, CheckID string
	Title, Lede, MetricKey, MetricLabel, Note string
	Runbook                                   string
	Threshold, Observed                       *float64
	At                                        time.Time
	Began                                     int64
}

const stillJudged = `r.id = @rule AND r.enabled
	AND (@type <> 'host' OR EXISTS (SELECT 1 FROM hosts WHERE id = @host AND paused_at IS NULL))
	AND (@type <> 'check' OR EXISTS (SELECT 1 FROM checks WHERE id = @check AND paused_at IS NULL AND coalesce(host_id, '') = @host))
	AND NOT EXISTS (SELECT 1 FROM disk_alerts_off WHERE host_id = @host AND @key = r.id || '|host:' || @host || '|mount:' || mount)`

func (a Alarm) args(id string) []any {
	return []any{sql.Named("id", id), sql.Named("rule", a.RuleID), sql.Named("key", a.Key), sql.Named("type", a.SubjectType),
		sql.Named("host", a.HostID), sql.Named("check", a.CheckID), sql.Named("at", a.At.Unix())}
}

func OpenIncident(ctx context.Context, tx *sqlitex.Tx, a Alarm) (IncidentRef, bool, error) {
	id := ids.New(ids.Incident, a.At)
	out := IncidentRef{ID: id, RuleID: a.RuleID, Title: a.Title}
	rows, err := tx.QueryContext(ctx, `INSERT INTO incidents (id, rule_id, rule_name, rule_kind, urgency, severity, dedup_key, subject_type,
			host_id, host_name, check_id, check_name, title, lede, metric_key, metric_label, threshold, observed_value, note,
			runbook_snapshot, opened_at)
		SELECT @id, r.id, r.name, r.kind, r.urgency, iif(r.urgency = 'wake', 'crit', 'warn'), @key, @type,
			nullif(@host, ''), (SELECT name FROM hosts WHERE id = @host), nullif(@check, ''), (SELECT name FROM checks WHERE id = @check),
			@title, @lede, @metric, @label, @threshold, @observed, nullif(@note, ''), coalesce(nullif(@runbook, ''), r.runbook), @at
		FROM alert_rules r WHERE `+stillJudged+`
			AND NOT EXISTS (SELECT 1 FROM incidents WHERE dedup_key = @key AND status IN ('open', 'ack'))
			AND NOT EXISTS (SELECT 1 FROM incidents WHERE dedup_key = @key AND manual_latch = 1)
			AND NOT EXISTS (SELECT 1 FROM incidents h WHERE r.kind <> 'host_offline' AND h.host_id = @host AND h.rule_kind = 'host_offline'
				AND (h.status IN ('open', 'ack') OR h.manual_latch = 1)
				AND instr('wake today log', h.urgency) <= instr('wake today log', r.urgency))
		RETURNING severity, rule_kind, host_id, check_id`,
		append(a.args(id), sql.Named("title", a.Title), sql.Named("lede", a.Lede), sql.Named("metric", a.MetricKey),
			sql.Named("label", a.MetricLabel), sql.Named("threshold", a.Threshold), sql.Named("observed", a.Observed),
			sql.Named("note", a.Note), sql.Named("runbook", a.Runbook))...)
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
	_, err = tx.ExecContext(ctx, `INSERT INTO incident_events (id, incident_id, ts, type, text, hot, actor_label, meta_json)
		VALUES (?1, ?2, ?3, 'opened', ?4, 1, 'system', iif(?5 BETWEEN 1 AND ?3, json_object('since', ?5), '{}'))`,
		ids.New(ids.IncidentEvent, a.At), id, a.At.Unix(), a.Lede, a.Began)
	return out, true, err
}

func HoldBack(ctx context.Context, tx *sqlitex.Tx, holderID string, a Alarm) (bool, error) {
	res, err := tx.ExecContext(ctx, `INSERT INTO incident_events (id, incident_id, ts, type, text, actor_label, meta_json)
		SELECT @id, i.id, @at, 'held_back', r.name || coalesce(' for ' || (SELECT name FROM checks WHERE id = @check), '') || ' held back by host offline', 'system',
			json_object('rule_id', r.id, 'rule_name', r.name, 'host_id', @host, 'check_id', nullif(@check, ''))
		FROM incidents i, alert_rules r WHERE i.id = @holder AND i.status IN ('open', 'ack') AND `+stillJudged+`
			AND NOT EXISTS (SELECT 1 FROM incident_events e WHERE e.incident_id = i.id AND e.type = 'held_back'
				AND e.meta_json ->> 'rule_id' = r.id AND coalesce(e.meta_json ->> 'check_id', '') = @check)`,
		append(a.args(ids.New(ids.IncidentEvent, a.At)), sql.Named("holder", holderID))...)
	return changedOne(res, err)
}

func KeyIncidentsByMount(ctx context.Context, tx *sqlitex.Tx) error {
	_, err := tx.ExecContext(ctx, `UPDATE OR IGNORE incidents SET dedup_key = dedup_key || '|mount:' || substr(note, instr(note, ': ') + 2)
		WHERE metric_key = 'disk' AND subject_type = 'host' AND instr(dedup_key, '|mount:') = 0
			AND (note GLOB 'Mount: *' OR note GLOB 'Fullest mount: *')`)
	return err
}

func RestateDisk(ctx context.Context, tx *sqlitex.Tx, id, lede, line string, at time.Time) (bool, error) {
	changed, err := changedOne(tx.ExecContext(ctx, `UPDATE incidents SET lede = coalesce(nullif(?2, ''),
			(SELECT text FROM incident_events WHERE incident_id = ?1 AND type = 'opened' ORDER BY rowid LIMIT 1), lede)
		WHERE id = ?1 AND status IN ('open', 'ack')`, id, lede))
	if err != nil || !changed {
		return false, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO incident_events (id, incident_id, ts, type, text, actor_label)
		SELECT ?1, ?2, ?3, 'note', ?4, 'system' WHERE NOT EXISTS (SELECT 1 FROM incident_events
			WHERE incident_id = ?2 AND type = 'note' AND text = ?4 AND ts > ?3 - 86400)`, ids.New(ids.IncidentEvent, at), id, at.Unix(), line)
	return true, err
}

const ClosedUnreported = "so this alert is closed. If it comes back full, you get a new one."

func CloseDisk(ctx context.Context, tx *sqlitex.Tx, id, said string, at time.Time) ([]IncidentRef, error) {
	closed, err := CloseIncident(ctx, tx, id, Closing{Reason: "out_of_scope", Event: "resolved", Text: said, ActorLabel: "system", At: at})
	if err != nil || len(closed) == 0 {
		return nil, err
	}
	_, err = tx.ExecContext(ctx, "UPDATE incidents SET lede = ? WHERE id = ?", said, id)
	return closed, err
}

func OpenAlmostFull(ctx context.Context, tx *sqlitex.Tx, hostID, mount string) (rule string, err error) {
	err = tx.QueryRowContext(ctx, `SELECT coalesce(r.name, i.rule_name) FROM incidents i LEFT JOIN alert_rules r ON r.id = i.rule_id
		WHERE i.status IN ('open', 'ack') AND i.urgency <> 'log' AND i.rule_kind = 'metric_threshold' AND i.metric_key = 'disk'
			AND i.host_id = ? AND `+mountOfKey+` = ? LIMIT 1`, hostID, mount).Scan(&rule)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return rule, err
}
