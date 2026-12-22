package config

import (
	"context"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func TagHost(ctx context.Context, tx *sqlitex.Tx, hostID, tagIDsJSON string) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO host_tags (host_id, tag_id) SELECT ?, id FROM tags WHERE id IN (SELECT value FROM json_each(?))", hostID, tagIDsJSON)
	return err
}
