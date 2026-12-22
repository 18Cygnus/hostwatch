package sqlitex

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/version"
)

const foreignKeysOff = "-- hostwatch:foreign_keys=off"

type schema struct {
	applicationID int64
	pragmas       []string
	migrations    []migration
}

type migration struct {
	name, checksum, body string
	foreignKeysOff       bool
}

func loadSchema(fsys fs.FS, dir string, applicationID int64) (schema, error) {
	s := schema{applicationID: applicationID}
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return s, err
	}
	for i, entry := range entries {
		name, ok := strings.CutPrefix(strings.TrimSuffix(entry.Name(), ".sql"), fmt.Sprintf("%04d_", i+1))
		if !ok {
			return s, fmt.Errorf("migration %s/%s: want number %04d", dir, entry.Name(), i+1)
		}
		data, err := fs.ReadFile(fsys, path.Join(dir, entry.Name()))
		if err != nil {
			return s, err
		}
		sum := sha256.Sum256(data)
		m := migration{name: name, checksum: hex.EncodeToString(sum[:]), body: string(data)}
		m.foreignKeysOff = strings.HasPrefix(m.body, foreignKeysOff)
		if i == 0 {
			prelude, body, ok := strings.Cut(m.body, "\nCREATE ")
			if !ok {
				return s, fmt.Errorf("migration %s/%s: no CREATE statement", dir, entry.Name())
			}
			m.body = "CREATE " + body
			for line := range strings.Lines(prelude) {
				if strings.HasPrefix(line, "PRAGMA ") {
					s.pragmas = append(s.pragmas, strings.TrimSpace(line))
				}
			}
		}
		s.migrations = append(s.migrations, m)
	}
	return s, nil
}

func checkEngine(v string) error {
	var major, minor int
	if _, err := fmt.Sscanf(v, "%d.%d", &major, &minor); err != nil {
		return fmt.Errorf("sqlite version %q: %w", v, err)
	}
	if major < 3 || major == 3 && minor < 38 {
		return fmt.Errorf("sqlite %s is too old, hostwatch needs 3.38 or newer", v)
	}
	return nil
}

func migrate(ctx context.Context, db *sql.DB, all []migration, preUpgrade func() error) error {
	var engine string
	var tracked bool
	if err := db.QueryRowContext(ctx, "SELECT sqlite_version(), EXISTS(SELECT 1 FROM sqlite_schema WHERE name = 'schema_migrations')").Scan(&engine, &tracked); err != nil {
		return err
	}
	if err := checkEngine(engine); err != nil {
		return err
	}
	applied := 0
	if tracked {
		var err error
		if applied, err = verifyApplied(ctx, db, all); err != nil {
			return err
		}
	}
	if applied > 0 && applied < len(all) && preUpgrade != nil {
		var configured bool
		if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM hub_settings WHERE setup_completed_at IS NOT NULL)").Scan(&configured); err != nil {
			return err
		}
		if configured {
			if err := preUpgrade(); err != nil {
				return fmt.Errorf("pre-upgrade hook failed, no migration applied: %w", err)
			}
		}
	}
	for i := applied; i < len(all); i++ {
		if err := apply(ctx, db, i+1, all[i]); err != nil {
			return fmt.Errorf("migration %04d_%s: %w", i+1, all[i].name, err)
		}
	}
	return nil
}

func verifyApplied(ctx context.Context, db *sql.DB, all []migration) (applied int, err error) {
	var newest int
	if err := db.QueryRowContext(ctx, "SELECT coalesce(max(version), 0) FROM schema_migrations").Scan(&newest); err != nil {
		return 0, err
	}
	if newest > len(all) {
		return 0, errors.New("database was written by a newer hostwatch; install the latest version or restore a backup")
	}
	rows, err := db.QueryContext(ctx, "SELECT version, checksum FROM schema_migrations ORDER BY version")
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var v int
		var checksum string
		if err := rows.Scan(&v, &checksum); err != nil {
			return 0, err
		}
		if v != applied+1 || checksum != all[applied].checksum {
			return 0, fmt.Errorf("applied migration %d does not match this binary; applied migrations must not be edited", v)
		}
		applied++
	}
	return applied, rows.Err()
}

func apply(ctx context.Context, db *sql.DB, number int, m migration) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if m.foreignKeysOff {
		var enforced int
		if err := conn.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&enforced); err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx, "PRAGMA foreign_keys = OFF"); err != nil {
			return err
		}
		defer conn.ExecContext(context.WithoutCancel(ctx), fmt.Sprintf("PRAGMA foreign_keys = %d", enforced))
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	start := clock.Real{}.Now()
	if _, err := tx.ExecContext(ctx, m.body); err != nil {
		return err
	}
	if m.foreignKeysOff {
		rows, err := tx.QueryContext(ctx, "PRAGMA foreign_key_check")
		if err != nil {
			return err
		}
		defer rows.Close()
		if rows.Next() {
			return errors.New("foreign_key_check found broken references")
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations (version, name, checksum, app_version, duration_ms) VALUES (?, ?, ?, ?, ?)",
		number, m.name, m.checksum, version.Version, clock.Real{}.Now().Sub(start).Milliseconds()); err != nil {
		return err
	}
	return tx.Commit()
}
