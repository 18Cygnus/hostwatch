package metrics

import (
	"context"
	"errors"
	"strconv"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func setMeta(ctx context.Context, tx *sqlitex.Tx, key string, value any, now int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO metrics_meta (key, value, updated_at) VALUES (?, ?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, key, value, now)
	return err
}

func dropMeta(ctx context.Context, tx *sqlitex.Tx, pattern string) error {
	_, err := tx.ExecContext(ctx, "DELETE FROM metrics_meta WHERE key GLOB ?", pattern)
	return err
}

func HeartbeatCalled(ctx context.Context, tx *sqlitex.Tx, failure string, now int64) error {
	outcome := setMeta(ctx, tx, "heartbeat.last_error", failure, now)
	if failure == "" {
		outcome = errors.Join(dropMeta(ctx, tx, "heartbeat.last_error"), setMeta(ctx, tx, "heartbeat.last_ok", now, now))
	}
	return errors.Join(outcome, setMeta(ctx, tx, "heartbeat.last_ping_at", now, now))
}

func ForgetHeartbeat(ctx context.Context, tx *sqlitex.Tx) error {
	return dropMeta(ctx, tx, "heartbeat.*")
}

func Upsets(ctx context.Context, tx *sqlitex.Tx) (n int, err error) {
	err = tx.QueryRowContext(ctx, "SELECT coalesce((SELECT CAST(value AS INTEGER) FROM metrics_meta WHERE key = 'hub.starts'), 0)").Scan(&n)
	return n, err
}

func SetUpsets(ctx context.Context, w *sqlitex.Writer, n int, at int64) error {
	return w.Do(ctx, func(tx *sqlitex.Tx) error { return setMeta(ctx, tx, "hub.starts", strconv.Itoa(n), at) })
}
