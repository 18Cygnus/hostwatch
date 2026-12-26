package metrics

import (
	"context"
	"time"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const unseenKey = "disk.unseen."

func DisksUnseen(ctx context.Context, tx *sqlitex.Tx) (map[string]time.Duration, error) {
	rows, err := tx.QueryContext(ctx, "SELECT substr(key, length(?1) + 1), CAST(value AS INTEGER) FROM metrics_meta WHERE key GLOB ?1 || '*'", unseenKey)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]time.Duration{}
	for rows.Next() {
		var id string
		var seconds int64
		if err := rows.Scan(&id, &seconds); err != nil {
			return nil, err
		}
		out[id] = time.Duration(seconds) * time.Second
	}
	return out, rows.Err()
}

func SaveDisksUnseen(ctx context.Context, tx *sqlitex.Tx, unseen map[string]time.Duration, now int64) error {
	if err := dropMeta(ctx, tx, unseenKey+"*"); err != nil {
		return err
	}
	for id, long := range unseen {
		if err := setMeta(ctx, tx, unseenKey+id, int64(long/time.Second), now); err != nil {
			return err
		}
	}
	return nil
}
