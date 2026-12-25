package config

import (
	"context"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const purgeRows = 500

type Retention struct {
	Timezone                                                           string
	SampleHours, DiskPointHours                                        int64
	MinuteRollupDays, HourRollupDays, CheckResultDays, CheckRollupDays int64
	EventDays, AuditDays, IncidentDays                                 int64
}

func ReadRetention(ctx context.Context, r *sqlitex.Reader) (s Retention, err error) {
	err = r.Do(ctx, func(tx *sqlitex.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT timezone, retention_samples_hours, retention_disk_points_hours, retention_rollup_1m_days,
			retention_rollup_1h_days, retention_check_results_days, retention_check_rollups_days, retention_events_days,
			retention_audit_days, retention_incident_days FROM hub_settings`).
			Scan(&s.Timezone, &s.SampleHours, &s.DiskPointHours, &s.MinuteRollupDays, &s.HourRollupDays,
				&s.CheckResultDays, &s.CheckRollupDays, &s.EventDays, &s.AuditDays, &s.IncidentDays)
	})
	return s, err
}

func IDs(ctx context.Context, r *sqlitex.Reader) (hosts, checks []string, err error) {
	err = r.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		if hosts, err = column(ctx, tx, "SELECT id FROM hosts"); err != nil {
			return err
		}
		checks, err = column(ctx, tx, "SELECT id FROM checks")
		return err
	})
	return hosts, checks, err
}

func column(ctx context.Context, tx *sqlitex.Tx, query string, args ...any) (values []string, err error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		values = append(values, v)
	}
	return values, rows.Err()
}

func PurgeAuth(ctx context.Context, w *sqlitex.Writer, now int64) error {
	week, month := now-7*86400, now-30*86400
	for table, before := range map[string]int64{"sessions": week, "invites": month, "enrollment_tokens": month} {
		if err := purge(ctx, w, table, "expires_at < ?1 OR revoked_at < ?1", before); err != nil {
			return err
		}
	}
	return purge(ctx, w, "silences", "ends_at < ?1 OR ended_at < ?1", month)
}

func PurgeAudit(ctx context.Context, w *sqlitex.Writer, now, days int64) error {
	if days == 0 {
		return nil
	}
	return purge(ctx, w, "audit_events", "ts < ?1", now-days*86400)
}

func PurgeIncidents(ctx context.Context, w *sqlitex.Writer, now, days int64) error {
	if days == 0 {
		return nil
	}
	return purge(ctx, w, "incidents", "status = 'resolved' AND manual_latch = 0 AND resolved_at < ?1", now-days*86400)
}

func purge(ctx context.Context, w *sqlitex.Writer, table, where string, before int64) error {
	query := "DELETE FROM " + table + " WHERE id IN (SELECT id FROM " + table + " WHERE " + where + " LIMIT ?2)"
	for more := true; more; {
		if err := w.Do(ctx, func(tx *sqlitex.Tx) error {
			result, err := tx.ExecContext(ctx, query, before, purgeRows)
			if err != nil {
				return err
			}
			n, err := result.RowsAffected()
			more = n == purgeRows
			return err
		}); err != nil {
			return err
		}
	}
	return nil
}
