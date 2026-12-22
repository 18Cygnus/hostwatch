package config

import (
	"context"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const Ungrouped = "grp_01JFSEED000000000000000101"

func FindGroup(ctx context.Context, tx *sqlitex.Tx, ref string) (id, name string, err error) {
	err = tx.QueryRowContext(ctx, "SELECT id, name FROM groups WHERE id = ?1 OR name = ?1 ORDER BY id = ?1 DESC LIMIT 1", ref).Scan(&id, &name)
	return id, name, missing(err)
}
