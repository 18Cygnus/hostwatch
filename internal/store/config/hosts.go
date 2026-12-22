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
