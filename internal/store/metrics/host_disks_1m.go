package metrics

import (
	"context"

	"github.com/18cygnus/hostwatch/internal/proto"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func InsertDisks(ctx context.Context, tx *sqlitex.Tx, hostID string, ts int64, disks []proto.Disk) error {
	insert, err := tx.PrepareContext(ctx, `INSERT INTO host_disks_1m (host_id, mount, ts, used_bytes, total_bytes)
		VALUES (?, ?, ? - ? % 60, ?, ?) ON CONFLICT(host_id, mount, ts) DO NOTHING`)
	if err != nil {
		return err
	}
	defer insert.Close()
	for _, d := range disks {
		if _, err := insert.ExecContext(ctx, hostID, d.Mount, ts, ts, d.UsedBytes, d.TotalBytes); err != nil {
			return err
		}
	}
	return nil
}
