package config

import (
	"context"
	"database/sql"
	"errors"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type EnrollmentToken struct {
	ID, Prefix, GroupID, TagIDsJSON string
	ExpiresAt                       int64
	Revoked                         bool
}

func EnrollmentTokenByHash(ctx context.Context, tx *sqlitex.Tx, hash string) (t EnrollmentToken, err error) {
	err = tx.QueryRowContext(ctx, `SELECT id, token_prefix, coalesce(default_group_id, ''), default_tag_ids_json, expires_at, revoked_at IS NOT NULL
		FROM enrollment_tokens WHERE token_hash = ?`, hash).Scan(&t.ID, &t.Prefix, &t.GroupID, &t.TagIDsJSON, &t.ExpiresAt, &t.Revoked)
	return t, missing(err)
}

func UseEnrollmentToken(ctx context.Context, tx *sqlitex.Tx, id string, now int64) error {
	_, err := tx.ExecContext(ctx, "UPDATE enrollment_tokens SET use_count = use_count + 1, last_used_at = ? WHERE id = ?", now, id)
	return err
}

func missing(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}
