package readmodel

import (
	"context"
	"database/sql"
	"time"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const rebootWindow = time.Hour

type EngineHost struct {
	ID, Name, GroupID string
	Paused, Seen      bool
	CreatedAt         int64
	IntervalSeconds   int
	Latest            *Latest
	Rebooted          bool
}

type EngineCheck struct {
	ID, Name, GroupID, HostID string
	Paused, Ran               bool
	Failures, Successes       int
	CertDays                  *int
}

type EngineIncident struct {
	ID, Key, RuleID, Kind, HostID, Urgency, Metric, Status string
	OpenedAt                                               int64
}

type Held struct{ IncidentID, RuleID, HostID, CheckID string }

type EngineView struct {
	Hosts                        []EngineHost
	Checks                       []EngineCheck
	Incidents                    []EngineIncident
	Held                         map[Held]bool
	Reboots                      map[string]int64
	IntervalSeconds, GraceFactor int
	RestoredAt, RestoreGrace     int64
	HubCreatedAt, LastBackupAt   int64
}

func ReadEngine(ctx context.Context, tx *sqlitex.Tx, now time.Time) (v EngineView, err error) {
	if err = tx.QueryRowContext(ctx, `SELECT h.agent_interval_seconds, h.startup_grace_intervals, coalesce(h.restored_at, 0),
			h.restore_grace_seconds, h.created_at, coalesce(b.last_success_at, 0) FROM hub_settings h JOIN backup_settings b ON b.id = h.id`).
		Scan(&v.IntervalSeconds, &v.GraceFactor, &v.RestoredAt, &v.RestoreGrace, &v.HubCreatedAt, &v.LastBackupAt); err != nil {
		return v, err
	}
	if err = each(ctx, tx, func(rows *sql.Rows) error {
		var h EngineHost
		var sampled *int64
		latest := &Latest{}
		if err := rows.Scan(&h.ID, &h.Name, &h.GroupID, &h.Paused, &h.CreatedAt, &h.Seen, &h.IntervalSeconds, &sampled,
			&latest.CPUPct, &latest.MemAvailPct, &latest.DiskUsedPct, &latest.DiskWorstMount, &latest.UptimeSeconds, &h.Rebooted); err != nil {
			return err
		}
		if sampled != nil && now.Sub(time.Unix(*sampled, 0)) <= latestMaxAge {
			latest.SampledAt = time.Unix(*sampled, 0).UTC()
			h.Latest = latest
		}
		v.Hosts = append(v.Hosts, h)
		return nil
	}, `SELECT h.id, h.name, h.group_id, h.paused_at IS NOT NULL, h.created_at, p.first_seen_at IS NOT NULL,
			coalesce(p.reported_interval_seconds, ?1), s.ts, s.cpu_pct, s.mem_avail_pct, s.disk_used_pct, s.disk_worst_mount, s.uptime_seconds,
			coalesce(s.uptime_seconds < ?3 AND EXISTS (SELECT 1 FROM metrics.host_samples o
				WHERE o.host_id = h.id AND o.ts < s.ts AND o.uptime_seconds > s.uptime_seconds), 0)
		FROM hosts h
		LEFT JOIN metrics.host_presence p ON p.host_id = h.id
		LEFT JOIN metrics.host_samples s ON s.host_id = h.id
			AND s.ts = (SELECT ts FROM metrics.host_samples WHERE host_id = h.id AND ts <= ?2 ORDER BY ts DESC LIMIT 1)`,
		v.IntervalSeconds, now.Add(sampleMaxAhead).Unix(), int64(rebootWindow/time.Second)+1); err != nil {
		return v, err
	}
	if err = each(ctx, tx, func(rows *sql.Rows) error {
		var c EngineCheck
		if err := rows.Scan(&c.ID, &c.Name, &c.GroupID, &c.HostID, &c.Paused, &c.Ran, &c.Failures, &c.Successes, &c.CertDays); err != nil {
			return err
		}
		v.Checks = append(v.Checks, c)
		return nil
	}, `SELECT c.id, c.name, c.group_id, coalesce(c.host_id, ''), c.paused_at IS NOT NULL, s.last_result_at IS NOT NULL,
			coalesce(s.consecutive_failures, 0), coalesce(s.consecutive_successes, 0), s.tls_days_left
		FROM checks c LEFT JOIN metrics.check_state s ON s.check_id = c.id`); err != nil {
		return v, err
	}
	if err = each(ctx, tx, func(rows *sql.Rows) error {
		var i EngineIncident
		if err := rows.Scan(&i.ID, &i.Key, &i.RuleID, &i.Kind, &i.HostID, &i.Urgency, &i.Metric, &i.Status, &i.OpenedAt); err != nil {
			return err
		}
		v.Incidents = append(v.Incidents, i)
		return nil
	}, `SELECT id, dedup_key, coalesce(rule_id, ''), rule_kind, coalesce(host_id, ''), urgency, coalesce(metric_key, ''), status, opened_at
			FROM incidents WHERE status IN ('open', 'ack')
		UNION ALL SELECT id, dedup_key, coalesce(rule_id, ''), rule_kind, coalesce(host_id, ''), urgency, coalesce(metric_key, ''), status, opened_at
			FROM incidents WHERE manual_latch = 1 AND status = 'resolved'
		ORDER BY opened_at, id`); err != nil {
		return v, err
	}
	v.Held = map[Held]bool{}
	if err = each(ctx, tx, func(rows *sql.Rows) error {
		var h Held
		if err := rows.Scan(&h.IncidentID, &h.RuleID, &h.HostID, &h.CheckID); err != nil {
			return err
		}
		v.Held[h] = true
		return nil
	}, `SELECT i.id, coalesce(e.meta_json ->> 'rule_id', ''), coalesce(e.meta_json ->> 'host_id', ''), coalesce(e.meta_json ->> 'check_id', '')
		FROM incidents i JOIN incident_events e ON e.incident_id = i.id AND e.type = 'held_back'
		WHERE i.status IN ('open', 'ack')`); err != nil {
		return v, err
	}
	v.Reboots = map[string]int64{}
	err = each(ctx, tx, func(rows *sql.Rows) error {
		var key string
		var opened int64
		if err := rows.Scan(&key, &opened); err != nil {
			return err
		}
		v.Reboots[key] = opened
		return nil
	}, `SELECT i.dedup_key, max(i.opened_at) FROM alert_rules r CROSS JOIN incidents i ON i.rule_id = r.id AND i.opened_at >= ?
		WHERE r.kind = 'host_rebooted' GROUP BY i.dedup_key`, now.Add(-2*rebootWindow).Unix())
	return v, err
}
