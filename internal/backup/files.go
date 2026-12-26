package backup

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/secrets"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const unwritable = "The hub cannot write to this folder. " + systemdHint

var (
	ErrNotLocal = errors.New("backup: there is no local archive")
	ErrHung     = errors.New("backup: the backup folder does not answer")

	patience = 2 * time.Second
)

func answered[T any](s *Service, folder string, ask func() T) (out T, ok bool) {
	turn, _ := s.asking.LoadOrStore(filepath.Clean(folder), make(chan struct{}, 1))
	asking, limit := turn.(chan struct{}), clock.After(patience)
	select {
	case asking <- struct{}{}:
	case <-limit:
		return out, false
	}
	answer := make(chan T, 1)
	go func() {
		defer func() { <-asking }()
		answer <- ask()
	}()
	select {
	case out = <-answer:
		return out, true
	case <-limit:
		return out, false
	}
}

type folders struct {
	s    *Service
	hung map[string]bool
}

func (s *Service) folders() folders { return folders{s, map[string]bool{}} }

func (f folders) ask(path string, question func() bool) bool {
	dir := filepath.Dir(path)
	if f.hung[dir] {
		return false
	}
	yes, answering := answered(f.s, dir, question)
	f.hung[dir] = !answering
	return yes
}

func (s *Service) Free(dir string) *int64 {
	folder := s.resolve(dir)
	free, _ := answered(s, folder, func() *int64 {
		var disk syscall.Statfs_t
		if syscall.Statfs(folder, &disk) != nil {
			return nil
		}
		free := int64(disk.Bavail) * disk.Bsize
		return &free
	})
	return free
}

func (s *Service) Local(runs ...storeconfig.BackupRun) []bool {
	out, ask := make([]bool, len(runs)), s.folders().ask
	for i, run := range runs {
		if run.Status == "ok" && run.LocalDeletedAt == nil && run.LocalPath != nil {
			out[i] = ask(s.resolve(*run.LocalPath), func() bool { _, ok := s.local(run); return ok })
		}
	}
	return out
}

func (s *Service) home(run storeconfig.BackupRun) string {
	if run.LocalPath == nil {
		return ""
	}
	return filepath.Dir(s.resolve(*run.LocalPath))
}

func (s *Service) local(run storeconfig.BackupRun) (path string, ok bool) {
	if run.Status != "ok" || run.LocalDeletedAt != nil || run.LocalPath == nil {
		return "", false
	}
	path = s.resolve(*run.LocalPath)
	info, err := os.Lstat(path)
	return path, err == nil && info.Mode().IsRegular() && archiveName.MatchString(filepath.Base(path))
}

func (s *Service) Open(run storeconfig.BackupRun) (*os.File, error) {
	type opened struct {
		file *os.File
		err  error
	}
	got, answering := answered(s, s.home(run), func() opened {
		path, ok := s.local(run)
		if !ok {
			return opened{err: ErrNotLocal}
		}
		file, err := openArchive(path)
		return opened{file, err}
	})
	if !answering {
		return nil, ErrHung
	}
	return got.file, got.err
}

func openArchive(path string) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ELOOP) {
		err = ErrNotLocal
	}
	return file, err
}

type Verification struct {
	OK, SHAMatches, Unusable bool
	Integrity, MasterKeyID   string
	At                       time.Time
}

func (s *Service) Verify(ctx context.Context, run storeconfig.BackupRun) (v Verification, err error) {
	archive, err := s.Open(run)
	if err != nil {
		return v, err
	}
	defer archive.Close()
	select {
	case s.verifying <- struct{}{}:
		defer func() { <-s.verifying }()
	case <-ctx.Done():
		return v, ctx.Err()
	}
	if v, err = s.examine(ctx, run, archive); err != nil {
		return v, err
	}
	v.At = s.clock.Now()
	if v.OK || v.Unusable {
		err = s.db.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
			return storeconfig.RecordVerification(ctx, tx, run.ID, v.OK, v.At.Unix())
		})
	}
	return v, err
}

func (s *Service) examine(ctx context.Context, run storeconfig.BackupRun, archive *os.File) (v Verification, err error) {
	condemned := func(why string) (Verification, error) {
		v.Unusable, v.Integrity = true, why+"; this backup cannot be used"
		return v, nil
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
			return v, nil
		case errors.Is(err, sqlitex.ErrIntegrity):
			return condemned("failed")
		case errors.Is(err, errArchive):
			return condemned("not checked: the archive does not hold what a hostwatch backup holds")
		}
		return condemned("not checked: the archive is damaged or cut short")
	}
	m, sum, _, err := read(ctx, archive, io.Discard)
	if err != nil {
		return refused(err)
	}
	v.MasterKeyID = m.MasterKeyID
	v.SHAMatches = sum == m.SHA256
	if !v.SHAMatches || run.SHA256 == nil || sum != *run.SHA256 {
		return condemned("not checked: the database in the archive is not the one this backup recorded")
	}
	plan, err := s.plan(ctx)
	if err != nil {
		return v, err
	}
	unpacked, err := os.CreateTemp(filepath.Dir(archive.Name()), "backup-verify-"+tag(plan.InstanceID)+"-"+s.process+"-*.tmp")
	if err != nil {
		return refused(err)
	}
	defer os.Remove(unpacked.Name())
	defer unpacked.Close()
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return refused(err)
	}
	if _, _, _, err := read(ctx, archive, unpacked); err != nil {
		return refused(err)
	}
	if _, err := inspect(ctx, unpacked.Name()); err != nil {
		if !errors.Is(err, sqlitex.ErrIntegrity) {
			err = &fs.PathError{Op: "inspect", Path: unpacked.Name(), Err: err}
		}
		return refused(err)
	}
	v.OK, v.Integrity = true, "ok"
	return v, nil
}

func (s *Service) CheckFolder(ctx context.Context, folder, configDir string, lookup func(string) (string, bool)) (problem string) {
	problem, answering := answered(s, s.resolve(folder), func() string { return s.checkFolder(ctx, folder, configDir, lookup) })
	if !answering {
		return "The folder does not answer. Is its disk or network share connected?"
	}
	return problem
}

func (s *Service) checkFolder(ctx context.Context, folder, configDir string, lookup func(string) (string, bool)) (problem string) {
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
		return unwritable
	}
	if err := errors.Join(probe.Close(), os.Remove(probe.Name())); err != nil {
		return unwritable
	}
	claim := fresh
	if !fresh {
		if claim, err = s.unused(ctx, dir); err != nil {
			return "The folder cannot be checked."
		}
	}
	var other unmarked
	switch err := s.mark(ctx, dir, claim); {
	case errors.As(err, &other):
		return "Cannot be used, " + other.Error() + "."
	case err != nil:
		return unwritable
	}
	if _, service := lookup("INVOCATION_ID"); service && !s.holds(real) {
		s.log.Warn("the backup folder is outside the data folder. "+systemdHint, "folder", real)
	}
	return ""
}

func (s *Service) holds(folder string) bool {
	data, err := filepath.EvalSymlinks(s.dataDir)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(data, folder)
	return err == nil && filepath.IsLocal(rel)
}
