package config

import (
	"context"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type AlertRule struct {
	ID, PresetKey, Name, Kind, Urgency           string
	Enabled, System, Safety                      bool
	ScopeType, ScopeID, ParamsJSON               string
	ForSeconds, RemindEverySeconds               int
	NotifyOnClear, IgnoreNoData                  bool
	Runbook, Health, HealthMessage, LastEditorID string
	CreatedAt, UpdatedAt                         int64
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

func SaveAlertRule(ctx context.Context, tx *sqlitex.Tx, r AlertRule) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO alert_rules (id, preset_key, name, kind, urgency, enabled, is_system, safety,
			scope_type, scope_id, params_json, for_seconds, remind_every_seconds, notify_on_clear, ignore_no_data,
			runbook, health, health_message, created_by, created_at, updated_by, updated_at)
		VALUES (?1, nullif(?2, ''), ?3, ?4, ?5, ?6, ?7, ?8, ?9, nullif(?10, ''), ?11, ?12, ?13, ?14, ?15, ?16, ?17, nullif(?18, ''),
			nullif(?19, ''), ?20, nullif(?19, ''), ?21)
		ON CONFLICT (id) DO UPDATE SET name = ?3, urgency = ?5, enabled = ?6, scope_type = ?9, scope_id = nullif(?10, ''),
			params_json = ?11, for_seconds = ?12, remind_every_seconds = ?13, notify_on_clear = ?14, ignore_no_data = ?15,
			runbook = ?16, health = ?17, health_message = nullif(?18, ''), updated_by = nullif(?19, ''), updated_at = ?21`,
		r.ID, r.PresetKey, r.Name, r.Kind, r.Urgency, r.Enabled, r.System, r.Safety, r.ScopeType, r.ScopeID, r.ParamsJSON,
		r.ForSeconds, r.RemindEverySeconds, r.NotifyOnClear, r.IgnoreNoData, r.Runbook, r.Health, r.HealthMessage,
		r.LastEditorID, r.CreatedAt, r.UpdatedAt)
	return err
}

func DeleteAlertRule(ctx context.Context, tx *sqlitex.Tx, id string) error {
	_, err := tx.ExecContext(ctx, "DELETE FROM alert_rules WHERE id = ?", id)
	return err
}

func ScopeExists(ctx context.Context, tx *sqlitex.Tx, scope, id string) (found bool, err error) {
	query := map[string]string{
		"group":    "SELECT EXISTS (SELECT 1 FROM groups WHERE id = ?)",
		"host":     "SELECT EXISTS (SELECT 1 FROM hosts WHERE id = ?)",
		"check":    "SELECT EXISTS (SELECT 1 FROM checks WHERE id = ?)",
		"rule":     "SELECT EXISTS (SELECT 1 FROM alert_rules WHERE id = ?)",
		"incident": "SELECT EXISTS (SELECT 1 FROM incidents WHERE id = ?)",
	}[scope]
	return found, tx.QueryRowContext(ctx, query, id).Scan(&found)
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

func ChannelIDs(ctx context.Context, tx *sqlitex.Tx) ([]string, error) {
	return column(ctx, tx, "SELECT id FROM notification_channels")
}

func DefaultChannels(ctx context.Context, tx *sqlitex.Tx, urgency string) ([]string, error) {
	return column(ctx, tx, `SELECT c.id FROM notification_channels c
		WHERE EXISTS (SELECT 1 FROM json_each(c.default_urgencies) WHERE value = ?)`, urgency)
}

func BindRuleChannels(ctx context.Context, tx *sqlitex.Tx, ruleID string, channels []string, now int64) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM alert_rule_channels WHERE rule_id = ?", ruleID); err != nil {
		return err
	}
	for _, channel := range channels {
		if _, err := tx.ExecContext(ctx, "INSERT INTO alert_rule_channels (rule_id, channel_id, created_at) VALUES (?, ?, ?)",
			ruleID, channel, now); err != nil {
			return err
		}
	}
	return nil
}
