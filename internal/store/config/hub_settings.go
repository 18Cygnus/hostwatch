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
	PublicURL                    string
	SessionIdle, SessionAbsolute time.Duration
}

func ReadAuthSettings(ctx context.Context, tx *sqlitex.Tx) (s AuthSettings, err error) {
	var idle, absolute int
	err = tx.QueryRowContext(ctx, "SELECT coalesce(public_url, ''), session_idle_hours, session_absolute_hours FROM hub_settings").
		Scan(&s.PublicURL, &idle, &absolute)
	s.SessionIdle, s.SessionAbsolute = time.Duration(idle)*time.Hour, time.Duration(absolute)*time.Hour
	return s, err
}

type AgentSettings struct {
	PublicURL                                        string
	IntervalSeconds, RetentionSamplesHours, MaxHosts int
}

func ReadAgentSettings(ctx context.Context, tx *sqlitex.Tx) (s AgentSettings, err error) {
	err = tx.QueryRowContext(ctx, "SELECT coalesce(public_url, ''), agent_interval_seconds, retention_samples_hours, max_hosts FROM hub_settings").
		Scan(&s.PublicURL, &s.IntervalSeconds, &s.RetentionSamplesHours, &s.MaxHosts)
	return s, err
}

func EnrollmentTTL(ctx context.Context, tx *sqlitex.Tx) (seconds int, err error) {
	err = tx.QueryRowContext(ctx, "SELECT enrollment_token_ttl_seconds FROM hub_settings").Scan(&seconds)
	return seconds, err
}
