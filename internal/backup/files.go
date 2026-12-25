package backup

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/18cygnus/hostwatch/internal/secrets"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

var ErrNotLocal = errors.New("backup: there is no local archive")

func (s *Service) Folder(dir string) string { return s.resolve(dir) }

func (s *Service) Local(run storeconfig.BackupRun) (path string, ok bool) {
	if run.Status != "ok" || run.LocalDeletedAt != nil || run.LocalPath == nil {
		return "", false
	}
	path = s.resolve(*run.LocalPath)
	info, err := os.Lstat(path)
	return path, err == nil && info.Mode().IsRegular() && archiveName.MatchString(filepath.Base(path))
}

func (s *Service) Open(run storeconfig.BackupRun) (*os.File, error) {
	path, ok := s.Local(run)
	if !ok {
		return nil, ErrNotLocal
	}
	return os.Open(path)
}

type Verification struct {
	OK, SHAMatches         bool
	Integrity, MasterKeyID string
}

func (s *Service) Verify(ctx context.Context, run storeconfig.BackupRun) (v Verification, err error) {
	path, ok := s.Local(run)
	if !ok {
		return v, ErrNotLocal
	}
	select {
	case s.verifying <- struct{}{}:
		defer func() { <-s.verifying }()
	case <-ctx.Done():
		return v, ctx.Err()
	}
	refused := func(err error) (Verification, error) {
		if ctx.Err() != nil {
			return v, ctx.Err()
		}
		s.log.Warn("backup did not verify", "backup_id", run.ID, "error", err)
		var disk *fs.PathError
		switch {
		case errors.As(err, &disk):
			v.Integrity = "not checked: the archive could not be read or unpacked on this machine"
		case errors.Is(err, sqlitex.ErrIntegrity):
			v.Integrity = "failed"
		case errors.Is(err, errArchive):
			v.Integrity = "not checked: the archive does not hold what a hostwatch backup holds"
		default:
			v.Integrity = "not checked: the archive is damaged or cut short"
		}
		return v, nil
	}
	m, sum, _, err := read(ctx, path, io.Discard)
	if err != nil {
		return refused(err)
	}
	v.MasterKeyID = m.MasterKeyID
	v.SHAMatches = sum == m.SHA256
	if !v.SHAMatches || run.SHA256 == nil || sum != *run.SHA256 {
		v.Integrity = "not checked: the database in the archive is not the one this backup recorded"
		return v, nil
	}
	plan, err := s.plan(ctx)
	if err != nil {
		return v, err
	}
	unpacked, err := os.CreateTemp(filepath.Dir(path), "backup-verify-"+tag(plan.InstanceID)+"-*.tmp")
	if err != nil {
		return refused(err)
	}
	defer os.Remove(unpacked.Name())
	defer unpacked.Close()
	if _, _, _, err := read(ctx, path, unpacked); err != nil {
		return refused(err)
	}
	if _, err := sqlitex.Inspect(ctx, unpacked.Name()); err != nil {
		return refused(err)
	}
	v.OK, v.Integrity = true, "ok"
	return v, nil
}

func (s *Service) CheckFolder(ctx context.Context, folder, configDir string, lookup func(string) (string, bool)) (problem string) {
	dir, fresh := filepath.Clean(s.resolve(folder)), false
	if folder == defaultFolder {
		var err error
		if fresh, err = s.makeDefault(dir); err != nil {
			return "The folder cannot be created."
		}
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return "The folder does not exist."
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "The folder does not exist."
	}
	config, err := filepath.EvalSymlinks(configDir)
	if err != nil {
		config = configDir
	}
	if config, err = filepath.Abs(config); err != nil {
		return "The config folder cannot be found."
	}
	if rel, err := filepath.Rel(config, real); err == nil && filepath.IsLocal(rel) {
		return "Must not be the config folder or a folder in it."
	}
	if err := secrets.CheckOutside(real, configDir, lookup); err != nil {
		return "Must not hold the config folder or the master key."
	}
	probe, err := os.CreateTemp(real, ".hostwatch-probe-*")
	if err != nil {
		return "The hub cannot write to this folder."
	}
	if err := errors.Join(probe.Close(), os.Remove(probe.Name())); err != nil {
		return "The hub cannot write to this folder."
	}
	switch err := s.mark(ctx, dir, fresh); {
	case errors.Is(err, errUnmarked):
		return "Cannot be used, " + errUnmarked.Error() + "."
	case err != nil:
		return "The hub cannot write to this folder."
	}
	return ""
}
