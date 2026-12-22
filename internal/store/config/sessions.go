package config

import (
	"context"
	"time"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type Session struct {
	ID, UserID, TokenHash, CSRFToken, IP, UserAgent string
	CreatedAt, LastSeenAt, ExpiresAt                time.Time
}

const sessionColumns = `s.id, s.user_id, s.token_hash, s.csrf_token, coalesce(s.ip, ''), coalesce(s.user_agent, ''),
	s.created_at, s.last_seen_at, s.expires_at`

func (s *Session) fields() []any {
	return []any{&s.ID, &s.UserID, &s.TokenHash, &s.CSRFToken, &s.IP, &s.UserAgent,
		unixTime{&s.CreatedAt}, unixTime{&s.LastSeenAt}, unixTime{&s.ExpiresAt}}
}

func InsertSession(ctx context.Context, tx *sqlitex.Tx, s Session) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO sessions (id, user_id, token_hash, csrf_token, ip, user_agent, created_at, last_seen_at, expires_at)
		VALUES (?, ?, ?, ?, NULLIF(?, ''), NULLIF(?, ''), ?, ?, ?)`,
		s.ID, s.UserID, s.TokenHash, s.CSRFToken, s.IP, s.UserAgent, s.CreatedAt.Unix(), s.LastSeenAt.Unix(), s.ExpiresAt.Unix())
	return err
}

func SessionByHash(ctx context.Context, tx *sqlitex.Tx, hash string) (s Session, u User, err error) {
	row := tx.QueryRowContext(ctx, "SELECT "+sessionColumns+", "+userColumns+
		" FROM sessions s JOIN users u ON u.id = s.user_id WHERE s.token_hash = ? AND s.revoked_at IS NULL", hash)
	return s, u, scanOne(row, append(s.fields(), u.fields()...)...)
}

func LiveSessions(ctx context.Context, tx *sqlitex.Tx, userID string, now time.Time, idle time.Duration) (out []Session, err error) {
	rows, err := tx.QueryContext(ctx, "SELECT "+sessionColumns+
		" FROM sessions s WHERE s.user_id = ? AND s.revoked_at IS NULL AND s.expires_at > ? AND s.last_seen_at > ? ORDER BY s.last_seen_at DESC, s.id",
		userID, now.Unix(), now.Add(-idle).Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var s Session
		if err := rows.Scan(s.fields()...); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func TouchSession(ctx context.Context, tx *sqlitex.Tx, id string, now time.Time) error {
	_, err := tx.ExecContext(ctx, "UPDATE sessions SET last_seen_at = ? WHERE id = ?", now.Unix(), id)
	return err
}

func RotateSession(ctx context.Context, tx *sqlitex.Tx, id, hash string) error {
	_, err := tx.ExecContext(ctx, "UPDATE sessions SET token_hash = ? WHERE id = ?", hash, id)
	return err
}

func RevokeSession(ctx context.Context, tx *sqlitex.Tx, userID, id, reason string, now time.Time) (revoked bool, err error) {
	res, err := tx.ExecContext(ctx, "UPDATE sessions SET revoked_at = ?, revoked_reason = ? WHERE id = ? AND user_id = ? AND revoked_at IS NULL",
		now.Unix(), reason, id, userID)
	if err != nil {
		return false, err
	}
	if n, err := res.RowsAffected(); err != nil || n > 0 {
		return n > 0, err
	}
	var found int
	return false, scanOne(tx.QueryRowContext(ctx, "SELECT 1 FROM sessions WHERE id = ? AND user_id = ?", id, userID), &found)
}

func RevokeOtherSessions(ctx context.Context, tx *sqlitex.Tx, userID, keepID, reason string, now time.Time) error {
	_, err := tx.ExecContext(ctx, "UPDATE sessions SET revoked_at = ?, revoked_reason = ? WHERE user_id = ? AND id <> ? AND revoked_at IS NULL",
		now.Unix(), reason, userID, keepID)
	return err
}

func RevokeSessionByHash(ctx context.Context, tx *sqlitex.Tx, hash, reason string, now time.Time) error {
	_, err := tx.ExecContext(ctx, "UPDATE sessions SET revoked_at = ?, revoked_reason = ? WHERE token_hash = ? AND revoked_at IS NULL",
		now.Unix(), reason, hash)
	return err
}
