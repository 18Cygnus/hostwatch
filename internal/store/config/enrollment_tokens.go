package config

import (
	"context"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type EnrollmentToken struct {
	ID, Label, Prefix, GroupID, GroupName, TagIDsJSON string
	CreatedBy, CreatedByName                          string
	AutoPing                                          bool
	ExpiresAt, CreatedAt                              int64
	RevokedAt, LastUsedAt                             *int64
	UseCount                                          int
}

const enrollmentColumns = `SELECT t.id, t.label, t.token_prefix, coalesce(t.default_group_id, ''), coalesce(g.name, ''), t.default_tag_ids_json,
	coalesce(t.created_by, ''), coalesce(u.display_name, ''), t.auto_ping, t.expires_at, t.created_at, t.revoked_at, t.last_used_at, t.use_count
	FROM enrollment_tokens t LEFT JOIN groups g ON g.id = t.default_group_id LEFT JOIN users u ON u.id = t.created_by `

func (t *EnrollmentToken) fields() []any {
	return []any{&t.ID, &t.Label, &t.Prefix, &t.GroupID, &t.GroupName, &t.TagIDsJSON, &t.CreatedBy, &t.CreatedByName,
		&t.AutoPing, &t.ExpiresAt, &t.CreatedAt, &t.RevokedAt, &t.LastUsedAt, &t.UseCount}
}

func EnrollmentTokenByHash(ctx context.Context, tx *sqlitex.Tx, hash string) (t EnrollmentToken, err error) {
	err = tx.QueryRowContext(ctx, enrollmentColumns+"WHERE t.token_hash = ?", hash).Scan(t.fields()...)
	return t, missing(err)
}

func EnrollmentTokens(ctx context.Context, tx *sqlitex.Tx, id string) ([]EnrollmentToken, error) {
	rows, err := tx.QueryContext(ctx, enrollmentColumns+"WHERE ?1 = '' OR t.id = ?1", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EnrollmentToken
	for rows.Next() {
		var t EnrollmentToken
		if err := rows.Scan(t.fields()...); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func InsertEnrollmentToken(ctx context.Context, tx *sqlitex.Tx, t EnrollmentToken, hash string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO enrollment_tokens (id, label, token_hash, token_prefix, default_group_id,
		default_tag_ids_json, auto_ping, expires_at, created_by, created_at) VALUES (?, ?, ?, ?, nullif(?, ''), ?, ?, ?, ?, ?)`,
		t.ID, t.Label, hash, t.Prefix, t.GroupID, t.TagIDsJSON, t.AutoPing, t.ExpiresAt, t.CreatedBy, t.CreatedAt)
	return err
}

func RevokeEnrollmentToken(ctx context.Context, tx *sqlitex.Tx, id string, now int64) error {
	_, err := tx.ExecContext(ctx, "UPDATE enrollment_tokens SET revoked_at = ? WHERE id = ?", now, id)
	return err
}

func UseEnrollmentToken(ctx context.Context, tx *sqlitex.Tx, id string, now int64) error {
	_, err := tx.ExecContext(ctx, "UPDATE enrollment_tokens SET use_count = use_count + 1, last_used_at = ? WHERE id = ?", now, id)
	return err
}

func RevokeEnrollmentTokensBy(ctx context.Context, tx *sqlitex.Tx, userID string, now int64) (int64, error) {
	return countLive(tx.QueryContext(ctx, "UPDATE enrollment_tokens SET revoked_at = ?1 WHERE created_by = ?2 AND revoked_at IS NULL RETURNING expires_at > ?1",
		now, userID))
}
