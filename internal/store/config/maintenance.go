package config

import (
	"context"
	"encoding/json/v2"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type Window struct {
	ID, Name, Kind, StartTime, Affects, CreatedBy, CreatedByName string
	StartsAt, EndsAt, Weekdays, Minutes                          int64
	Enabled                                                      bool
	CreatedAt, UpdatedAt                                         int64
}

func Windows(ctx context.Context, tx *sqlitex.Tx, id string, enabledOnly bool) ([]Window, error) {
	rows, err := tx.QueryContext(ctx, `SELECT w.id, w.name, w.kind, coalesce(w.start_time, ''), w.affects_json, coalesce(u.id, ''),
			coalesce(u.display_name, ''), coalesce(w.starts_at, 0), coalesce(w.ends_at, 0), coalesce(w.weekdays, 0),
			coalesce(w.duration_minutes, 0), w.enabled, w.created_at, w.updated_at
		FROM maintenance_windows w LEFT JOIN users u ON u.id = w.created_by
		WHERE (?1 = '' OR w.id = ?1) AND (w.enabled OR NOT ?2)`, id, enabledOnly)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Window
	for rows.Next() {
		var w Window
		if err := rows.Scan(&w.ID, &w.Name, &w.Kind, &w.StartTime, &w.Affects, &w.CreatedBy, &w.CreatedByName, &w.StartsAt, &w.EndsAt,
			&w.Weekdays, &w.Minutes, &w.Enabled, &w.CreatedAt, &w.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func SaveWindow(ctx context.Context, tx *sqlitex.Tx, w Window) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO maintenance_windows (id, name, kind, starts_at, ends_at, weekdays, start_time, duration_minutes,
			affects_json, enabled, created_by, created_at, updated_at)
		VALUES (?1, ?2, ?3, nullif(?4, 0), nullif(?5, 0), nullif(?6, 0), nullif(?7, ''), nullif(?8, 0), ?9, ?10, nullif(?11, ''), ?12, ?13)
		ON CONFLICT (id) DO UPDATE SET name = ?2, kind = ?3, starts_at = nullif(?4, 0), ends_at = nullif(?5, 0), weekdays = nullif(?6, 0),
			start_time = nullif(?7, ''), duration_minutes = nullif(?8, 0), affects_json = ?9, enabled = ?10, updated_at = ?13`,
		w.ID, w.Name, w.Kind, w.StartsAt, w.EndsAt, w.Weekdays, w.StartTime, w.Minutes, w.Affects, w.Enabled, w.CreatedBy, w.CreatedAt, w.UpdatedAt)
	return err
}

func DeleteWindow(ctx context.Context, tx *sqlitex.Tx, id string) error {
	gone, err := changedOne(tx.ExecContext(ctx, "DELETE FROM maintenance_windows WHERE id = ?", id))
	if err == nil && !gone {
		err = ErrNotFound
	}
	return err
}

type Target struct {
	IncidentID, RuleID, HostID, GroupID string
}

func Targets(ctx context.Context, tx *sqlitex.Tx, incidentIDs []string) ([]Target, error) {
	wanted, err := json.Marshal(incidentIDs)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT i.id, coalesce(i.rule_id, ''), coalesce(i.host_id, ''),
			coalesce(iif(i.subject_type = 'check', (SELECT group_id FROM checks WHERE id = i.check_id),
				(SELECT group_id FROM hosts WHERE id = i.host_id)), '')
		FROM json_each(?) j CROSS JOIN incidents i ON i.id = j.value`, string(wanted))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Target
	for rows.Next() {
		var t Target
		if err := rows.Scan(&t.IncidentID, &t.RuleID, &t.HostID, &t.GroupID); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func CheckRules(ctx context.Context, tx *sqlitex.Tx) ([]string, error) {
	return column(ctx, tx, "SELECT id FROM alert_rules WHERE kind = 'check_failing'")
}

func MarkMaintenance(ctx context.Context, tx *sqlitex.Tx, incidentID string) error {
	_, err := tx.ExecContext(ctx, "UPDATE incidents SET in_maintenance = 1 WHERE id = ?", incidentID)
	return err
}
