package sqlitex

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"modernc.org/sqlite"

	"github.com/18cygnus/hostwatch/internal/store/migrations"
)

const Staging = "restore.tmp"

var ErrUnsynced = errors.New("the new database is in place, but the disk did not confirm it")

func CheckSchema(ctx context.Context, path string, version int, fsys fs.FS) (err error) {
	if fsys == nil {
		fsys = migrations.FS
	}
	defer func() { err = withCause(ctx, err) }()
	s, err := loadSchema(fsys, "hostwatch", hostwatchAppID)
	if err != nil {
		return err
	}
	switch {
	case version > len(s.migrations):
		return ErrNewer
	case version < 1:
		return fmt.Errorf("%w: it names no schema version", ErrIntegrity)
	}
	expected := path + ".expected"
	defer os.Remove(expected)
	want, err := objects(ctx, expected, "", func(ctx context.Context, conn driver.Conn) error {
		return execAll(ctx, conn, []string{"PRAGMA synchronous = OFF"})
	}, s.migrations[:version])
	if err != nil {
		return err
	}
	got, err := objects(ctx, path, "?mode=ro&immutable=1", func(context.Context, driver.Conn) error { return nil }, nil)
	if damage := corrupted(err); damage != nil {
		return damage
	}
	if err != nil {
		return err
	}
	for _, name := range append(slices.Clone(got), want...) {
		if slices.Contains(got, name) != slices.Contains(want, name) {
			return fmt.Errorf("%w: %.80q is not as hostwatch.db version %d has it", ErrIntegrity, name, version)
		}
	}
	return nil
}

func objects(ctx context.Context, path, query string, setup func(context.Context, driver.Conn) error, apply []migration) (out []string, err error) {
	db, err := openPool(path, query, 1, setup)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	if apply != nil {
		if err := migrate(ctx, db, apply, nil); err != nil {
			return nil, err
		}
	}
	rows, err := db.QueryContext(ctx, `SELECT type || ' ' || name || ' on ' || tbl_name || ': ' || coalesce(sql, '') FROM sqlite_schema
		WHERE NOT (type = 'table' AND name GLOB 'sqlite_stat[14]' AND sql GLOB 'CREATE TABLE *')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var object string
		if err := rows.Scan(&object); err != nil {
			return nil, err
		}
		out = append(out, object)
	}
	return out, rows.Err()
}

var step = func(string) {}

func Replace(ctx context.Context, dir, staged string, at time.Time) (kept string, err error) {
	if err := settle(ctx, staged); err != nil {
		return "", err
	}
	live := filepath.Join(dir, "hostwatch.db")
	name, err := unused(live + ".before-restore-" + at.UTC().Format("20060102T150405Z"))
	if err != nil {
		return "", err
	}
	info, err := os.Lstat(live)
	exists := err == nil
	switch {
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return "", err
	case exists && !info.Mode().IsRegular():
		return "", fmt.Errorf("%s is not a regular file, move it away first", live)
	}
	copies, err := copyLogs(live, name)
	if err != nil {
		return "", errors.Join(err, removeAll(copies))
	}
	step("copied")
	if exists {
		switch err := settle(ctx, live); {
		case err == nil:
			if err := removeAll(copies); err != nil {
				return "", err
			}
			copies = nil
		case !errors.Is(err, ErrIntegrity) && !unreadable(err):
			return "", errors.Join(fmt.Errorf("%s: %w", live, err), removeAll(copies))
		}
		step("settled")
		if err := os.Link(live, name); err != nil {
			return "", err
		}
		kept = name
		step("kept")
	}
	if len(copies) > 0 {
		kept = name
	}
	if err := syncDir(dir); err != nil {
		return "", err
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if err := os.Remove(live + suffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
	}
	step("cleared")
	if err := syncDir(dir); err != nil {
		return "", err
	}
	if err := os.Rename(staged, live); err != nil {
		return "", err
	}
	step("swapped")
	if err := syncDir(dir); err != nil {
		return kept, fmt.Errorf("%w: %w", ErrUnsynced, err)
	}
	return kept, nil
}

func unreadable(err error) bool {
	var failed *sqlite.Error
	return errors.As(err, &failed) && failed.Code() != sqliteIOErrShmSize && (failed.Code()&0xff == sqliteError || failed.Code()&0xff == sqliteIOErr)
}

func copyLogs(live, name string) (made []string, err error) {
	for _, suffix := range []string{"-wal", "-journal"} {
		from, err := os.Open(live + suffix)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return made, err
		}
		defer from.Close()
		if info, err := from.Stat(); err != nil || info.Size() == 0 {
			if err != nil {
				return made, err
			}
			continue
		}
		to, err := os.OpenFile(name+suffix, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return made, err
		}
		made = append(made, name+suffix)
		_, err = io.Copy(to, from)
		if err := errors.Join(err, to.Sync(), to.Close()); err != nil {
			return made, err
		}
	}
	return made, nil
}

func removeAll(paths []string) error {
	var errs []error
	for _, path := range paths {
		errs = append(errs, os.Remove(path))
	}
	return errors.Join(errs...)
}

func unused(base string) (string, error) {
	name := base
	for n := 2; ; n++ {
		taken := false
		for _, suffix := range []string{"", "-wal", "-journal"} {
			switch _, err := os.Lstat(name + suffix); {
			case err == nil:
				taken = true
			case !errors.Is(err, fs.ErrNotExist):
				return "", err
			}
		}
		if !taken {
			return name, nil
		}
		name = fmt.Sprintf("%s-%d", base, n)
	}
}

func settle(ctx context.Context, path string) (err error) {
	db, err := openPool(path, "", 1, func(ctx context.Context, conn driver.Conn) error {
		return execAll(ctx, conn, []string{"PRAGMA busy_timeout = 5000"})
	})
	if err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, db.Close())
		if damage := corrupted(err); damage != nil {
			err = damage
		}
		err = withCause(ctx, err)
	}()
	var objects, busy, frames, moved int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema").Scan(&objects); err != nil {
		return err
	}
	if err := db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &frames, &moved); err != nil {
		return err
	}
	if busy != 0 {
		return errors.New("another program has the database open, close it and try again")
	}
	return nil
}

func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}
