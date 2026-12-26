package backup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/18cygnus/hostwatch/internal/audit"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/secrets"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const (
	NoKey    = "missing"
	OtherKey = "different"
)

var step = func(string) {}

type RestoreOptions struct {
	Archive, ConfigDir, DataDir string
	KeepAPITokens               bool
	KeepBackupTargets           bool
	Fetch                       func(context.Context, io.Writer) error
	Grace                       *time.Duration
	Clock                       clock.Clock
	Lookup                      func(string) (string, bool)

	migrations fs.FS
}

type Restored struct {
	Manifest
	storeconfig.RestoredState
	Kept, Key  string
	GraceUntil time.Time
}

func Restore(ctx context.Context, o RestoreOptions) (r Restored, err error) {
	if o.DataDir, err = filepath.Abs(o.DataDir); err != nil {
		return r, err
	}
	key, _, err := secrets.Load(o.ConfigDir, o.Lookup)
	switch {
	case errors.Is(err, secrets.ErrNoKey):
		r.Key = NoKey
	case err != nil:
		return r, err
	}
	name, staging := o.Archive, filepath.Join(o.DataDir, sqlitex.Staging)
	var lock *os.File
	defer func() {
		if lock != nil {
			os.RemoveAll(staging)
			lock.Close()
		}
	}()
	hold := func() error {
		if lock != nil {
			return nil
		}
		if lock, err = sqlitex.LockDir(o.DataDir); err != nil {
			return err
		}
		if err := os.RemoveAll(staging); err != nil {
			return err
		}
		if err := os.Mkdir(staging, 0o700); err != nil {
			return err
		}
		step("staging")
		return nil
	}
	if o.Fetch != nil {
		if err := hold(); err != nil {
			return r, err
		}
		o.Archive = filepath.Join(staging, "download.tar.gz")
		if err := fetch(ctx, o.Archive, o.Fetch); err != nil {
			return r, fmt.Errorf("%s: %w", name, err)
		}
		step("downloaded")
	}
	m, size, err := check(ctx, o.Archive)
	if err != nil {
		return r, fmt.Errorf("%s: %w", name, err)
	}
	r.Manifest = m
	if r.Key == "" && m.MasterKeyID != "" && key.ID() != m.MasterKeyID {
		r.Key = OtherKey
	}
	if err := hold(); err != nil {
		return r, err
	}

	staged := filepath.Join(staging, databaseEntry)
	if err := unpack(ctx, o.Archive, staged, m.SHA256); err != nil {
		return r, fmt.Errorf("%s: %w", name, err)
	}
	step("unpacked")
	if err := usable(ctx, staged, m.SchemaVersion, o.migrations); err != nil {
		return r, fmt.Errorf("%s, made by hostwatch %.40q: %w", name, m.AppVersion, err)
	}
	step("checked")

	now := o.Clock.Now()
	change := storeconfig.Restore{Now: now.Unix(), BackupAt: m.CreatedAt.Unix(), ArchiveSize: size, Trigger: m.Trigger, SHA256: m.SHA256,
		KeepAPITokens: o.KeepAPITokens}
	if !o.KeepBackupTargets {
		change.Outside = outside(o.DataDir)
	}
	if o.Grace != nil {
		change.GraceSeconds = new(int64(*o.Grace / time.Second))
	}
	var marked string
	defer func() {
		if marked != "" && err != nil && !errors.Is(err, sqlitex.ErrUnsynced) {
			os.Remove(marked)
		}
	}()
	if r.RestoredState, marked, err = prepare(ctx, staging, o.DataDir, o.migrations, o.Clock, change, m); err != nil {
		return r, fmt.Errorf("the database in the backup, made by hostwatch %.40q, could not be made ready: %w", m.AppVersion, err)
	}
	step("prepared")
	r.GraceUntil = now.Add(time.Duration(r.GraceSeconds) * time.Second)
	r.Kept, err = sqlitex.Replace(ctx, o.DataDir, staged, now)
	return r, err
}

func fetch(ctx context.Context, to string, from func(context.Context, io.Writer) error) error {
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()
	if err := from(ctx, out); err != nil {
		return err
	}
	return out.Close()
}

func unpack(ctx context.Context, archive, to, want string) error {
	in, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()
	hash := sha256.New()
	if _, _, _, err := read(ctx, in, io.MultiWriter(out, hash)); err != nil {
		return err
	}
	if hex.EncodeToString(hash.Sum(nil)) != want {
		return fmt.Errorf("%w: it changed while it was read", errArchive)
	}
	return out.Close()
}

func usable(ctx context.Context, database string, version int, migrations fs.FS) error {
	if err := sqlitex.CheckSchema(ctx, database, version, migrations); err != nil {
		return err
	}
	got, err := sqlitex.Inspect(ctx, database)
	if err == nil && got != version {
		err = fmt.Errorf("%w: the manifest says schema %d, the database has %d", errArchive, version, got)
	}
	return err
}

func outside(dataDir string) func(string) bool {
	roots := []string{dataDir}
	if real, err := filepath.EvalSymlinks(dataDir); err == nil {
		roots = append(roots, real)
	}
	return func(path string) bool {
		if !filepath.IsAbs(path) {
			path = filepath.Join(dataDir, path)
		}
		return !slices.ContainsFunc(roots, func(root string) bool {
			rel, err := filepath.Rel(root, path)
			return err == nil && filepath.IsLocal(rel)
		})
	}
}

func prepare(ctx context.Context, dir, dataDir string, migrations fs.FS, c clock.Clock, change storeconfig.Restore, m Manifest) (state storeconfig.RestoredState, marked string, err error) {
	db, err := sqlitex.Open(ctx, sqlitex.Options{Dir: dir, Migrations: migrations,
		PreUpgrade: func(context.Context, sqlitex.File) error { return nil }})
	if err != nil {
		return state, "", err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	err = db.Hostwatch.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		if state, err = storeconfig.ApplyRestore(ctx, tx, change); err != nil {
			return err
		}
		return audit.Write(tx, c.Now(), audit.Entry{ActorLabel: "cli", Action: "cli.restore", Meta: map[string]any{
			"backup_created_at": m.CreatedAt, "backup_trigger": m.Trigger, "backup_app_version": m.AppVersion,
			"keep_api_tokens": change.KeepAPITokens}})
	})
	if err != nil {
		return state, "", err
	}
	backups := filepath.Join(dataDir, defaultFolder)
	switch info, failed := os.Stat(backups); {
	case errors.Is(failed, fs.ErrNotExist):
	case failed != nil:
		err = failed
	case info.IsDir():
		marked, err = New(db.Hostwatch, dataDir, c, slog.New(slog.DiscardHandler)).markNew(ctx, backups)
	}
	return state, marked, err
}
