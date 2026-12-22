package config

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type User struct {
	ID, Email, DisplayName, Role, PasswordHash, CreatedVia    string
	CreatedAt, LastLoginAt, DisabledAt, OnboardingDismissedAt time.Time
}

const userColumns = `u.id, u.email, u.display_name, u.role, coalesce(u.password_hash, ''), u.created_via,
	u.created_at, u.last_login_at, u.disabled_at, u.onboarding_dismissed_at`

func (u *User) fields() []any {
	return []any{&u.ID, &u.Email, &u.DisplayName, &u.Role, &u.PasswordHash, &u.CreatedVia,
		unixTime{&u.CreatedAt}, unixTime{&u.LastLoginAt}, unixTime{&u.DisabledAt}, unixTime{&u.OnboardingDismissedAt}}
}

func scanOne(row *sql.Row, fields ...any) error {
	err := row.Scan(fields...)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

func InsertUser(ctx context.Context, tx *sqlitex.Tx, u User) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO users (id, email, display_name, role, password_hash, created_via, created_at, updated_at)
		VALUES (?, ?, ?, ?, NULLIF(?, ''), ?, ?, ?)`,
		u.ID, u.Email, u.DisplayName, u.Role, u.PasswordHash, u.CreatedVia, u.CreatedAt.Unix(), u.CreatedAt.Unix())
	return err
}

func UserByEmail(ctx context.Context, tx *sqlitex.Tx, email string) (u User, err error) {
	return u, scanOne(tx.QueryRowContext(ctx, "SELECT "+userColumns+" FROM users u WHERE u.email = ?", email), u.fields()...)
}

func UserByID(ctx context.Context, tx *sqlitex.Tx, id string) (u User, err error) {
	return u, scanOne(tx.QueryRowContext(ctx, "SELECT "+userColumns+" FROM users u WHERE u.id = ?", id), u.fields()...)
}

func UpdateProfile(ctx context.Context, tx *sqlitex.Tx, u User, now time.Time) error {
	_, err := tx.ExecContext(ctx, "UPDATE users SET display_name = ?, onboarding_dismissed_at = ?, updated_at = ? WHERE id = ?",
		u.DisplayName, seconds(u.OnboardingDismissedAt), now.Unix(), u.ID)
	return err
}

func SetPassword(ctx context.Context, tx *sqlitex.Tx, userID, hash string, now time.Time) error {
	_, err := tx.ExecContext(ctx, "UPDATE users SET password_hash = ?, password_changed_at = ?, updated_at = ? WHERE id = ?",
		hash, now.Unix(), now.Unix(), userID)
	return err
}

func RecordLogin(ctx context.Context, tx *sqlitex.Tx, userID, hash string, now time.Time) error {
	_, err := tx.ExecContext(ctx, "UPDATE users SET last_login_at = ?, password_hash = ? WHERE id = ?", now.Unix(), hash, userID)
	return err
}
