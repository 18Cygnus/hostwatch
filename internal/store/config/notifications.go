package config

import (
	"context"
	"encoding/json/v2"
	"time"

	"github.com/18cygnus/hostwatch/internal/ids"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const (
	MinRemindSeconds     = 300
	WakeRemindSeconds    = 1800
	DefaultRemindSeconds = 14400
)

type Subject struct {
	Status, Reason, Severity string
	Kind                     string
	Told                     string
	Urgency, Bound           string
	NotifyOnClear, RuleKnown bool
	Reminds                  bool
	ResolvedAt, NotifiedAt   int64
	Gone                     string
	HostID, CheckID          *string
	HeldSince                int64
}

func Subjects(ctx context.Context, tx *sqlitex.Tx, incidentIDs []string) (map[string]Subject, error) {
	wanted, err := json.Marshal(incidentIDs)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT i.id, i.status, coalesce(i.resolve_reason, ''), i.severity, i.rule_kind, i.host_id, i.check_id, coalesce((SELECT group_concat(channel_id)
		FROM incident_events WHERE incident_id = i.id AND type IN ('notified', 'repeated')), ''), r.id IS NOT NULL,
		coalesce(r.urgency, ''), coalesce(r.notify_on_clear, 0), coalesce(r.remind_every_seconds > 0, 0),
		coalesce((SELECT group_concat(channel_id) FROM alert_rule_channels WHERE rule_id = i.rule_id), ''),
		coalesce(i.resolved_at, 0), coalesce(i.last_notified_at, 0), coalesce(i.held_since, 0), iif(`+closedForGoneDisk+`, i.lede, '')
		FROM incidents i LEFT JOIN alert_rules r ON r.id = i.rule_id WHERE i.id IN (SELECT value FROM json_each(?))`, string(wanted))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Subject{}
	for rows.Next() {
		var id string
		var s Subject
		if err := rows.Scan(&id, &s.Status, &s.Reason, &s.Severity, &s.Kind, &s.HostID, &s.CheckID, &s.Told, &s.RuleKnown, &s.Urgency, &s.NotifyOnClear, &s.Reminds, &s.Bound,
			&s.ResolvedAt, &s.NotifiedAt, &s.HeldSince, &s.Gone); err != nil {
			return nil, err
		}
		out[id] = s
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
		next_repeat_at = (SELECT ?2 + max(remind_every_seconds, ?3) FROM alert_rules
			WHERE id = incidents.rule_id AND remind_every_seconds > 0 AND incidents.status = 'open')
		WHERE id = ?1`, incidentID, now, MinRemindSeconds)
	return err
}

func RecordChannelDelivery(ctx context.Context, tx *sqlitex.Tx, channelID, failure string, now int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE notification_channels SET last_success_at = iif(?2 = '', ?3, last_success_at),
		last_error = nullif(?2, ''), last_error_at = iif(?2 = '', NULL, ?3) WHERE id = ?1`, channelID, failure, now)
	return err
}

const closedForGoneDisk = "(i.resolve_reason IS 'out_of_scope' AND i.lede LIKE '%" + ClosedUnreported + "')"

type Notifiable struct {
	ID, Status, Severity, Urgency, Title, HostID, HostName, Metric, Runbook string
	Detail, CheckName, Mount                                                string
	Gone                                                                    bool
	CheckID                                                                 *string
	Threshold, Observed                                                     *float64
	Since, ResolvedAt, LastNotifiedAt, HeldSince                            int64
	NextRepeatAt                                                            *int64
	RemindSeconds                                                           int64
	NotifyOnClear, Untold, Offline                                          bool
	Channels, Told                                                          []string
}

func Notifiables(ctx context.Context, tx *sqlitex.Tx, recoveredAfter int64) ([]Notifiable, error) {
	rows, err := tx.QueryContext(ctx, `SELECT i.id, i.status, i.severity, coalesce(r.urgency, i.urgency), i.title, coalesce(i.host_id, ''),
			coalesce(i.host_name, ''), coalesce(i.metric_key, ''), i.runbook_snapshot, i.check_id, i.threshold, i.observed_value,
			coalesce((SELECT max(ts) FROM incident_events WHERE incident_id = i.id AND type = 'reopened' AND i.reopened_count > 0), i.opened_at),
			coalesce(i.resolved_at, 0), coalesce(i.last_notified_at, 0), coalesce(i.held_since, 0), i.next_repeat_at, iif(i.rule_kind IN ('check_failing', 'disk_forecast') OR i.metric_key = 'disk', i.lede, ''), coalesce(i.check_name, ''),
			coalesce(iif(r.remind_every_seconds > 0, max(r.remind_every_seconds, ?2), 0), 0), coalesce(r.notify_on_clear, 0),
			i.reopened_count = 0 AND i.notify_count = 0 AND i.held_since IS NULL AND NOT EXISTS (SELECT 1 FROM incident_events e
				WHERE e.incident_id = i.id AND (e.type IN ('notified', 'repeated') OR e.type IN ('notification_failed', 'note')
					AND e.meta_json ->> 'disk' IS NULL AND e.ts > coalesce((SELECT restored_at FROM hub_settings), 0))),
			(SELECT json_group_array(c.id) FROM alert_rule_channels a JOIN notification_channels c ON c.id = a.channel_id
				WHERE a.rule_id = i.rule_id AND c.enabled),
			(SELECT json_group_array(DISTINCT channel_id) FROM incident_events
				WHERE incident_id = i.id AND type IN ('notified', 'repeated') AND channel_id IS NOT NULL), i.rule_kind = 'host_offline',
			coalesce(substr(i.dedup_key, nullif(instr(i.dedup_key, '|mount:'), 0) + 7), ''), `+closedForGoneDisk+`
		FROM incidents i LEFT JOIN alert_rules r ON r.id = i.rule_id
		WHERE i.urgency <> 'log' AND (i.status IN ('open', 'ack')
			OR i.status = 'resolved' AND (i.resolve_reason = 'recovered' OR `+closedForGoneDisk+`) AND i.notify_count > 0 AND i.resolved_at > ?1
			OR i.status = 'resolved' AND i.held_since IS NOT NULL)
		ORDER BY i.opened_at, i.id`, recoveredAfter, MinRemindSeconds)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Notifiable
	for rows.Next() {
		var n Notifiable
		var channels, told []byte
		if err := rows.Scan(&n.ID, &n.Status, &n.Severity, &n.Urgency, &n.Title, &n.HostID, &n.HostName, &n.Metric, &n.Runbook, &n.CheckID,
			&n.Threshold, &n.Observed, &n.Since, &n.ResolvedAt, &n.LastNotifiedAt, &n.HeldSince, &n.NextRepeatAt, &n.Detail, &n.CheckName, &n.RemindSeconds, &n.NotifyOnClear,
			&n.Untold, &channels, &told, &n.Offline, &n.Mount, &n.Gone); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(channels, &n.Channels); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(told, &n.Told); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func ScheduleReminder(ctx context.Context, tx *sqlitex.Tx, incidentID string, was, next *int64) error {
	_, err := tx.ExecContext(ctx, "UPDATE incidents SET next_repeat_at = ?3 WHERE id = ?1 AND status = 'open' AND next_repeat_at IS ?2",
		incidentID, was, next)
	return err
}

type NotifySettings struct {
	PublicURL, Timezone              string
	QuietStart, QuietEnd, DigestTime string
	QuietEnabled                     bool
	GroupWait, GroupInterval         time.Duration
	RestoredAt, RestoreGrace         int64
}

func (s NotifySettings) Settling(at int64) bool {
	since := at - s.RestoredAt
	return max(since, -since) < s.RestoreGrace
}

func ReadNotifySettings(ctx context.Context, tx *sqlitex.Tx) (s NotifySettings, err error) {
	var wait, interval int64
	err = tx.QueryRowContext(ctx, `SELECT coalesce(public_url, ''), timezone, group_wait_seconds, group_interval_seconds,
		quiet_enabled, quiet_start, quiet_end, digest_time, coalesce(restored_at, 0), restore_grace_seconds FROM hub_settings`).
		Scan(&s.PublicURL, &s.Timezone, &wait, &interval, &s.QuietEnabled, &s.QuietStart, &s.QuietEnd, &s.DigestTime, &s.RestoredAt, &s.RestoreGrace)
	s.GroupWait, s.GroupInterval = time.Duration(wait)*time.Second, time.Duration(interval)*time.Second
	return s, err
}

func NoCheckPasses(ctx context.Context, tx *sqlitex.Tx) (none bool, err error) {
	return none, tx.QueryRowContext(ctx, `SELECT NOT EXISTS (SELECT 1 FROM checks c JOIN metrics.check_state s ON s.check_id = c.id
		WHERE c.paused_at IS NULL AND s.consecutive_successes > 0)`).Scan(&none)
}
