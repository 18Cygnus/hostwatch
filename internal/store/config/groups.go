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

type Group struct {
	ID, Name      string
	System        bool
	SortOrder     int
	Hosts, Checks int
	CreatedAt     int64
}

func Groups(ctx context.Context, tx *sqlitex.Tx) ([]Group, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, name, is_system, sort_order, created_at,
		(SELECT count(*) FROM hosts WHERE group_id = g.id), (SELECT count(*) FROM checks WHERE group_id = g.id) FROM groups g`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Group
	for rows.Next() {
		var g Group
		if err := rows.Scan(&g.ID, &g.Name, &g.System, &g.SortOrder, &g.CreatedAt, &g.Hosts, &g.Checks); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func OutsideGroup(ctx context.Context, tx *sqlitex.Tx, watched, subject, in string) (said string, err error) {
	err = tx.QueryRowContext(ctx, `SELECT printf('Closed because the rule watches only group %s, and %s is in group %s',
		(SELECT name FROM groups WHERE id = ?1), ?2, (SELECT name FROM groups WHERE id = ?3))`, watched, subject, in).Scan(&said)
	return said, err
}

func InsertGroup(ctx context.Context, tx *sqlitex.Tx, id, name string, now int64) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO groups (id, name, created_at) VALUES (?, ?, ?)", id, name, now)
	return err
}

func RenameGroup(ctx context.Context, tx *sqlitex.Tx, id, name string) error {
	_, err := tx.ExecContext(ctx, "UPDATE groups SET name = ? WHERE id = ?", name, id)
	return err
}

func DeleteGroup(ctx context.Context, tx *sqlitex.Tx, id string) error {
	_, err := tx.ExecContext(ctx, "DELETE FROM groups WHERE id = ?", id)
	return err
}
