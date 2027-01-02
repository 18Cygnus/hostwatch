package config

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/18cygnus/hostwatch/internal/ids"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const (
	MinRemindSeconds     = 300
	WakeRemindSeconds    = 1800
	DefaultRemindSeconds = 14400
)

const staleReading = 10 * time.Minute

const (
	RemovedOnPurpose  = "If you removed it on purpose, press Mark resolved."
	closedForGoneDisk = "(i.resolve_reason IS 'out_of_scope' AND i.lede LIKE '%" + ClosedUnreported + "')"
	mountOfKey        = "substr(i.dedup_key, nullif(instr(i.dedup_key, '|mount:'), 0) + 7)"
	mountLimit        = 40
)

const troubleColumns = `i.title, coalesce(i.host_name, ''), coalesce(i.check_name, ''), coalesce(i.metric_key, ''), i.rule_kind,
	coalesce(i.note, ''), coalesce((SELECT max(ts) FROM incident_events WHERE incident_id = i.id AND type = 'reopened' AND i.reopened_count > 0), i.opened_at),
	coalesce((SELECT meta_json ->> 'since' FROM incident_events WHERE incident_id = i.id AND type = 'opened' AND i.reopened_count = 0), 0),
	iif(` + mountOfKey + ` IS NULL,
		(SELECT CASE i.metric_key WHEN 'cpu' THEN cpu_pct WHEN 'disk' THEN disk_used_pct ELSE mem_avail_pct END FROM metrics.host_samples
			WHERE i.rule_kind = 'metric_threshold' AND host_id = i.host_id AND ts BETWEEN ?1 AND ?1 + 1200 ORDER BY ts DESC LIMIT 1),
		(SELECT used_pct FROM metrics.host_disks_1m WHERE i.rule_kind = 'metric_threshold' AND host_id = i.host_id
			AND mount = ` + mountOfKey + ` AND ts BETWEEN ?1 AND ?1 + 1200 ORDER BY ts DESC LIMIT 1)),
	coalesce(` + mountOfKey + `, ''), iif(` + closedForGoneDisk + `, i.lede, ''),
	coalesce((SELECT text FROM incident_events WHERE i.rule_kind = 'disk_forecast' AND i.resolve_reason IS 'recovered' AND incident_id = i.id
		AND type = 'recovered' ORDER BY rowid DESC LIMIT 1), '')`

type Trouble struct {
	Title, HostName, CheckName, Metric, Kind, Note, Mount, Gone, Eased string
	Since, Began                                                       int64
	Reading                                                            *float64
}

func (t *Trouble) columns() []any {
	return []any{&t.Title, &t.HostName, &t.CheckName, &t.Metric, &t.Kind, &t.Note, &t.Since, &t.Began, &t.Reading, &t.Mount, &t.Gone, &t.Eased}
}

var nouns = map[string]string{"cpu": "CPU", "disk": "disk", "mem_available": "memory", "tls_days_left": "certificate"}

func (t Trouble) Headline(over bool) string {
	noun := nouns[t.Metric]
	named := cmp.Or(t.CheckName, t.HostName) + " " + noun
	named += AfterName(t.Mount)
	switch {
	case over && t.Eased != "":
		return named + " is no longer filling up"
	case noun == "" || !over && t.Kind != "metric_threshold":
		return t.Title
	case over || t.Reading == nil:
		return named
	}
	value := strconv.FormatFloat(math.Round(*t.Reading*10)/10, 'f', -1, 64) + "%"
	if t.Metric == "mem_available" {
		return t.HostName + " has " + value + " memory available"
	}
	return named + " at " + value
}

func AfterName(mount string) string {
	if mount == "" || mount == "/" {
		return ""
	}
	if kept := []rune(mount); len(kept) > mountLimit {
		mount = "…" + string(kept[len(kept)-mountLimit+1:])
	}
	return " " + mount
}

func (t Trouble) StillTrue(detail string) string {
	counted := strings.LastIndex(detail, ", ")
	switch {
	case strings.HasSuffix(detail, RemovedOnPurpose):
	case t.Kind == "disk_forecast":
		return t.Note
	case t.Metric != "disk" && counted >= 0:
		return detail[:counted] + "."
	}
	return detail
}

type Subject struct {
	Trouble
	Status, Reason, Severity string
	Told                     string
	Urgency, Bound           string
	NotifyOnClear, RuleKnown bool
	Reminds, Acked           bool
	Unwatched                bool
	ResolvedAt, NotifiedAt   int64
	HostID, CheckID          *string
	HeldSince                int64
}

func Subjects(ctx context.Context, tx *sqlitex.Tx, now time.Time, incidentIDs []string) (map[string]Subject, error) {
	wanted, err := json.Marshal(incidentIDs)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT i.id, i.status, coalesce(i.resolve_reason, ''), i.severity, i.host_id, i.check_id, coalesce((SELECT group_concat(channel_id)
		FROM incident_events WHERE incident_id = i.id AND type IN ('notified', 'repeated')), ''), r.id IS NOT NULL,
		coalesce(r.urgency, ''), coalesce(r.notify_on_clear, 0), coalesce(r.remind_every_seconds > 0, 0),
		coalesce((SELECT group_concat(channel_id) FROM alert_rule_channels WHERE rule_id = i.rule_id), ''),
		coalesce(i.resolved_at, 0), coalesce(i.last_notified_at, 0), coalesce(i.held_since, 0), i.acked_at IS NOT NULL,
		EXISTS (SELECT 1 FROM disk_alerts_off WHERE host_id = i.host_id AND mount = `+mountOfKey+`) OR `+closedForOffDisk+`, `+troubleColumns+`
		FROM incidents i LEFT JOIN alert_rules r ON r.id = i.rule_id WHERE i.id IN (SELECT value FROM json_each(?2))`,
		now.Add(-staleReading).Unix(), string(wanted))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Subject{}
	for rows.Next() {
		var id string
		var s Subject
		if err := rows.Scan(append([]any{&id, &s.Status, &s.Reason, &s.Severity, &s.HostID, &s.CheckID, &s.Told, &s.RuleKnown, &s.Urgency,
			&s.NotifyOnClear, &s.Reminds, &s.Bound, &s.ResolvedAt, &s.NotifiedAt, &s.HeldSince, &s.Acked, &s.Unwatched}, s.columns()...)...); err != nil {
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

func AddWaitingEvent(ctx context.Context, tx *sqlitex.Tx, e DeliveryEvent) (bool, error) {
	var said bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM incident_events WHERE incident_id = ? AND channel_id = ?
		AND type = 'note' AND text GLOB '* waits for the DNS of *')`, e.IncidentID, e.ChannelID).Scan(&said); err != nil || said {
		return false, err
	}
	return true, AddDeliveryEvent(ctx, tx, e)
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

type Notifiable struct {
	Trouble
	ID, Status, Severity, Urgency, HostID, Runbook, Detail string
	CheckID                                                *string
	Threshold, Observed                                    *float64
	ResolvedAt, LastNotifiedAt, HeldSince, MutedUntil      int64
	NextRepeatAt                                           *int64
	RemindSeconds                                          int64
	NotifyOnClear, Untold                                  bool
	Channels, Told                                         []string
}

const (
	NoChannel    = "No channel to notify"
	Acknowledged = "the incident was acknowledged"
	DiskOff      = "alerts are off for this disk"
	RuleOff      = "the rule was switched off"
)

func Notifiables(ctx context.Context, tx *sqlitex.Tx, now time.Time, recoveredAfter int64) ([]Notifiable, error) {
	rows, err := tx.QueryContext(ctx, `SELECT i.id, i.status, i.severity, coalesce(r.urgency, i.urgency), coalesce(i.host_id, ''),
			i.runbook_snapshot, i.check_id, i.threshold, i.observed_value,
			coalesce(i.resolved_at, 0), coalesce(i.last_notified_at, 0), coalesce(i.held_since, 0), i.next_repeat_at,
			iif(i.rule_kind IN ('check_failing', 'disk_forecast') OR i.metric_key IN ('disk', 'backup_age', 's3_copy_age'), i.lede, ''),
			coalesce(iif(r.remind_every_seconds > 0, max(r.remind_every_seconds, ?3), 0), 0), coalesce(r.notify_on_clear, 0),
			i.reopened_count = 0 AND i.notify_count = 0 AND i.held_since IS NULL AND NOT EXISTS (SELECT 1 FROM incident_events e
				WHERE e.incident_id = i.id AND (e.type IN ('notified', 'repeated') OR e.type = 'note' AND e.text LIKE '%: ' || ?5 OR (e.type = 'notification_failed' OR e.text = ?4)
					AND e.ts > coalesce((SELECT restored_at FROM hub_settings), 0))),
			coalesce((SELECT max(iif(s.ended_at >= s.starts_at, min(s.ends_at, s.ended_at), s.ends_at)) FROM silences s WHERE i.held_since IS NOT NULL
				AND coalesce(s.incident_id, i.id) = i.id AND coalesce(s.rule_id, i.rule_id) IS i.rule_id AND coalesce(s.host_id, i.host_id) IS i.host_id), 0),
			(SELECT json_group_array(c.id) FROM alert_rule_channels a JOIN notification_channels c ON c.id = a.channel_id
				WHERE a.rule_id = i.rule_id AND c.enabled),
			(SELECT json_group_array(DISTINCT channel_id) FROM incident_events
				WHERE incident_id = i.id AND type IN ('notified', 'repeated') AND channel_id IS NOT NULL), `+troubleColumns+`
		FROM incidents i LEFT JOIN alert_rules r ON r.id = i.rule_id
		WHERE i.urgency <> 'log' AND (i.status IN ('open', 'ack')
			OR i.status = 'resolved' AND (i.resolve_reason = 'recovered' OR `+closedForGoneDisk+`) AND i.notify_count > 0 AND i.resolved_at > ?2
			OR i.status = 'resolved' AND i.held_since IS NOT NULL)
		ORDER BY i.opened_at, i.id`, now.Add(-staleReading).Unix(), recoveredAfter, MinRemindSeconds, NoChannel, Acknowledged)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Notifiable
	for rows.Next() {
		var n Notifiable
		var channels, told []byte
		if err := rows.Scan(append([]any{&n.ID, &n.Status, &n.Severity, &n.Urgency, &n.HostID, &n.Runbook, &n.CheckID, &n.Threshold, &n.Observed,
			&n.ResolvedAt, &n.LastNotifiedAt, &n.HeldSince, &n.NextRepeatAt, &n.Detail, &n.RemindSeconds, &n.NotifyOnClear, &n.Untold,
			&n.MutedUntil, &channels, &told}, n.columns()...)...); err != nil {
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

func (s NotifySettings) Zone() *time.Location {
	zone, err := time.LoadLocation(s.Timezone)
	if err != nil {
		return time.UTC
	}
	return zone
}

func (s NotifySettings) Stamp(at int64) string {
	return time.Unix(at, 0).In(s.Zone()).Format("2 Jan 15:04 MST")
}

func between(from, at, to string) bool {
	if from <= to {
		return from <= at && at < to
	}
	return at >= from || at < to
}

func (s NotifySettings) Quiet(now time.Time) bool {
	return s.QuietEnabled && between(s.QuietStart, now.In(s.Zone()).Format("15:04"), s.QuietEnd)
}

func (s NotifySettings) Hushed(now time.Time) bool {
	at := now.In(s.Zone()).Format("15:04")
	return s.Quiet(now) && s.DigestTime != at && !between(s.QuietStart, s.DigestTime, at)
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

func AlertedChannels(ctx context.Context, tx *sqlitex.Tx) (ids []string, err error) {
	var list []byte
	if err := tx.QueryRowContext(ctx, `SELECT json_group_array(id) FROM (SELECT c.id FROM notification_channels c
		WHERE c.enabled AND EXISTS (SELECT 1 FROM alert_rule_channels a JOIN alert_rules r ON r.id = a.rule_id
			WHERE a.channel_id = c.id AND r.enabled AND r.urgency IN ('wake', 'today')) ORDER BY c.id)`).Scan(&list); err != nil {
		return nil, err
	}
	return ids, json.Unmarshal(list, &ids)
}
