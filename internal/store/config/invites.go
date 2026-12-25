package config

import (
	"context"
	"time"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type Invite struct {
	ID, Hash, Prefix, Email, Role                string
	CreatedBy, CreatedByName, UsedBy, UsedByName string
	CreatedAt, ExpiresAt, UsedAt, RevokedAt      time.Time
}

const inviteColumns = `SELECT i.id, i.token_hash, i.token_prefix, coalesce(i.email, ''), i.role,
	coalesce(i.created_by, ''), coalesce(c.display_name, ''), coalesce(i.used_by, ''), coalesce(u.display_name, ''),
	i.created_at, i.expires_at, i.used_at, i.revoked_at
	FROM invites i LEFT JOIN users c ON c.id = i.created_by LEFT JOIN users u ON u.id = i.used_by `

func (i *Invite) fields() []any {
	return []any{&i.ID, &i.Hash, &i.Prefix, &i.Email, &i.Role, &i.CreatedBy, &i.CreatedByName, &i.UsedBy, &i.UsedByName,
		unixTime{&i.CreatedAt}, unixTime{&i.ExpiresAt}, unixTime{&i.UsedAt}, unixTime{&i.RevokedAt}}
}

func InsertInvite(ctx context.Context, tx *sqlitex.Tx, i Invite) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO invites (id, token_hash, token_prefix, email, role, created_by, created_at, expires_at)
		VALUES (?, ?, ?, NULLIF(?, ''), ?, ?, ?, ?)`,
		i.ID, i.Hash, i.Prefix, i.Email, i.Role, i.CreatedBy, i.CreatedAt.Unix(), i.ExpiresAt.Unix())
	return err
}

func InviteByHash(ctx context.Context, tx *sqlitex.Tx, hash string) (i Invite, err error) {
	return i, scanOne(tx.QueryRowContext(ctx, inviteColumns+"WHERE i.token_hash = ?", hash), i.fields()...)
}

func Invites(ctx context.Context, tx *sqlitex.Tx, id string) (out []Invite, err error) {
	rows, err := tx.QueryContext(ctx, inviteColumns+"WHERE ?1 IN ('', i.id)", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var i Invite
		if err := rows.Scan(i.fields()...); err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

func UseInvite(ctx context.Context, tx *sqlitex.Tx, id, userID string, now time.Time) error {
	_, err := tx.ExecContext(ctx, "UPDATE invites SET used_at = ?, used_by = ? WHERE id = ?", now.Unix(), userID, id)
	return err
}

func RevokeInvite(ctx context.Context, tx *sqlitex.Tx, id string, now time.Time) error {
	_, err := tx.ExecContext(ctx, "UPDATE invites SET revoked_at = ? WHERE id = ?", now.Unix(), id)
	return err
}

func RevokeInvitesBy(ctx context.Context, tx *sqlitex.Tx, userID string, now time.Time) (int64, error) {
	return countLive(tx.QueryContext(ctx, `UPDATE invites SET revoked_at = ?1 WHERE created_by = ?2 AND used_at IS NULL AND revoked_at IS NULL
		RETURNING expires_at > ?1`, now.Unix(), userID))
}
