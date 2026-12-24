package config

import (
	"context"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type Facts struct {
	OS, Arch, Address, AgentVersion string
	Cores                           int
	RAMBytes, DiskBytes             int64
}

type Host struct {
	ID, Name, GroupID, SecretHash, TokenID, Provider, Region string
	Facts                                                    Facts
}

func InsertHost(ctx context.Context, tx *sqlitex.Tx, h Host, now int64) error {
	f := h.Facts
	_, err := tx.ExecContext(ctx, `INSERT INTO hosts (id, name, group_id, agent_secret_hash, created_via_token_id, provider, region,
		os, arch, address, agent_version, cores, ram_total_bytes, disk_total_bytes, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, nullif(?, ''), nullif(?, ''), nullif(?, ''), nullif(?, ''), nullif(?, ''), ?, ?, nullif(?, 0), nullif(?, 0), ?, ?)`,
		h.ID, h.Name, h.GroupID, h.SecretHash, h.TokenID, h.Provider, h.Region,
		f.OS, f.Arch, f.Address, f.AgentVersion, f.Cores, f.RAMBytes, f.DiskBytes, now, now)
	return err
}

func HostFacts(ctx context.Context, tx *sqlitex.Tx, id string) (f Facts, paused bool, err error) {
	err = tx.QueryRowContext(ctx, `SELECT coalesce(os, ''), coalesce(arch, ''), coalesce(address, ''), coalesce(agent_version, ''),
		coalesce(cores, 0), coalesce(ram_total_bytes, 0), coalesce(disk_total_bytes, 0), paused_at IS NOT NULL FROM hosts WHERE id = ?`, id).
		Scan(&f.OS, &f.Arch, &f.Address, &f.AgentVersion, &f.Cores, &f.RAMBytes, &f.DiskBytes, &paused)
	return f, paused, missing(err)
}

func SetHostFacts(ctx context.Context, tx *sqlitex.Tx, id string, f Facts, now int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE hosts SET os = nullif(?, ''), arch = nullif(?, ''), address = coalesce(address, nullif(?, '')), agent_version = ?,
		cores = ?, ram_total_bytes = nullif(?, 0), disk_total_bytes = nullif(?, 0), updated_at = ? WHERE id = ?`,
		f.OS, f.Arch, f.Address, f.AgentVersion, f.Cores, f.RAMBytes, f.DiskBytes, now, id)
	return err
}

func CountHosts(ctx context.Context, tx *sqlitex.Tx) (n int, err error) {
	err = tx.QueryRowContext(ctx, "SELECT count(*) FROM hosts").Scan(&n)
	return n, err
}

func HostNameTaken(ctx context.Context, tx *sqlitex.Tx, name string) (taken bool, err error) {
	err = tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM hosts WHERE name = ?)", name).Scan(&taken)
	return taken, err
}

type HostChange struct {
	Name, GroupID                          *string
	Role, Provider, Region, Address, Notes Text
	Paused                                 *bool
}

type Text struct {
	Set   bool
	Value string
}

func HostState(ctx context.Context, tx *sqlitex.Tx, id string) (name, group string, paused bool, err error) {
	err = tx.QueryRowContext(ctx, "SELECT name, group_id, paused_at IS NOT NULL FROM hosts WHERE id = ?", id).Scan(&name, &group, &paused)
	return name, group, paused, missing(err)
}

func UpdateHost(ctx context.Context, tx *sqlitex.Tx, id string, c HostChange, now int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE hosts SET name = coalesce(?1, name), group_id = coalesce(?2, group_id),
		role = iif(?3, nullif(?4, ''), role), provider = iif(?5, nullif(?6, ''), provider), region = iif(?7, nullif(?8, ''), region),
		address = iif(?9, nullif(?10, ''), address), notes = iif(?11, nullif(?12, ''), notes),
		paused_at = CASE ?13 WHEN 1 THEN coalesce(paused_at, ?14) WHEN 0 THEN NULL ELSE paused_at END, updated_at = ?14 WHERE id = ?15`,
		c.Name, c.GroupID, c.Role.Set, c.Role.Value, c.Provider.Set, c.Provider.Value, c.Region.Set, c.Region.Value,
		c.Address.Set, c.Address.Value, c.Notes.Set, c.Notes.Value, c.Paused, now, id)
	return err
}

func DeleteHost(ctx context.Context, tx *sqlitex.Tx, id string) (name string, err error) {
	err = tx.QueryRowContext(ctx, "DELETE FROM hosts WHERE id = ? RETURNING name", id).Scan(&name)
	return name, missing(err)
}

func HostBySecretHash(ctx context.Context, tx *sqlitex.Tx, hash string, id, name, groupID, groupName *string) error {
	return missing(tx.QueryRowContext(ctx, `SELECT h.id, h.name, g.id, g.name FROM hosts h JOIN groups g ON g.id = h.group_id
		WHERE h.agent_secret_hash = ?`, hash).Scan(id, name, groupID, groupName))
}

func AgentSecretHashes(ctx context.Context, tx *sqlitex.Tx) (map[string]string, error) {
	rows, err := tx.QueryContext(ctx, "SELECT agent_secret_hash, id FROM hosts")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	hosts := map[string]string{}
	for rows.Next() {
		var hash, id string
		if err := rows.Scan(&hash, &id); err != nil {
			return nil, err
		}
		hosts[hash] = id
	}
	return hosts, rows.Err()
}
