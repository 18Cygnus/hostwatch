package metrics

import (
	"context"

	"github.com/18cygnus/hostwatch/internal/proto"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func InsertDisks(ctx context.Context, tx *sqlitex.Tx, hostID string, ts int64, disks []proto.Disk) error {
	insert, err := tx.PrepareContext(ctx, `INSERT INTO host_disks_1m (host_id, mount, ts, used_bytes, total_bytes, free_bytes)
		VALUES (?, ?, ? - ? % 60, ?, ?, ?) ON CONFLICT(host_id, mount, ts) DO NOTHING`)
	if err != nil {
		return err
	}
	defer insert.Close()
	for _, d := range disks {
		if _, err := insert.ExecContext(ctx, hostID, d.Mount, ts, ts, d.UsedBytes, d.TotalBytes, d.FreeBytes); err != nil {
			return err
		}
	}
	return nil
}

type DiskPoint struct{ TS, Used, Free, Total int64 }

func DiskHistory(ctx context.Context, tx *sqlitex.Tx, hostID string, after, until int64) (map[string][]DiskPoint, error) {
	rows, err := tx.QueryContext(ctx, `WITH RECURSIVE m(mount) AS (
			SELECT min(mount) FROM host_disks_1m WHERE host_id = ?1
			UNION ALL
			SELECT (SELECT min(mount) FROM host_disks_1m WHERE host_id = ?1 AND mount > m.mount) FROM m WHERE mount IS NOT NULL)
		SELECT d.mount, d.ts, d.used_bytes, coalesce(d.free_bytes, d.total_bytes - d.used_bytes), d.total_bytes FROM m
		CROSS JOIN host_disks_1m d ON d.host_id = ?1 AND d.mount = m.mount AND d.ts > ?2 AND d.ts <= ?3
		ORDER BY d.mount, d.ts`, hostID, after, until)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]DiskPoint{}
	for rows.Next() {
		var mount string
		var p DiskPoint
		if err := rows.Scan(&mount, &p.TS, &p.Used, &p.Free, &p.Total); err != nil {
			return nil, err
		}
		out[mount] = append(out[mount], p)
	}
	return out, rows.Err()
}
