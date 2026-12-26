package config

import (
	"context"
	"encoding/json/v2"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type Channel struct {
	ID, Name, Type, Summary           string
	ConfigEnc                         []byte
	KeyID, LastError                  string
	NeedsReentry, Enabled             bool
	Hints                             map[string]string
	DefaultUrgencies                  []string
	LastTestAt, LastSuccessAt         int64
	LastErrorAt, CreatedAt, UpdatedAt int64
	LastTestOK                        *bool
	CreatedBy                         string
	Rules                             int
	Wakes                             bool
}

func Channels(ctx context.Context, tx *sqlitex.Tx, id string) ([]Channel, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, name, type, summary, config_enc, coalesce(key_id, ''), coalesce(last_error, ''),
		needs_reentry, enabled, secret_hints_json, default_urgencies, coalesce(last_test_at, 0), coalesce(last_success_at, 0),
		coalesce(last_error_at, 0), created_at, updated_at, last_test_ok,
		(SELECT count(*) FROM alert_rule_channels WHERE channel_id = c.id),
		EXISTS (SELECT 1 FROM alert_rule_channels a JOIN alert_rules r ON r.id = a.rule_id WHERE a.channel_id = c.id AND r.urgency = 'wake')
		FROM notification_channels c WHERE ?1 = '' OR id = ?1`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Channel
	for rows.Next() {
		var c Channel
		var hints, urgencies []byte
		if err := rows.Scan(&c.ID, &c.Name, &c.Type, &c.Summary, &c.ConfigEnc, &c.KeyID, &c.LastError, &c.NeedsReentry, &c.Enabled,
			&hints, &urgencies, &c.LastTestAt, &c.LastSuccessAt, &c.LastErrorAt, &c.CreatedAt, &c.UpdatedAt, &c.LastTestOK,
			&c.Rules, &c.Wakes); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(hints, &c.Hints); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(urgencies, &c.DefaultUrgencies); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func EveryChannelUnreadable(ctx context.Context, tx *sqlitex.Tx) (every bool, err error) {
	return every, tx.QueryRowContext(ctx, "SELECT count(*) > 0 AND min(needs_reentry) FROM notification_channels WHERE enabled").Scan(&every)
}

func SaveChannel(ctx context.Context, tx *sqlitex.Tx, c Channel) error {
	hints, err := json.Marshal(c.Hints, json.Deterministic(true))
	if err != nil {
		return err
	}
	urgencies, err := json.Marshal(c.DefaultUrgencies)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO notification_channels (id, name, type, config_enc, key_id, needs_reentry, summary,
			secret_hints_json, enabled, default_urgencies, created_by, created_at, updated_at)
		VALUES (?1, ?2, ?3, ?4, nullif(?5, ''), ?6, ?7, ?8, ?9, ?10, nullif(?11, ''), ?12, ?13)
		ON CONFLICT (id) DO UPDATE SET name = ?2, config_enc = ?4, key_id = nullif(?5, ''), needs_reentry = ?6, summary = ?7,
			secret_hints_json = ?8, enabled = ?9, default_urgencies = ?10, updated_at = ?13,
			last_test_at = iif(config_enc IS ?4, last_test_at, NULL), last_test_ok = iif(config_enc IS ?4, last_test_ok, NULL),
			last_error = iif(config_enc IS ?4, last_error, NULL), last_error_at = iif(config_enc IS ?4, last_error_at, NULL)`,
		c.ID, c.Name, c.Type, c.ConfigEnc, c.KeyID, c.NeedsReentry, c.Summary, string(hints), c.Enabled, string(urgencies),
		c.CreatedBy, c.CreatedAt, c.UpdatedAt)
	return err
}

func DeleteChannel(ctx context.Context, tx *sqlitex.Tx, id string) error {
	_, err := tx.ExecContext(ctx, "DELETE FROM notification_channels WHERE id = ?", id)
	return err
}

func BindUrgencies(ctx context.Context, tx *sqlitex.Tx, channelID string, urgencies []string, now int64) (ruleIDs []string, err error) {
	wanted, err := json.Marshal(urgencies)
	if err != nil {
		return nil, err
	}
	return column(ctx, tx, `INSERT INTO alert_rule_channels (rule_id, channel_id, created_at)
		SELECT id, ?1, ?2 FROM alert_rules WHERE urgency IN (SELECT value FROM json_each(?3))
		ON CONFLICT DO NOTHING RETURNING rule_id`, channelID, now, string(wanted))
}

type BoundRule struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Urgency     string `json:"urgency"`
	LeftWithout bool   `json:"left_without_channel"`
}

func ChannelRules(ctx context.Context, tx *sqlitex.Tx, channelID string) ([]BoundRule, error) {
	rows, err := tx.QueryContext(ctx, `SELECT r.id, r.name, r.urgency,
		NOT EXISTS (SELECT 1 FROM alert_rule_channels o WHERE o.rule_id = r.id AND o.channel_id <> a.channel_id)
		FROM alert_rule_channels a JOIN alert_rules r ON r.id = a.rule_id WHERE a.channel_id = ? ORDER BY r.name, r.id`, channelID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BoundRule{}
	for rows.Next() {
		var r BoundRule
		if err := rows.Scan(&r.ID, &r.Name, &r.Urgency, &r.LeftWithout); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func RecordChannelTest(ctx context.Context, tx *sqlitex.Tx, tested Channel, failure string, now int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE notification_channels SET last_test_at = ?2, last_test_ok = ?3 = '',
		last_success_at = iif(?3 = '', ?2, last_success_at), last_error = nullif(?3, ''), last_error_at = iif(?3 = '', NULL, ?2)
		WHERE id = ?1 AND config_enc = ?4`, tested.ID, now, failure, tested.ConfigEnc)
	return err
}

func AllowPrivateTargets(ctx context.Context, r *sqlitex.Reader) (allowed bool, err error) {
	err = r.Do(ctx, func(tx *sqlitex.Tx) error {
		return tx.QueryRowContext(ctx, "SELECT allow_private_targets FROM hub_settings").Scan(&allowed)
	})
	return allowed, err
}
