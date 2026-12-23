package config

import (
	"context"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func TagHost(ctx context.Context, tx *sqlitex.Tx, hostID, tagIDsJSON string) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO host_tags (host_id, tag_id) SELECT ?, id FROM tags WHERE id IN (SELECT value FROM json_each(?))", hostID, tagIDsJSON)
	return err
}

type Tag struct {
	ID, Name  string
	Color     *string
	Hosts     int
	CreatedAt int64
}

func Tags(ctx context.Context, tx *sqlitex.Tx) ([]Tag, error) {
	rows, err := tx.QueryContext(ctx, "SELECT id, name, color, created_at, (SELECT count(*) FROM host_tags WHERE tag_id = t.id) FROM tags t")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Tag
	for rows.Next() {
		var t Tag
		if err := rows.Scan(&t.ID, &t.Name, &t.Color, &t.CreatedAt, &t.Hosts); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func InsertTag(ctx context.Context, tx *sqlitex.Tx, t Tag) (inserted bool, err error) {
	result, err := tx.ExecContext(ctx, "INSERT INTO tags (id, name, color, created_at) VALUES (?, ?, ?, ?) ON CONFLICT(name) DO NOTHING",
		t.ID, t.Name, t.Color, t.CreatedAt)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

func DeleteTag(ctx context.Context, tx *sqlitex.Tx, id string) (name string, err error) {
	err = tx.QueryRowContext(ctx, "DELETE FROM tags WHERE id = ? RETURNING name", id).Scan(&name)
	return name, missing(err)
}

func SetHostTags(ctx context.Context, tx *sqlitex.Tx, hostID, tagIDsJSON string) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM host_tags WHERE host_id = ?", hostID); err != nil {
		return err
	}
	return TagHost(ctx, tx, hostID, tagIDsJSON)
}
