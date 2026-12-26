package config

import (
	"context"
	"time"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type Token struct {
	ID, UserID, Name, Hash, Prefix, Scope       string
	CreatedAt, ExpiresAt, LastUsedAt, RevokedAt time.Time
}

const tokenColumns = `t.id, t.user_id, t.name, t.token_hash, t.token_prefix, t.scope,
	t.created_at, t.expires_at, t.last_used_at, t.revoked_at`

func (t *Token) fields() []any {
	return []any{&t.ID, &t.UserID, &t.Name, &t.Hash, &t.Prefix, &t.Scope,
		unixTime{&t.CreatedAt}, unixTime{&t.ExpiresAt}, unixTime{&t.LastUsedAt}, unixTime{&t.RevokedAt}}
}

func InsertToken(ctx context.Context, tx *sqlitex.Tx, t Token) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO api_tokens (id, user_id, name, token_hash, token_prefix, scope, created_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, t.ID, t.UserID, t.Name, t.Hash, t.Prefix, t.Scope, t.CreatedAt.Unix(), seconds(t.ExpiresAt))
	return err
}

func TokenByHash(ctx context.Context, tx *sqlitex.Tx, hash string) (t Token, u User, err error) {
	row := tx.QueryRowContext(ctx, "SELECT "+tokenColumns+", "+userColumns+
		" FROM api_tokens t JOIN users u ON u.id = t.user_id WHERE t.token_hash = ?", hash)
	return t, u, scanOne(row, append(t.fields(), u.fields()...)...)
}

func TokenByID(ctx context.Context, tx *sqlitex.Tx, userID, id string) (t Token, err error) {
	row := tx.QueryRowContext(ctx, "SELECT "+tokenColumns+" FROM api_tokens t WHERE t.id = ?1 AND ?2 IN ('', t.user_id)", id, userID)
	return t, scanOne(row, t.fields()...)
}

func Tokens(ctx context.Context, tx *sqlitex.Tx, userID string) (out []Token, err error) {
	rows, err := tx.QueryContext(ctx, "SELECT "+tokenColumns+" FROM api_tokens t WHERE ?1 IN ('', t.user_id) ORDER BY t.created_at DESC, t.id DESC", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var t Token
		if err := rows.Scan(t.fields()...); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func TouchToken(ctx context.Context, tx *sqlitex.Tx, id string, now time.Time) error {
	_, err := tx.ExecContext(ctx, "UPDATE api_tokens SET last_used_at = ? WHERE id = ?", now.Unix(), id)
	return err
}

func RevokeToken(ctx context.Context, tx *sqlitex.Tx, id string, now time.Time) error {
	_, err := tx.ExecContext(ctx, "UPDATE api_tokens SET revoked_at = ? WHERE id = ?", now.Unix(), id)
	return err
}

func RevokeTokensOf(ctx context.Context, tx *sqlitex.Tx, userID string, now time.Time) (int64, error) {
	return countLive(tx.QueryContext(ctx, `UPDATE api_tokens SET revoked_at = ?1 WHERE user_id = ?2 AND revoked_at IS NULL
		RETURNING expires_at IS NULL OR expires_at > ?1`, now.Unix(), userID))
}
