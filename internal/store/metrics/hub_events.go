package metrics

import (
	"context"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func HostEnrolled(ctx context.Context, tx *sqlitex.Tx, hostID, text string, at int64) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO hub_events (ts, kind, host_id, text) VALUES (?, 'host_enrolled', ?, ?)", at, hostID, text)
	return err
}
