package config

import (
	"context"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type AlertRule struct {
	ID, PresetKey, Name, Kind, Urgency string
	Enabled, System, Safety            bool
	ScopeType, ScopeID, ParamsJSON     string
	ForSeconds, RemindEverySeconds     int
	NotifyOnClear, IgnoreNoData        bool
	Runbook, Health, HealthMessage     string
	CreatedAt, UpdatedAt               int64
}

type RuleChannel struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
}

func AlertRules(ctx context.Context, tx *sqlitex.Tx, id string) ([]AlertRule, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, coalesce(preset_key, ''), name, kind, urgency, enabled, is_system, safety,
		scope_type, coalesce(scope_id, ''), params_json, for_seconds, remind_every_seconds, notify_on_clear, ignore_no_data,
		runbook, health, coalesce(health_message, ''), created_at, updated_at FROM alert_rules WHERE ?1 = '' OR id = ?1`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AlertRule
	for rows.Next() {
		var r AlertRule
		if err := rows.Scan(&r.ID, &r.PresetKey, &r.Name, &r.Kind, &r.Urgency, &r.Enabled, &r.System, &r.Safety,
			&r.ScopeType, &r.ScopeID, &r.ParamsJSON, &r.ForSeconds, &r.RemindEverySeconds, &r.NotifyOnClear, &r.IgnoreNoData,
			&r.Runbook, &r.Health, &r.HealthMessage, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func RuleChannels(ctx context.Context, tx *sqlitex.Tx, ruleID string) (map[string][]RuleChannel, error) {
	rows, err := tx.QueryContext(ctx, `SELECT a.rule_id, c.id, c.name, c.type FROM alert_rule_channels a
		JOIN notification_channels c ON c.id = a.channel_id WHERE ?1 = '' OR a.rule_id = ?1 ORDER BY c.name`, ruleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]RuleChannel{}
	for rows.Next() {
		var rule string
		var c RuleChannel
		if err := rows.Scan(&rule, &c.ID, &c.Name, &c.Type); err != nil {
			return nil, err
		}
		out[rule] = append(out[rule], c)
	}
	return out, rows.Err()
}
