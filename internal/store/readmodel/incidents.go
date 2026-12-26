package readmodel

import (
	"context"
	"database/sql"
	"encoding/json/jsontext"
	"slices"
	"time"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const (
	chartStep   = 300
	chartPoints = 72
	chartLead   = 3600
	chartTail   = 1800

	timelineLimit = 200
)

const incidentHost = `coalesce(i.host_id, iif(i.subject_type = 'host' AND instr(i.dedup_key, '|host:') > 0,
	substr(i.dedup_key, instr(i.dedup_key, '|host:') + 6, 30)))`

const incidentCheck = `coalesce(i.check_id, iif(i.subject_type = 'check' AND instr(i.dedup_key, '|check:') > 0,
	substr(i.dedup_key, instr(i.dedup_key, '|check:') + 7)))`

const reopenedAt = `iif(i.reopened_count > 0, (SELECT e.ts FROM incident_events e WHERE e.incident_id = i.id AND e.type = 'reopened'
	ORDER BY e.rowid DESC LIMIT 1), NULL)`

const mountOfIncident = `substr(i.dedup_key, nullif(instr(i.dedup_key, '|mount:'), 0) + 7)`

const readAt = `'current_at', strftime(` + rfc3339 + `, `

const liveReading = `CASE
	WHEN i.rule_kind = 'host_offline' THEN (SELECT json_object(` + readAt + `p.last_seen_at, 'unixepoch'))
		FROM metrics.host_presence p WHERE p.host_id = i.host_id)
	WHEN i.rule_kind IN ('check_failing', 'cert_expiry') THEN (SELECT json_object('current_value',
			iif(i.rule_kind = 'cert_expiry', s.tls_days_left, iif(s.last_ok_at = s.last_result_at, s.last_latency_ms, NULL)),
			` + readAt + `s.last_result_at, 'unixepoch')) FROM metrics.check_state s WHERE s.check_id = i.check_id)
	WHEN ` + mountOfIncident + ` IS NOT NULL THEN (SELECT json_object('current_value', d.used_pct, ` + readAt + `d.ts, 'unixepoch'))
		FROM metrics.host_disks_1m d WHERE d.host_id = i.host_id AND d.mount = ` + mountOfIncident + ` AND d.ts <= ?1 + 600
		ORDER BY d.ts DESC LIMIT 1)
	WHEN i.rule_kind = 'metric_threshold' THEN (SELECT json_object('current_value',
			CASE i.metric_key WHEN 'cpu' THEN s.cpu_pct WHEN 'disk' THEN s.disk_used_pct ELSE s.mem_avail_pct END,
			` + readAt + `s.ts, 'unixepoch')) FROM metrics.host_samples s WHERE s.host_id = i.host_id AND s.ts <= ?1 + 600
		ORDER BY s.ts DESC LIMIT 1) END`

const clearLevel = `json_object('clear_threshold', CASE r.kind
		WHEN 'metric_threshold' THEN coalesce(r.params_json ->> 'clear', r.params_json ->> 'threshold')
		WHEN 'cert_expiry' THEN coalesce(r.params_json ->> 'days_left', 14) END,
	'clear_for_seconds', iif(r.kind = 'metric_threshold', coalesce(r.params_json ->> 'recover_for_seconds', 120), NULL),
	'clear_count', CASE r.kind WHEN 'check_failing' THEN coalesce(r.params_json ->> 'recover_count', 2)
		WHEN 'host_offline' THEN coalesce(r.params_json ->> 'recover_samples', 2) END)`

const incidentObject = `json_patch(json_patch(json_object('id', i.id,
	'rule', json_object('id', i.rule_id, 'name', coalesce(r.name, i.rule_name), 'kind', i.rule_kind),
	'urgency', i.urgency, 'severity', i.severity, 'status', i.status, 'subject_type', i.subject_type,
	'host', json(iif(` + incidentHost + ` IS NULL, 'null', json_object('id', ` + incidentHost + `, 'name', coalesce(h.name, i.host_name, '')))),
	'check', json(iif(` + incidentCheck + ` IS NULL, 'null', json_object('id', ` + incidentCheck + `, 'name', coalesce(c.name, i.check_name, '')))),
	'title', i.title, 'lede', i.lede, 'metric_key', i.metric_key, 'metric_label', i.metric_label, 'threshold', i.threshold,
	'observed_value', i.observed_value, 'note', i.note, 'in_maintenance', json(iif(i.in_maintenance, 'true', 'false')),
	'opened_at', strftime(` + rfc3339 + `, i.opened_at, 'unixepoch'),
	'reopened_at', strftime(` + rfc3339 + `, ` + reopenedAt + `, 'unixepoch'),
	'acked_at', strftime(` + rfc3339 + `, i.acked_at, 'unixepoch'),
	'acked_by', json(iif(a.id IS NULL, 'null', json_object('id', a.id, 'display_name', a.display_name))),
	'resolved_at', strftime(` + rfc3339 + `, i.resolved_at, 'unixepoch'),
	'resolved_by', json(iif(s.id IS NULL, 'null', json_object('id', s.id, 'display_name', s.display_name))),
	'resolve_reason', i.resolve_reason,
	'muted_until', (SELECT strftime(` + rfc3339 + `, max(q.ends_at), 'unixepoch') FROM silences q
		WHERE coalesce(q.rule_id, i.rule_id) IS i.rule_id AND coalesce(q.host_id, i.host_id) IS i.host_id
			AND coalesce(q.incident_id, i.id) = i.id AND q.ended_at IS NULL AND q.ends_at > ?1
			AND i.status <> 'resolved'),
	'suppressed_count', (SELECT count(*) FROM incident_events e WHERE e.incident_id = i.id AND e.type = 'held_back'),
	'reopened_count', i.reopened_count, 'notify_count', i.notify_count),
	json_patch(json_object('mount', ` + mountOfIncident + `), ` + clearLevel + `)),
	iif(i.status = 'resolved', '{}', coalesce(` + liveReading + `, '{}')))`

const incidentJoins = `LEFT JOIN alert_rules r ON r.id = i.rule_id LEFT JOIN hosts h ON h.id = i.host_id
	LEFT JOIN checks c ON c.id = i.check_id LEFT JOIN users a ON a.id = i.acked_by LEFT JOIN users s ON s.id = i.resolved_by`

type IncidentFilter struct {
	Page
	Status, Severity, HostID, CheckID, RuleID, GroupID, Title string
	IncludeLog                                                bool
}

func (f IncidentFilter) where() (w where) {
	if !f.IncludeLog {
		w.add("i.urgency <> 'log'")
	}
	w.equal("i.status", f.Status)
	w.equal("i.severity", f.Severity)
	w.equal("i.host_id", f.HostID)
	w.equal("i.check_id", f.CheckID)
	w.equal("i.rule_id", f.RuleID)
	if f.GroupID != "" {
		w.add(`iif(i.subject_type = 'check', (SELECT group_id FROM checks WHERE id = i.check_id),
			(SELECT group_id FROM hosts WHERE id = i.host_id)) = ?`, f.GroupID)
	}
	if f.Title != "" {
		w.add("instr(lower(i.title), lower(?)) > 0", f.Title)
	}
	return w
}

func Incidents(ctx context.Context, tx *sqlitex.Tx, now time.Time, f IncidentFilter) ([]jsontext.Value, *Position, error) {
	page, args := statement(f.Page, f.where(), "i.opened_at", "i.id", "NULL", "incidents i")
	query := "SELECT i.opened_at, i.id, " + incidentObject + " FROM (" + page + ") k CROSS JOIN incidents i ON i.id = k.id " +
		incidentJoins + " ORDER BY i.opened_at DESC, i.id DESC"
	return newestFirst(ctx, tx, f.Limit, query, append([]any{now.Unix()}, args...))
}

func Incident(ctx context.Context, tx *sqlitex.Tx, now time.Time, id string) (out jsontext.Value, err error) {
	err = tx.QueryRowContext(ctx, "SELECT "+incidentObject+" FROM incidents i "+incidentJoins+" WHERE i.id = ?2", now.Unix(), id).
		Scan((*[]byte)(&out))
	return out, err
}

type IncidentCounts struct {
	Open     int `json:"open"`
	Ack      int `json:"ack"`
	Resolved int `json:"resolved"`
}

func CountIncidents(ctx context.Context, tx *sqlitex.Tx, f IncidentFilter) (out IncidentCounts, err error) {
	w := f.where()
	counts := map[string]*int{"open": &out.Open, "ack": &out.Ack, "resolved": &out.Resolved}
	err = each(ctx, tx, func(rows *sql.Rows) error {
		var status string
		var n int
		err := rows.Scan(&status, &n)
		*counts[status] = n
		return err
	}, `SELECT i.status, count(*) FROM incidents i WHERE i.status IN ('open', 'ack', 'resolved')`+" AND "+w.and()+" GROUP BY 1", w.args...)
	return out, err
}

func Timeline(ctx context.Context, tx *sqlitex.Tx, incidentID string) (out []jsontext.Value, truncated bool, err error) {
	err = each(ctx, tx, func(rows *sql.Rows) error {
		var item []byte
		err := rows.Scan(&item)
		out = append(out, item)
		return err
	}, `SELECT json_object('id', e.id, 'incident_id', e.incident_id, 'ts', strftime(`+rfc3339+`, e.ts, 'unixepoch'), 'type', e.type,
			'text', e.text, 'hot', json(iif(e.hot, 'true', 'false')),
			'actor', json(iif(u.id IS NULL, 'null', json_object('id', u.id, 'display_name', u.display_name))), 'actor_label', e.actor_label,
			'channel', json(iif(n.id IS NULL, 'null', json_object('id', n.id, 'name', n.name, 'type', n.type))), 'meta', json(e.meta_json))
		FROM incident_events e LEFT JOIN users u ON u.id = e.actor_user_id LEFT JOIN notification_channels n ON n.id = e.channel_id
		WHERE e.rowid IN (SELECT rowid FROM incident_events WHERE incident_id = ?1 ORDER BY ts DESC, rowid DESC LIMIT ?2)
			OR e.rowid IN (SELECT max(rowid) FROM incident_events
				WHERE incident_id = ?1 AND type IN ('opened', 'acknowledged', 'resolved', 'reopened') GROUP BY type)
		ORDER BY e.ts DESC, e.rowid DESC`, incidentID, timelineLimit)
	if err != nil {
		return nil, false, err
	}
	var total int
	err = tx.QueryRowContext(ctx, "SELECT count(*) FROM incident_events WHERE incident_id = ?", incidentID).Scan(&total)
	return out, total > len(out), err
}

func HeldBack(ctx context.Context, tx *sqlitex.Tx, incidentID string) (out []Suppressed, err error) {
	err = each(ctx, tx, func(rows *sql.Rows) error {
		held := Suppressed{Reason: "host_offline"}
		var checkID, checkName *string
		if err := rows.Scan(&held.RuleID, &held.RuleName, &held.Host.ID, &held.Host.Name, &checkID, &checkName); err != nil {
			return err
		}
		if checkID != nil {
			held.Check = &CheckRef{*checkID, *checkName}
		}
		out = append(out, held)
		return nil
	}, `SELECT e.meta_json ->> 'rule_id', coalesce(e.meta_json ->> 'rule_name', ''), coalesce(e.meta_json ->> 'host_id', ''),
			coalesce(h.name, i.host_name, ''), c.id, c.name
		FROM incident_events e JOIN incidents i ON i.id = e.incident_id
		LEFT JOIN hosts h ON h.id = e.meta_json ->> 'host_id' LEFT JOIN checks c ON c.id = e.meta_json ->> 'check_id'
		WHERE e.incident_id = ? AND e.type = 'held_back' AND e.meta_json ->> 'rule_id' IS NOT NULL ORDER BY e.rowid`, incidentID)
	return out, err
}

type Chart struct {
	MetricLabel *string     `json:"metric_label"`
	Note        *string     `json:"note"`
	Threshold   *float64    `json:"threshold"`
	BreachedAt  time.Time   `json:"breached_at"`
	From        time.Time   `json:"from"`
	To          time.Time   `json:"to"`
	StepSeconds int64       `json:"step_seconds"`
	Buckets     []time.Time `json:"buckets"`
	Values      []*float64  `json:"values"`
}

var chartColumns = map[string]string{"cpu": "cpu_pct", "disk": "disk_used_pct", "mem_available": "mem_avail_pct", "heartbeat": "samples"}

func IncidentChart(ctx context.Context, tx *sqlitex.Tx, now time.Time, incidentID string) (*Chart, error) {
	var metric, host, check, mount string
	var since, until, sampleHours, minuteDays, oldest int64
	c := &Chart{Values: make([]*float64, chartPoints)}
	if err := tx.QueryRowContext(ctx, `SELECT coalesce(i.metric_key, ''), coalesce(i.host_id, ''), coalesce(i.check_id, ''), i.metric_label, i.note,
			i.threshold, coalesce(`+reopenedAt+`, i.opened_at), min(?1, coalesce(i.resolved_at + ?2, ?1)),
			h.retention_samples_hours, h.retention_rollup_1m_days, coalesce(`+mountOfIncident+`, ''),
			coalesce((SELECT min(d.ts) FROM metrics.host_disks_1m d WHERE d.host_id = i.host_id AND d.mount = `+mountOfIncident+`), 0)
		FROM incidents i, hub_settings h WHERE i.id = ?3`, now.Unix(), chartTail, incidentID).
		Scan(&metric, &host, &check, &c.MetricLabel, &c.Note, &c.Threshold, &since, &until, &sampleHours, &minuteDays, &mount, &oldest); err != nil {
		return nil, err
	}
	start := since
	if until > oldest {
		start = max(since, oldest+chartLead)
	}
	span := func(unit int64) (from, step int64) {
		step = max(1, (until-start+chartLead+(chartPoints-1)*unit-1)/((chartPoints-1)*unit)) * unit
		return until/step*step + step - chartPoints*step, step
	}
	from, step := span(chartStep)
	source := Samples
	switch {
	case from < now.Unix()-minuteDays*86400:
		source = HourRollups
		from, step = span(3600)
	case from < now.Unix()-sampleHours*3600:
		source = MinuteRollups
	}
	to := from + chartPoints*step
	c.BreachedAt, c.From, c.To, c.StepSeconds = time.Unix(since, 0).UTC(), time.Unix(from, 0).UTC(), time.Unix(to, 0).UTC(), step
	for i := range int64(chartPoints) {
		c.Buckets = append(c.Buckets, time.Unix(from+i*step, 0).UTC())
	}
	var err error
	buckets := func(query string, args ...any) error {
		return each(ctx, tx, func(rows *sql.Rows) error {
			var bucket int
			var value sql.Null[float64]
			err := rows.Scan(&bucket, &value)
			c.Values[bucket] = finite(value)
			return err
		}, query, args...)
	}
	column := chartColumns[metric]
	if metric == "disk" && mount != "" {
		if err = buckets(`SELECT (ts - ?3) / ?4, avg(used_pct) FROM metrics.host_disks_1m WHERE host_id = ?1 AND mount = ?2 AND ts >= ?3 AND ts < ?5 GROUP BY 1`,
			host, mount, from, step, to); err != nil || slices.ContainsFunc(c.Values, func(v *float64) bool { return v != nil }) {
			return c, err
		}
		c.MetricLabel = new("Fullest disk used %")
	}
	switch {
	case column != "" && host != "":
		var read map[string]Series
		if read, err = ReadSeries(ctx, tx, source, []string{column}, host, from, step, chartPoints); err == nil {
			c.Values = read[column].Avg
			if metric == "heartbeat" {
				perMinute(c.Values, from, step, now.Unix())
			}
		}
	case metric == "check_latency_ms" && check != "":
		err = buckets(`SELECT (ts - ?2) / ?3, avg(iif(ok, latency_ms, NULL)) FROM check_results WHERE check_id = ?1 AND probe = 'hub' AND ts >= ?2 AND ts < ?4 GROUP BY 1`,
			check, from, step, to)
	}
	for _, v := range c.Values {
		if v != nil {
			return c, err
		}
	}
	return nil, err
}

func perMinute(counts []*float64, from, step, now int64) {
	seen := false
	for i, count := range counts {
		elapsed := min(step, now-from-int64(i)*step)
		if elapsed < 60 {
			counts[i] = nil
			continue
		}
		if seen = seen || count != nil; !seen {
			continue
		}
		rate := 0.0
		if count != nil {
			rate = *count * 60 / float64(elapsed)
		}
		counts[i] = &rate
	}
}
