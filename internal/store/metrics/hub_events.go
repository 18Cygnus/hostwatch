package metrics

import (
	"context"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func HostEnrolled(ctx context.Context, tx *sqlitex.Tx, hostID, text string, at int64) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO hub_events (ts, kind, host_id, text) VALUES (?, 'host_enrolled', ?, ?)", at, hostID, text)
	return err
}

func AlertEvent(ctx context.Context, tx *sqlitex.Tx, kind, level string, hostID, checkID *string, incidentID, text string, at int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO hub_events (ts, kind, level, host_id, check_id, incident_id, text)
		SELECT ?1, ?2, ?3, ?4, ?5, ?6, substr(?7, 1, 300) WHERE ?4 IS NULL OR EXISTS (SELECT 1 FROM host_presence WHERE host_id = ?4)`,
		at, kind, level, hostID, checkID, incidentID, text)
	return err
}
