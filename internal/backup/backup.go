package backup

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/ids"
	"github.com/18cygnus/hostwatch/internal/secrets"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/version"
)

const (
	tick          = 5 * time.Second
	backoff       = 10 * time.Minute
	recordTimeout = 10 * time.Second
	defaultFolder = "backups"
	stampLayout   = "20060102T150405Z"
	interrupted   = "interrupted"
	damaged       = "integrity_check_failed"
	marker        = ".hostwatch"
	missing       = "folder_missing"
	otherFailure  = "backup_failed"
	readOnly      = "folder_not_writable"
	systemdHint   = "With systemd the service also has to be allowed to write there: see “Backups on another disk” in docs/deploy/hub.md."
)

var (
	ErrBusy     = errors.New("backup: a backup is already running")
	errDeadDisk = errors.New("the disk behind the backup folder does not work")
	waitNotice  = time.Minute
	errTooLarge = errors.New("backup: hostwatch.db is over 2 GiB, more than a restore accepts")

	syncFile = (*os.File).Sync
	inspect  = sqlitex.Inspect
)

type Service struct {
	Changed  func()
	Key      secrets.Key
	Outbound Outbound

	db        sqlitex.File
	dataDir   string
	clock     clock.Clock
	log       *slog.Logger
	busy      atomic.Bool
	unsettled atomic.Bool
	manual    chan storeconfig.BackupRun
	verifying chan struct{}
	asking    sync.Map
	process   string
	again     chan struct{}
	sending   atomic.Pointer[context.CancelFunc]
}

func New(db sqlitex.File, dataDir string, c clock.Clock, log *slog.Logger) *Service {
	var process [4]byte
	rand.Read(process[:])
	return &Service{Changed: func() {}, db: db, dataDir: dataDir, clock: c, log: log, process: hex.EncodeToString(process[:]),
		manual: make(chan storeconfig.BackupRun, 1), verifying: make(chan struct{}, 1), again: make(chan struct{}, 1)}
}

func (s *Service) Run(ctx context.Context, timers clock.Timers) {
	if s.busy.CompareAndSwap(false, true) {
		s.Recover(ctx)
		s.busy.Store(false)
	} else {
		s.unsettled.Store(true)
	}
	if s.Outbound != nil {
		var uploads sync.WaitGroup
		defer uploads.Wait()
		uploads.Go(func() { s.upload(ctx, timers) })
	}
	var quietUntil time.Duration
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
		case run := <-s.manual:
			s.finish(ctx, run)
			s.busy.Store(false)
		case <-timers.After(tick):
			if timers.Elapsed() < quietUntil || !s.busy.CompareAndSwap(false, true) {
				continue
			}
			if err := s.scheduled(ctx); err != nil && ctx.Err() == nil {
				s.log.Error("scheduled backup failed", "error", err)
				quietUntil = timers.Elapsed() + backoff
			}
			s.busy.Store(false)
		}
	}
}

func (s *Service) scheduled(ctx context.Context) error {
	if s.unsettled.Load() {
		if err := s.settle(ctx); err != nil {
			return err
		}
	}
	due, err := s.due(ctx)
	if err != nil || !due {
		return err
	}
	if err := s.settle(ctx); err != nil {
		return err
	}
	run, err := s.begin(ctx, "scheduled", nil, nil)
	if err != nil {
		return err
	}
	return s.finish(ctx, run)
}

func (s *Service) Start(ctx context.Context, userID string, also func(*sqlitex.Tx, storeconfig.BackupRun) error) (storeconfig.BackupRun, error) {
	if !s.busy.CompareAndSwap(false, true) {
		return storeconfig.BackupRun{}, ErrBusy
	}
	run, err := s.begin(ctx, "manual", &userID, also)
	if err != nil {
		s.busy.Store(false)
		return run, err
	}
	s.manual <- run
	return run, nil
}

func (s *Service) PreUpgrade(ctx context.Context) error {
	folder, err := s.beforeUpgrade(ctx, false)
	if err != nil && folder != "" {
		return fmt.Errorf("%w; %s", err, s.advice(err, folder))
	}
	return err
}

func (s *Service) PreMetrics(ctx context.Context) error {
	_, err := s.beforeUpgrade(ctx, true)
	return err
}

func (s *Service) beforeUpgrade(ctx context.Context, mustAnswer bool) (folder string, err error) {
	s.Recover(ctx)
	plan, err := s.plan(ctx)
	if err != nil {
		return "", err
	}
	if !plan.PreUpgrade {
		s.log.Warn("the backup before an upgrade is switched off, migrating without it")
		return "", nil
	}
	folder = s.resolve(plan.LocalDir)
	if mustAnswer {
		if _, answers := answered(s, folder, func() error { _, err := os.Lstat(filepath.Join(folder, s.process)); return err }); !answers {
			return folder, fmt.Errorf("%s does not answer: is its disk or network share connected?", folder)
		}
	}
	defer s.sayWhileWaiting(folder)()
	run, err := s.begin(ctx, "pre_upgrade", nil, nil)
	if err == nil {
		err = s.finish(ctx, run)
	}
	return folder, err
}

func (s *Service) sayWhileWaiting(folder string) (stop func()) {
	done, gone := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(gone)
		for {
			select {
			case <-done:
				return
			case <-clock.After(waitNotice):
				s.log.Warn("still waiting for the backup made before the upgrade: if the folder is on a network share or a removable disk, is it connected?",
					"folder", folder)
			}
		}
	}()
	return func() {
		close(done)
		<-gone
	}
}

func (s *Service) advice(err error, folder string) string {
	switch reason(err) {
	case damaged:
		return "hostwatch.db itself is damaged: keep a copy of " + s.dataDir + " and restore your newest backup from " + folder
	case missing:
		return "connect the disk that holds " + folder + " or create that folder and start this version again, or run the version you had before"
	}
	next := fmt.Sprintf("free space in %s and %s or make them writable and start this version again, or run the version you had before", s.dataDir, folder)
	if reason(err) == readOnly {
		next += ". " + systemdHint
	}
	return next
}

func (s *Service) Recover(ctx context.Context) {
	if err := s.settle(ctx); err != nil && ctx.Err() == nil {
		s.log.Error("interrupted backups were not tidied up", "error", err)
	}
	plan, err := s.plan(ctx)
	if err != nil {
		return
	}
	var kept []storeconfig.KeptBackup
	if err := s.db.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		kept, err = storeconfig.KeptBackups(ctx, tx)
		return err
	}); err != nil {
		return
	}
	dirs := map[string]bool{s.resolve(plan.LocalDir): true}
	for _, row := range kept {
		dirs[filepath.Dir(s.resolve(row.Path))] = true
	}
	mine, inUse := "-"+tag(plan.InstanceID), "-"+s.process+"-"
	for dir := range dirs {
		answered(s, dir, func() bool {
			entries, err := os.ReadDir(dir)
			for _, entry := range entries {
				if name := entry.Name(); temporaryName.MatchString(name) && strings.Contains(name, mine) && !strings.Contains(name, inUse) {
					s.remove(filepath.Join(dir, name))
				}
			}
			return err == nil
		})
	}
}

func (s *Service) settle(ctx context.Context) error {
	var unsettled []storeconfig.BackupRun
	if err := s.db.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		unsettled, err = storeconfig.UnsettledBackups(ctx, tx)
		return err
	}); err != nil {
		return err
	}
	there := s.folders().ask
	for _, run := range unsettled {
		var sum string
		var size int64
		whole := false
		if run.LocalPath != nil {
			path := s.resolve(*run.LocalPath)
			if there(path, func() bool {
				s.removeTemporaries(path)
				_, err := os.Lstat(path)
				return err == nil
			}) {
				m, unpacked, err := check(ctx, path)
				sum, size = m.SHA256, unpacked
				if err == nil {
					err = syncFolder(filepath.Dir(path))
				}
				whole = err == nil
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !whole && run.Status != "running" {
			continue
		}
		plan, err := s.plan(ctx)
		if err != nil {
			return err
		}
		record := func(tx *sqlitex.Tx) error {
			return storeconfig.BackupSucceeded(ctx, tx, run.ID, sum, size, max(run.StartedAt, plan.LastSuccessAt))
		}
		if !whole {
			record = func(tx *sqlitex.Tx) error {
				return storeconfig.BackupFailed(ctx, tx, run.ID, interrupted, s.clock.Now().Unix())
			}
		}
		if err := s.db.Writer.Do(ctx, record); err != nil {
			return err
		}
	}
	s.unsettled.Store(false)
	return s.sweep(ctx)
}

func (s *Service) plan(ctx context.Context) (plan storeconfig.BackupPlan, err error) {
	err = s.db.Reader.Do(ctx, func(tx *sqlitex.Tx) error {
		plan, err = storeconfig.ReadBackupPlan(ctx, tx)
		return err
	})
	return plan, err
}

func (s *Service) resolve(path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(s.dataDir, path)
}

func (s *Service) begin(ctx context.Context, trigger string, userID *string, also func(*sqlitex.Tx, storeconfig.BackupRun) error) (storeconfig.BackupRun, error) {
	plan, err := s.plan(ctx)
	if err != nil {
		return storeconfig.BackupRun{}, err
	}
	now := s.clock.Now()
	stem := "backup-" + now.UTC().Format(stampLayout) + "-" + tag(plan.InstanceID)
	name := stem + ".tar.gz"
	dir := s.resolve(plan.LocalDir)
	for n := 2; ; n++ {
		var listed bool
		if err := s.db.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
			listed, err = storeconfig.BackupNameListed(ctx, tx, name)
			return err
		}); err != nil {
			return storeconfig.BackupRun{}, err
		}
		if !listed {
			if taken, _ := answered(s, dir, func() bool {
				_, err := os.Lstat(filepath.Join(dir, name))
				return err == nil
			}); !taken {
				break
			}
		}
		name = fmt.Sprintf("%s-%d.tar.gz", stem, n)
	}
	path := filepath.Join(plan.LocalDir, name)
	run := storeconfig.BackupRun{ID: ids.New(ids.Backup, now), Trigger: trigger, Status: "running", AppVersion: version.Version, S3Status: "none",
		StartedAt: now.Unix(), SchemaVersion: plan.SchemaVersion, LocalPath: &path, RequestedBy: userID}
	if plan.MasterKeyID != "" {
		run.MasterKeyID = &plan.MasterKeyID
	}
	err = s.db.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		if err := storeconfig.InsertBackupRun(ctx, tx, run); err != nil || also == nil {
			return err
		}
		return also(tx, run)
	})
	return run, err
}

func (s *Service) finish(ctx context.Context, run storeconfig.BackupRun) error {
	defer s.Changed()
	sum, size, keep, err := s.archive(ctx, run)
	record, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
	defer cancel()
	if err != nil {
		if reason(err) == otherFailure && goneDisk(filepath.Dir(s.resolve(*run.LocalPath))) {
			err = fmt.Errorf("%w: %w", errDeadDisk, err)
		}
		reason := reason(err)
		said := []any{"backup_id", run.ID, "trigger", run.Trigger, "reason", reason, "error", err}
		if reason == readOnly {
			said = append(said, "hint", systemdHint)
		}
		s.log.Error("backup failed", said...)
		if failed := s.db.Writer.Do(record, func(tx *sqlitex.Tx) error {
			return storeconfig.BackupFailed(record, tx, run.ID, reason, s.clock.Now().Unix())
		}); failed != nil {
			s.unsettled.Store(true)
			s.log.Error("the failed backup was not recorded", "backup_id", run.ID, "error", failed)
		}
		return fmt.Errorf("backup failed (%s): %w", reason, err)
	}
	if err := s.db.Writer.Do(record, func(tx *sqlitex.Tx) error {
		return storeconfig.BackupSucceeded(record, tx, run.ID, sum, size, s.clock.Now().Unix())
	}); err != nil {
		s.unsettled.Store(true)
		return fmt.Errorf("the backup was written but not recorded: %w", err)
	}
	if run.Trigger == "pre_upgrade" {
		keep = 0
	}
	if err := s.prune(record, keep); err != nil {
		s.log.Error("old backups were not removed", "error", err)
	}
	s.Retry()
	s.log.Info("backup made", "backup_id", run.ID, "trigger", run.Trigger, "path", s.resolve(*run.LocalPath), "size_bytes", size)
	return nil
}

func (s *Service) archive(ctx context.Context, run storeconfig.BackupRun) (sum string, size int64, keep int, err error) {
	plan, err := s.plan(ctx)
	if err != nil {
		return "", 0, 0, err
	}
	final := s.resolve(*run.LocalPath)
	dir := filepath.Dir(final)
	if err := s.claim(ctx, dir); err != nil {
		return "", 0, 0, err
	}
	stem := strings.TrimSuffix(final, ".tar.gz")
	database, packed := stem+".db.tmp", stem+".tar.gz.tmp"
	defer s.removeTemporaries(final)
	if err := s.db.Reader.VacuumInto(ctx, database); err != nil {
		return "", 0, 0, err
	}
	schema, err := inspect(ctx, database)
	if err != nil {
		return "", 0, 0, err
	}
	m := Manifest{FormatVersion: 1, CreatedAt: time.Unix(run.StartedAt, 0).UTC(), AppVersion: run.AppVersion, SchemaVersion: schema,
		InstanceID: plan.InstanceID, MasterKeyID: plan.MasterKeyID, Trigger: run.Trigger}
	if run.Trigger == "pre_upgrade" && plan.PreviousVersion != run.AppVersion {
		m.Previous = plan.PreviousVersion
	}
	sum, size, err = write(ctx, packed, database, m)
	if err != nil {
		return "", 0, 0, err
	}
	if err := os.Rename(packed, final); err != nil {
		return "", 0, 0, err
	}
	if err := syncFolder(dir); err != nil {
		s.remove(final)
		return "", 0, 0, err
	}
	return sum, size, plan.KeepCount, nil
}

func (s *Service) claim(ctx context.Context, dir string) (err error) {
	claim := false
	if dir == filepath.Join(s.dataDir, defaultFolder) {
		if claim, err = s.makeDefault(dir); err == nil && !claim {
			claim, err = s.unused(ctx, dir)
		}
		if err != nil {
			return err
		}
	}
	return s.mark(ctx, dir, claim)
}

func (s *Service) makeDefault(dir string) (fresh bool, err error) {
	if err := os.Mkdir(dir, 0o700); err == nil {
		return true, syncFolder(s.dataDir)
	} else if !errors.Is(err, fs.ErrExist) {
		return false, err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return false, err
	}
	if info.IsDir() && info.Mode().Perm() != 0o700 {
		if err := os.Chmod(dir, 0o700); err != nil {
			s.log.Warn("other users of this machine may read the names of the backups", "error", err)
		}
	}
	return false, nil
}

type unmarked struct{ file string }

func (u unmarked) Error() string {
	return "the folder is not marked for this hub: is its disk mounted? If the disk is back, restart the hub. If this is the right folder, make an empty file named " + u.file + " in it"
}

func (s *Service) mark(ctx context.Context, dir string, claim bool) error {
	plan, err := s.plan(ctx)
	if err != nil {
		return err
	}
	name := markName(plan.InstanceID)
	path := filepath.Join(dir, name)
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if !claim {
		return fmt.Errorf("%s: %w", dir, unmarked{name})
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	return errors.Join(syncFile(f), f.Close())
}

func markName(instance string) string { return marker + "-" + tag(instance) }

func (s *Service) markNew(ctx context.Context, dir string) (made string, err error) {
	plan, err := s.plan(ctx)
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, markName(plan.InstanceID))
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		made = path
	}
	return made, s.mark(ctx, dir, true)
}

func (s *Service) unused(ctx context.Context, dir string) (bool, error) {
	var rows []storeconfig.KeptBackup
	err := s.db.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		rows, err = storeconfig.KeptBackups(ctx, tx)
		return err
	})
	return !slices.ContainsFunc(rows, func(row storeconfig.KeptBackup) bool { return filepath.Dir(s.resolve(row.Path)) == dir }), err
}

func tag(instance string) string { return instance[:min(8, len(instance))] }

func (s *Service) removeTemporaries(final string) {
	stem := strings.TrimSuffix(final, ".tar.gz")
	for _, suffix := range []string{".db.tmp", ".db.tmp-journal", ".db.tmp-wal", ".db.tmp-shm", ".tar.gz.tmp"} {
		s.remove(stem + suffix)
	}
}

func (s *Service) remove(path string) bool {
	err := os.Remove(path)
	if err == nil || errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return true
	}
	s.log.Warn("a file in the backup folder was not removed", "path", path, "error", err)
	return false
}

func goneDisk(dir string) bool {
	probe, err := os.CreateTemp(dir, marker+"-probe-*")
	if err == nil {
		defer os.Remove(probe.Name())
		_, err = probe.WriteString("probe")
		err = errors.Join(err, syncFile(probe), probe.Close())
	}
	return errors.Is(err, syscall.EIO) || errors.Is(err, syscall.ENODEV) || errors.Is(err, syscall.ENXIO) ||
		errors.Is(err, syscall.ESTALE) || errors.Is(err, syscall.ENOTCONN)
}

func syncFolder(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(syncFile(f), f.Close())
}

func reason(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return interrupted
	case errors.Is(err, sqlitex.ErrIntegrity):
		return damaged
	case errors.Is(err, errTooLarge):
		return "database_too_large"
	case errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT):
		return "disk_full"
	case errors.Is(err, fs.ErrPermission), errors.Is(err, syscall.EROFS):
		return readOnly
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR), errors.Is(err, errDeadDisk), errors.As(err, new(unmarked)):
		return missing
	}
	return otherFailure
}
