package config

import (
	"context"
	"time"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func PublicURL(ctx context.Context, r *sqlitex.Reader) (publicURL string, err error) {
	err = r.Do(ctx, func(tx *sqlitex.Tx) error {
		return tx.QueryRowContext(ctx, "SELECT coalesce(public_url, '') FROM hub_settings").Scan(&publicURL)
	})
	return publicURL, err
}

type AuthSettings struct {
	PublicURL                               string
	SessionIdle, SessionAbsolute, InviteTTL time.Duration
}

func ReadAuthSettings(ctx context.Context, tx *sqlitex.Tx) (s AuthSettings, err error) {
	var idle, absolute, invite int
	err = tx.QueryRowContext(ctx, "SELECT coalesce(public_url, ''), session_idle_hours, session_absolute_hours, invite_ttl_hours FROM hub_settings").
		Scan(&s.PublicURL, &idle, &absolute, &invite)
	s.SessionIdle, s.SessionAbsolute = time.Duration(idle)*time.Hour, time.Duration(absolute)*time.Hour
	s.InviteTTL = time.Duration(invite) * time.Hour
	return s, err
}

type AgentSettings struct {
	PublicURL                                                                              string
	IntervalSeconds, RetentionSamplesHours, RetentionRollup1mDays, MaxHosts, EnrollmentTTL int
}

func ReadAgentSettings(ctx context.Context, tx *sqlitex.Tx) (s AgentSettings, err error) {
	err = tx.QueryRowContext(ctx, `SELECT coalesce(public_url, ''), agent_interval_seconds, retention_samples_hours, retention_rollup_1m_days,
		max_hosts, enrollment_token_ttl_seconds FROM hub_settings`).
		Scan(&s.PublicURL, &s.IntervalSeconds, &s.RetentionSamplesHours, &s.RetentionRollup1mDays, &s.MaxHosts, &s.EnrollmentTTL)
	return s, err
}

type SetupState struct {
	Completed     bool
	CodeHash      string
	CodeExpiresAt time.Time
}

func ReadSetup(ctx context.Context, tx *sqlitex.Tx) (s SetupState, err error) {
	err = tx.QueryRowContext(ctx, `SELECT setup_completed_at IS NOT NULL OR EXISTS (SELECT 1 FROM users),
		coalesce(setup_code_hash, ''), setup_code_expires_at FROM hub_settings`).
		Scan(&s.Completed, &s.CodeHash, unixTime{&s.CodeExpiresAt})
	return s, err
}

func SetSetupCode(ctx context.Context, tx *sqlitex.Tx, hash string, expires, now time.Time) error {
	_, err := tx.ExecContext(ctx, `UPDATE hub_settings SET setup_code_hash = NULLIF(?, ''), setup_code_expires_at = ?,
		setup_failed_attempts = 0, updated_at = ?`, hash, seconds(expires), now.Unix())
	return err
}

func CountSetupFailure(ctx context.Context, tx *sqlitex.Tx) (failures int, err error) {
	return failures, tx.QueryRowContext(ctx,
		"UPDATE hub_settings SET setup_failed_attempts = setup_failed_attempts + 1 RETURNING setup_failed_attempts").Scan(&failures)
}

func CompleteSetup(ctx context.Context, tx *sqlitex.Tx, publicURL, timezone string, now time.Time) error {
	_, err := tx.ExecContext(ctx, `UPDATE hub_settings SET public_url = ?1, timezone = ?2, setup_completed_at = ?3, updated_at = ?3,
		setup_code_hash = NULL, setup_code_expires_at = NULL, setup_failed_attempts = 0`, publicURL, timezone, now.Unix())
	return err
}

func CompleteSetupFromCLI(ctx context.Context, tx *sqlitex.Tx, publicURL string, now time.Time) error {
	_, err := tx.ExecContext(ctx, `UPDATE hub_settings SET public_url = ?1,
		setup_completed_at = coalesce(setup_completed_at, ?2), updated_at = ?2,
		setup_code_hash = NULL, setup_code_expires_at = NULL, setup_failed_attempts = 0`, publicURL, now.Unix())
	return err
}

func HeartbeatURL(ctx context.Context, tx *sqlitex.Tx) (sealed []byte, needsReentry bool, err error) {
	err = tx.QueryRowContext(ctx, "SELECT heartbeat_url_enc, heartbeat_needs_reentry FROM hub_settings").Scan(&sealed, &needsReentry)
	return sealed, needsReentry, err
}
