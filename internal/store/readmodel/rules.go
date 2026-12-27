package readmodel

import (
	"context"
	"database/sql"
	"slices"
	"time"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const (
	ruleWindow = 7 * 24 * time.Hour
	ruleSlot   = 6 * time.Hour
	ruleSlots  = int(ruleWindow / ruleSlot)
)

type FiringSubject struct {
	SubjectType string    `json:"subject_type"`
	SubjectID   *string   `json:"subject_id"`
	SubjectName string    `json:"subject_name"`
	Since       time.Time `json:"since"`
	Value       *float64  `json:"value"`
	IncidentID  string    `json:"incident_id"`
}

type HostRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type CheckRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type Suppressed struct {
	RuleID   string    `json:"rule_id"`
	RuleName string    `json:"rule_name"`
	Host     HostRef   `json:"host"`
	Check    *CheckRef `json:"check"`
	Reason   string    `json:"reason"`
}

type RuleStatus struct {
	State         string          `json:"state"`
	Health        string          `json:"health"`
	HealthMessage *string         `json:"health_message"`
	Firing        []FiringSubject `json:"firing"`
	MutedUntil    *time.Time      `json:"muted_until"`
	LastFiredAt   *time.Time      `json:"last_fired_at"`
	FiredSlots7d  []int           `json:"fired_slots_7d"`
	Suppressed    []Suppressed    `json:"suppressed"`
	NoData        []Silent        `json:"no_data,omitempty"`
	Pending       []Waiting       `json:"pending,omitempty"`
}

type Waiting struct {
	SubjectName string     `json:"subject_name"`
	AlertsAt    *time.Time `json:"alerts_at"`
}

type Silent struct {
	SubjectName string `json:"subject_name"`
	Reason      string `json:"reason"`
}

type Episode struct {
	SubjectType string     `json:"subject_type"`
	SubjectName string     `json:"subject_name"`
	StartedAt   time.Time  `json:"started_at"`
	EndedAt     *time.Time `json:"ended_at"`
	IncidentID  string     `json:"incident_id"`
}

type ruleIncident struct {
	ruleID   string
	open     bool
	subject  FiringSubject
	resolved *int64
}

func ruleIncidents(ctx context.Context, tx *sqlitex.Tx, ruleID string, now time.Time) (out []ruleIncident, err error) {
	err = each(ctx, tx, func(rows *sql.Rows) error {
		var i ruleIncident
		var opened int64
		s := &i.subject
		if err := rows.Scan(&i.ruleID, &s.IncidentID, &s.SubjectType, &s.SubjectID, &s.SubjectName, &i.open, &opened,
			&i.resolved, &s.Value); err != nil {
			return err
		}
		s.Since = time.Unix(opened, 0).UTC()
		out = append(out, i)
		return nil
	}, `SELECT i.rule_id, i.id, i.subject_type, CASE i.subject_type WHEN 'host' THEN i.host_id WHEN 'check' THEN i.check_id END,
			coalesce(CASE i.subject_type WHEN 'host' THEN i.host_name || coalesce(' ' || nullif(`+mountOfIncident+`, '/'), '') WHEN 'check' THEN i.check_name ELSE 'Hub' END, ''),
			i.status <> 'resolved', i.opened_at, i.resolved_at, i.observed_value
		FROM incidents i WHERE i.id IN (
			SELECT id FROM incidents WHERE status IN ('open', 'ack')
			UNION SELECT n.id FROM alert_rules r CROSS JOIN incidents n ON n.rule_id = r.id AND n.opened_at > ?2)
			AND i.rule_id IS NOT NULL AND (?1 = '' OR i.rule_id = ?1)
		ORDER BY i.opened_at DESC, i.id DESC`, ruleID, now.Add(-ruleWindow).Unix())
	return out, err
}

func firedSlots(incidents []ruleIncident, ruleID string, now time.Time) []int {
	out, since := []int{}, now.Add(-ruleWindow)
	for _, i := range incidents {
		if i.ruleID == ruleID && !i.subject.Since.Before(since) {
			out = append(out, min(int(i.subject.Since.Sub(since)/ruleSlot), ruleSlots-1))
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func RuleEpisodes(ctx context.Context, tx *sqlitex.Tx, ruleID string, now time.Time) ([]Episode, []int, error) {
	incidents, err := ruleIncidents(ctx, tx, ruleID, now)
	out := []Episode{}
	for _, i := range incidents {
		s := i.subject
		out = append(out, Episode{s.SubjectType, s.SubjectName, s.Since, UnixTime(i.resolved), s.IncidentID})
	}
	return out, firedSlots(incidents, ruleID, now), err
}

func RuleStatuses(ctx context.Context, tx *sqlitex.Tx, ruleID string, now time.Time) (map[string]*RuleStatus, error) {
	incidents, err := ruleIncidents(ctx, tx, ruleID, now)
	if err != nil {
		return nil, err
	}
	out := map[string]*RuleStatus{}
	err = each(ctx, tx, func(rows *sql.Rows) error {
		var id string
		var enabled bool
		var mutedUntil, lastFired *int64
		s := &RuleStatus{State: "ok", Firing: []FiringSubject{}, Suppressed: []Suppressed{}}
		if err := rows.Scan(&id, &enabled, &s.Health, &s.HealthMessage, &mutedUntil, &lastFired); err != nil {
			return err
		}
		s.MutedUntil, s.LastFiredAt = UnixTime(mutedUntil), UnixTime(lastFired)
		for _, i := range incidents {
			if i.ruleID == id && i.open {
				s.Firing = append(s.Firing, i.subject)
			}
		}
		s.FiredSlots7d = firedSlots(incidents, id, now)
		switch {
		case !enabled:
			s.State = "off"
		case s.MutedUntil != nil:
			s.State = "muted"
		case len(s.Firing) > 0:
			s.State = "firing"
		}
		out[id] = s
		return nil
	}, `SELECT r.id, r.enabled, r.health, r.health_message,
			(SELECT max(ends_at) FROM silences WHERE rule_id = r.id AND host_id IS NULL AND incident_id IS NULL
				AND ended_at IS NULL AND ends_at > ?2),
			(SELECT max(opened_at) FROM incidents WHERE rule_id = r.id)
		FROM alert_rules r WHERE ?1 = '' OR r.id = ?1`, ruleID, now.Unix())
	if err != nil {
		return nil, err
	}
	err = each(ctx, tx, func(rows *sql.Rows) error {
		var id string
		held := Suppressed{Reason: "host_offline"}
		var checkID, checkName *string
		if err := rows.Scan(&id, &held.RuleID, &held.RuleName, &held.Host.ID, &held.Host.Name, &checkID, &checkName); err != nil {
			return err
		}
		if checkID != nil {
			held.Check = &CheckRef{*checkID, *checkName}
		}
		if s := out[id]; s != nil {
			s.Suppressed = append(s.Suppressed, held)
		}
		return nil
	}, `SELECT i.rule_id, e.meta_json ->> 'rule_id', coalesce(e.meta_json ->> 'rule_name', ''), h.id, h.name, c.id, c.name
		FROM incidents i
		JOIN incident_events e ON e.incident_id = i.id AND e.type = 'held_back' AND e.meta_json ->> 'rule_id' IS NOT NULL
		JOIN hosts h ON h.id = e.meta_json ->> 'host_id'
		LEFT JOIN checks c ON c.id = e.meta_json ->> 'check_id'
		WHERE i.status IN ('open', 'ack') AND i.rule_kind = 'host_offline' AND i.rule_id IS NOT NULL AND (?1 = '' OR i.rule_id = ?1)
		ORDER BY h.name, 3, c.name, e.id`, ruleID)
	return out, err
}
