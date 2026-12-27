package config

import (
	"context"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const External = "grp_01JFSEED000000000000000100"

type Check struct {
	ID, Name, Type, Target, HostID, GroupID, Method, ExpectedStatus, Keyword string
	HostName, GroupName, RemovedHostName, CreatedBy                          string
	IntervalSeconds, TimeoutSeconds, Retries, MaxRedirects                   int
	SlowMS                                                                   *int
	VerifyTLS, AutoCreated                                                   bool
	PausedAt                                                                 *int64
	CreatedAt, UpdatedAt                                                     int64
}

func NewCheck(now int64) Check {
	return Check{GroupID: External, IntervalSeconds: 60, TimeoutSeconds: 10, Retries: 2, Method: "GET",
		ExpectedStatus: "200-399", MaxRedirects: 5, VerifyTLS: true, CreatedAt: now, UpdatedAt: now}
}

func Checks(ctx context.Context, tx *sqlitex.Tx, id string) ([]Check, error) {
	rows, err := tx.QueryContext(ctx, `SELECT c.id, c.name, c.type, c.target, coalesce(c.host_id, ''), c.group_id, c.http_method,
			c.expected_status, coalesce(c.keyword, ''), coalesce(h.name, ''), g.name, coalesce(c.removed_host_name, ''),
			coalesce(c.created_by, ''), c.interval_seconds, c.timeout_seconds, c.retries, c.max_redirects, c.slow_ms,
			c.verify_tls, c.auto_created, c.paused_at, c.created_at, c.updated_at
		FROM checks c JOIN groups g ON g.id = c.group_id LEFT JOIN hosts h ON h.id = c.host_id
		WHERE ?1 = '' OR c.id = ?1`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Check
	for rows.Next() {
		var c Check
		if err := rows.Scan(&c.ID, &c.Name, &c.Type, &c.Target, &c.HostID, &c.GroupID, &c.Method, &c.ExpectedStatus, &c.Keyword,
			&c.HostName, &c.GroupName, &c.RemovedHostName, &c.CreatedBy, &c.IntervalSeconds, &c.TimeoutSeconds, &c.Retries,
			&c.MaxRedirects, &c.SlowMS, &c.VerifyTLS, &c.AutoCreated, &c.PausedAt, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func OneCheck(ctx context.Context, tx *sqlitex.Tx, id string) (Check, error) {
	found, err := Checks(ctx, tx, id)
	if err == nil && (id == "" || len(found) == 0) {
		err = ErrNotFound
	}
	if err != nil {
		return Check{}, err
	}
	return found[0], nil
}

func CheckByID(ctx context.Context, r *sqlitex.Reader, id string) (c Check, err error) {
	err = r.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		c, err = OneCheck(ctx, tx, id)
		return err
	})
	return c, err
}

func SaveCheck(ctx context.Context, tx *sqlitex.Tx, c Check) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO checks (id, name, type, target, host_id, removed_host_name, group_id, interval_seconds,
			timeout_seconds, retries, http_method, expected_status, keyword, max_redirects, verify_tls, slow_ms, auto_created,
			paused_at, created_by, created_at, updated_at)
		VALUES (?1, ?2, ?3, ?4, nullif(?5, ''), nullif(?6, ''), ?7, ?8, ?9, ?10, ?11, ?12, nullif(?13, ''), ?14, ?15, ?16, ?17,
			?18, nullif(?19, ''), ?20, ?21)
		ON CONFLICT (id) DO UPDATE SET name = ?2, target = ?4, host_id = nullif(?5, ''), removed_host_name = nullif(?6, ''),
			group_id = ?7, interval_seconds = ?8, timeout_seconds = ?9, retries = ?10, http_method = ?11, expected_status = ?12,
			keyword = nullif(?13, ''), max_redirects = ?14, verify_tls = ?15, slow_ms = ?16, paused_at = ?18, updated_at = ?21`,
		c.ID, c.Name, c.Type, c.Target, c.HostID, c.RemovedHostName, c.GroupID, c.IntervalSeconds, c.TimeoutSeconds, c.Retries,
		c.Method, c.ExpectedStatus, c.Keyword, c.MaxRedirects, c.VerifyTLS, c.SlowMS, c.AutoCreated, c.PausedAt, c.CreatedBy,
		c.CreatedAt, c.UpdatedAt)
	return err
}

func DeleteCheck(ctx context.Context, tx *sqlitex.Tx, id string) error {
	_, err := tx.ExecContext(ctx, "DELETE FROM checks WHERE id = ?", id)
	return err
}

func HostGroup(ctx context.Context, tx *sqlitex.Tx, hostID string) (groupID string, err error) {
	err = tx.QueryRowContext(ctx, "SELECT group_id FROM hosts WHERE id = ?", hostID).Scan(&groupID)
	return groupID, missing(err)
}

func MoveHostChecks(ctx context.Context, tx *sqlitex.Tx, hostID, groupID string, now int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE checks SET group_id = ?1, updated_at = ?3
		WHERE host_id = ?2 AND ?1 <> (SELECT group_id FROM hosts WHERE id = ?2)`, groupID, hostID, now)
	return err
}

func CountCheckIncidents(ctx context.Context, tx *sqlitex.Tx, groupID string, since int64) (n int, err error) {
	err = tx.QueryRowContext(ctx, `SELECT count(*) FROM incidents i JOIN checks c ON c.id = i.check_id
		WHERE (?1 = '' OR c.group_id = ?1) AND i.opened_at >= ?2`, groupID, since).Scan(&n)
	return n, err
}
