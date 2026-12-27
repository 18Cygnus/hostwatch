package metrics

import (
	"context"
	"math"
	"time"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type CheckResult struct {
	TS            time.Time `json:"ts"`
	Probe         string    `json:"probe"`
	OK            bool      `json:"ok"`
	Slow          bool      `json:"slow"`
	LatencyMS     *int      `json:"latency_ms"`
	StatusCode    *int      `json:"status_code"`
	Error         *string   `json:"error"`
	TLSDaysLeft   *int      `json:"tls_days_left"`
	InMaintenance bool      `json:"in_maintenance"`
	Trigger       string    `json:"trigger"`
}

func SaveCheckResult(ctx context.Context, tx *sqlitex.Tx, checkID string, r CheckResult) error {
	_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO check_results (check_id, probe, ts, ok, slow, latency_ms, status_code, error,
		tls_days_left, in_maintenance, trigger) SELECT ?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11 WHERE ?11 = 'scheduled'
		OR NOT EXISTS (SELECT 1 FROM check_results WHERE check_id = ?1 AND probe = ?2 AND ts = ?3 AND trigger = 'scheduled')`,
		checkID, r.Probe, r.TS.Unix(), r.OK, r.Slow, r.LatencyMS, r.StatusCode, r.Error, r.TLSDaysLeft, r.InMaintenance, r.Trigger)
	return err
}

type ResultFilter struct {
	From, Before int64
	OK           *bool
	Limit        int
}

func Results(ctx context.Context, tx *sqlitex.Tx, checkID string, f ResultFilter) ([]CheckResult, error) {
	if f.Before == 0 {
		f.Before = math.MaxInt64
	}
	rows, err := tx.QueryContext(ctx, `SELECT ts, probe, ok, slow, latency_ms, status_code, error, tls_days_left, in_maintenance, trigger
		FROM check_results WHERE check_id = ?1 AND probe = 'hub' AND ts >= ?2 AND ts < ?3 AND (?4 IS NULL OR ok = ?4)
		ORDER BY ts DESC LIMIT ?5`, checkID, f.From, f.Before, f.OK, f.Limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CheckResult
	for rows.Next() {
		var r CheckResult
		var ts int64
		if err := rows.Scan(&ts, &r.Probe, &r.OK, &r.Slow, &r.LatencyMS, &r.StatusCode, &r.Error, &r.TLSDaysLeft, &r.InMaintenance,
			&r.Trigger); err != nil {
			return nil, err
		}
		r.TS = time.Unix(ts, 0).UTC()
		out = append(out, r)
	}
	return out, rows.Err()
}

func LastCyclesSlow(ctx context.Context, tx *sqlitex.Tx, checkID string, n int, until int64) (slow bool, err error) {
	err = tx.QueryRowContext(ctx, `SELECT count(*) = ?2 AND min(ok AND slow) FROM (SELECT ok, slow FROM check_results
		WHERE check_id = ?1 AND probe = 'hub' AND ts <= ?3 AND trigger = 'scheduled' ORDER BY ts DESC LIMIT ?2)`, checkID, n, until).Scan(&slow)
	return slow, err
}

type CheckState struct {
	CheckID, State, LastError          string
	Since                              int64
	Failures, Successes                int
	LastResultAt, LastOKAt, LastFailAt *int64
	LastLatencyMS, TLSDaysLeft         *int
	TLSNotAfter                        *int64
}

func CheckStates(ctx context.Context, tx *sqlitex.Tx, id string) (map[string]CheckState, error) {
	rows, err := tx.QueryContext(ctx, `SELECT check_id, state, coalesce(last_error, ''), state_since, consecutive_failures,
		consecutive_successes, last_result_at, last_ok_at, last_fail_at, last_latency_ms, tls_days_left, tls_not_after
		FROM check_state WHERE ?1 = '' OR check_id = ?1`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]CheckState{}
	for rows.Next() {
		var s CheckState
		if err := rows.Scan(&s.CheckID, &s.State, &s.LastError, &s.Since, &s.Failures, &s.Successes, &s.LastResultAt, &s.LastOKAt,
			&s.LastFailAt, &s.LastLatencyMS, &s.TLSDaysLeft, &s.TLSNotAfter); err != nil {
			return nil, err
		}
		out[s.CheckID] = s
	}
	return out, rows.Err()
}

func SaveCheckState(ctx context.Context, tx *sqlitex.Tx, s CheckState) error {
	_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO check_state (check_id, state, state_since, consecutive_failures,
		consecutive_successes, last_result_at, last_ok_at, last_fail_at, last_latency_ms, last_error, tls_days_left,
		tls_not_after) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, nullif(?, ''), ?, ?)`,
		s.CheckID, s.State, s.Since, s.Failures, s.Successes, s.LastResultAt, s.LastOKAt, s.LastFailAt, s.LastLatencyMS, s.LastError,
		s.TLSDaysLeft, s.TLSNotAfter)
	return err
}

func SkipCheckPause(ctx context.Context, w *sqlitex.Writer, checkID string, pausedAt, resumedAt int64) error {
	return w.Do(ctx, func(tx *sqlitex.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE check_state SET state_since = state_since + ?3 - ?2 WHERE check_id = ?1 AND state_since <= ?2",
			checkID, pausedAt, resumedAt)
		return err
	})
}

func ResetCheckState(ctx context.Context, w *sqlitex.Writer, checkID string, at int64) error {
	return w.Do(ctx, func(tx *sqlitex.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE check_state SET state = 'unknown', state_since = ?2, consecutive_failures = 0,
			consecutive_successes = 0, last_result_at = NULL, last_ok_at = NULL, last_fail_at = NULL, last_latency_ms = NULL,
			last_error = NULL, tls_days_left = NULL, tls_not_after = NULL WHERE check_id = ?1`, checkID, at)
		return err
	})
}

func CheckEvent(ctx context.Context, tx *sqlitex.Tx, level, hostID, checkID, text string, at int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO hub_events (ts, kind, level, host_id, check_id, text)
		VALUES (?, 'check_state', ?, nullif(?, ''), ?, substr(?, 1, 300))`, at, level, hostID, checkID, text)
	return err
}
