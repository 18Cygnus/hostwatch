package readmodel

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"strconv"
	"time"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const RebootWindow = time.Hour

type EngineHost struct {
	ID, Name, GroupID string
	Paused, Seen      bool
	CreatedAt         int64
	LastHeard         int64
	IntervalSeconds   int
	Latest            *Latest
	Rebooted          bool
	Address           string
}

type EngineCheck struct {
	ID, Name, GroupID, HostID string
	Target, Error             string
	Paused, Ran, HTTPS        bool
	Failures, Successes       int
	IntervalSeconds           int
	RanAt                     int64
	StatusCode                int
	CertDays                  *int
	CertNotAfter              *int64
	FailingSince              int64
}

var reasons = map[string]string{
	"timeout":      "no answer in time",
	"dns":          "the name was not found",
	"refused":      "the connection was refused",
	"unreachable":  "the address could not be reached",
	"tls":          "the secure connection failed",
	"cert_expired": "the certificate has expired",
	"status":       "unexpected status",
	"keyword":      "the keyword was not in the page",
	"blocked":      "the hub does not connect to this address",
	"internal":     "the hub could not run the check",
}

func Reason(code string, status int) string {
	why := cmp.Or(reasons[code], "it failed")
	if code == "status" && status > 0 {
		why += " " + strconv.Itoa(status)
	}
	return why
}

type EngineIncident struct {
	ID, Key, RuleID, Kind, HostID, Urgency, Severity, Metric, Status string
	OpenedAt, Began                                                  int64
	Title, CheckName, Lede                                           string
}

type Held struct{ IncidentID, RuleID, HostID, CheckID string }

type EngineView struct {
	Hosts                        []EngineHost
	Checks                       []EngineCheck
	Incidents                    []EngineIncident
	Held                         map[Held]bool
	Unwatched                    map[string]bool
	Reopened                     map[string]int64
	Reboots                      map[string]int64
	MutedRules                   map[string]bool
	IntervalSeconds, GraceFactor int
	RestoredAt, RestoreGrace     int64
	HubCreatedAt, LastBackupAt   int64
	S3On, S3Fresh                bool
	S3Since                      int64
	LastBackupError, S3Failure   string
	Timezone                     string
}

func ReadEngine(ctx context.Context, tx *sqlitex.Tx, now time.Time, uptimes map[string]int64) (v EngineView, err error) {
	if err = tx.QueryRowContext(ctx, `SELECT h.agent_interval_seconds, h.startup_grace_intervals, coalesce(h.restored_at, 0),
			h.restore_grace_seconds, h.created_at, coalesce(b.last_success_at, 0), h.timezone, b.s3_enabled, iif(b.s3_enabled, `+s3Fresh+`, FALSE),
			iif(b.s3_enabled, `+s3Clock+`, 0), `+lastBackupError+`, iif(b.s3_enabled, `+s3Failure+`, '') FROM hub_settings h JOIN backup_settings b ON b.id = h.id`, sql.Named("now", now.Unix())).
		Scan(&v.IntervalSeconds, &v.GraceFactor, &v.RestoredAt, &v.RestoreGrace, &v.HubCreatedAt, &v.LastBackupAt, &v.Timezone, &v.S3On,
			&v.S3Fresh, &v.S3Since, &v.LastBackupError, &v.S3Failure); err != nil {
		return v, err
	}
	low, err := json.Marshal(uptimes)
	if err != nil {
		return v, err
	}
	if err = each(ctx, tx, func(rows *sql.Rows) error {
		var h EngineHost
		if err := rows.Scan(&h.ID, &h.Name, &h.GroupID, &h.Paused, &h.CreatedAt, &h.Seen, &h.IntervalSeconds, &h.Rebooted, &h.LastHeard, &h.Address); err != nil {
			return err
		}
		v.Hosts = append(v.Hosts, h)
		return nil
	}, `SELECT h.id, h.name, h.group_id, h.paused_at IS NOT NULL, h.created_at, p.first_seen_at IS NOT NULL,
			coalesce(p.reported_interval_seconds, ?1),
			EXISTS (SELECT 1 FROM json_each(?2) CROSS JOIN metrics.host_samples o
				WHERE json_each.key = h.id AND o.host_id = h.id AND o.uptime_seconds > json_each.value),
			coalesce(iif(p.first_seen_at IS NOT NULL, p.last_seen_at), 0), coalesce(p.last_remote_ip, '')
		FROM hosts h LEFT JOIN metrics.host_presence p ON p.host_id = h.id`,
		v.IntervalSeconds, string(low)); err != nil {
		return v, err
	}
	if err = each(ctx, tx, func(rows *sql.Rows) error {
		var c EngineCheck
		if err := rows.Scan(&c.ID, &c.Name, &c.GroupID, &c.HostID, &c.Paused, &c.HTTPS, &c.RanAt, &c.Failures, &c.Successes, &c.CertDays,
			&c.Target, &c.Error, &c.StatusCode, &c.CertNotAfter, &c.FailingSince, &c.IntervalSeconds); err != nil {
			return err
		}
		c.Ran = c.RanAt > 0
		v.Checks = append(v.Checks, c)
		return nil
	}, `SELECT c.id, c.name, c.group_id, coalesce(c.host_id, ''), c.paused_at IS NOT NULL, c.type = 'http' AND c.target GLOB 'https://*',
			coalesce(s.last_result_at, 0),
			coalesce(s.consecutive_failures, 0), coalesce(s.consecutive_successes, 0), s.tls_days_left, c.target, coalesce(s.last_error, ''),
			iif(s.last_error = 'status', coalesce((SELECT status_code FROM metrics.check_results WHERE check_id = c.id AND probe = 'hub'
				AND error = 'status' AND trigger = 'scheduled' ORDER BY ts DESC LIMIT 1), 0), 0), s.tls_not_after,
			coalesce(iif(s.state = 'crit' AND s.state_since >= c.updated_at, s.state_since), 0), c.interval_seconds
		FROM checks c LEFT JOIN metrics.check_state s ON s.check_id = c.id`); err != nil {
		return v, err
	}
	if err = each(ctx, tx, func(rows *sql.Rows) error {
		var i EngineIncident
		if err := rows.Scan(&i.ID, &i.Key, &i.RuleID, &i.Kind, &i.HostID, &i.Urgency, &i.Severity, &i.Metric, &i.Status, &i.OpenedAt, &i.Title, &i.CheckName, &i.Lede, &i.Began); err != nil {
			return err
		}
		v.Incidents = append(v.Incidents, i)
		return nil
	}, `SELECT id, dedup_key, coalesce(rule_id, ''), rule_kind, coalesce(host_id, ''), urgency, severity, coalesce(metric_key, ''), status, opened_at, title, coalesce(check_name, ''), lede,
			coalesce((SELECT meta_json ->> 'since' FROM incident_events WHERE incident_id = incidents.id AND type = 'opened'), 0)
			FROM incidents WHERE status IN ('open', 'ack')
		UNION ALL SELECT id, dedup_key, coalesce(rule_id, ''), rule_kind, coalesce(host_id, ''), urgency, severity, coalesce(metric_key, ''), status, opened_at, title, coalesce(check_name, ''), lede, 0
			FROM incidents INDEXED BY idx_incidents_latch WHERE manual_latch = 1 AND status = 'resolved'
		ORDER BY opened_at, id`); err != nil {
		return v, err
	}
	if v.Unwatched, err = unwatched(ctx, tx, ""); err != nil {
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
		WHERE i.status IN ('open', 'ack') AND i.rule_kind = 'host_offline'`); err != nil {
		return v, err
	}
	v.Reopened = map[string]int64{}
	if err = each(ctx, tx, func(rows *sql.Rows) error {
		var id string
		var at int64
		if err := rows.Scan(&id, &at); err != nil {
			return err
		}
		v.Reopened[id] = at
		return nil
	}, `SELECT i.id, e.ts FROM incidents i JOIN incident_events e ON e.incident_id = i.id AND e.type = 'reopened'
		WHERE i.status IN ('open', 'ack') AND i.reopened_count > 0 ORDER BY e.rowid`); err != nil {
		return v, err
	}
	v.MutedRules = map[string]bool{}
	if err = each(ctx, tx, func(rows *sql.Rows) error {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		v.MutedRules[id] = true
		return nil
	}, `SELECT rule_id FROM silences WHERE rule_id IS NOT NULL AND host_id IS NULL AND incident_id IS NULL
		AND ended_at IS NULL AND ends_at > ?1`, now.Unix()); err != nil {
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
		WHERE r.kind = 'host_rebooted' GROUP BY i.dedup_key`, now.Add(-2*RebootWindow).Unix())
	return v, err
}

func ReadSubjects(ctx context.Context, tx *sqlitex.Tx, hostID, checkID *string) (v EngineView, err error) {
	if err = each(ctx, tx, func(rows *sql.Rows) error {
		var h EngineHost
		if err := rows.Scan(&h.ID, &h.GroupID, &h.Paused); err != nil {
			return err
		}
		v.Hosts = append(v.Hosts, h)
		return nil
	}, "SELECT id, group_id, paused_at IS NOT NULL FROM hosts WHERE id = ?", hostID); err != nil {
		return v, err
	}
	err = each(ctx, tx, func(rows *sql.Rows) error {
		var c EngineCheck
		if err := rows.Scan(&c.ID, &c.GroupID, &c.HostID, &c.Paused, &c.HTTPS); err != nil {
			return err
		}
		v.Checks = append(v.Checks, c)
		return nil
	}, `SELECT id, group_id, coalesce(host_id, ''), paused_at IS NOT NULL, type = 'http' AND target GLOB 'https://*'
		FROM checks WHERE id = ?`, checkID)
	if err == nil {
		err = tx.QueryRowContext(ctx, "SELECT s3_enabled FROM backup_settings WHERE id = 1").Scan(&v.S3On)
	}
	if err == nil && hostID != nil {
		v.Unwatched, err = unwatched(ctx, tx, *hostID)
	}
	return v, err
}

func unwatched(ctx context.Context, tx *sqlitex.Tx, hostID string) (map[string]bool, error) {
	out := map[string]bool{}
	err := each(ctx, tx, func(rows *sql.Rows) error {
		var key string
		if err := rows.Scan(&key); err != nil {
			return err
		}
		out[key] = true
		return nil
	}, "SELECT host_id || '|mount:' || mount FROM disk_alerts_off WHERE ?1 = '' OR host_id = ?1", hostID)
	return out, err
}
