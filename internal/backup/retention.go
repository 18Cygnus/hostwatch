package backup

import (
	"context"
	"os"
	"path/filepath"
	"regexp"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

var (
	archiveName   = regexp.MustCompile(`^backup-\d{8}T\d{6}Z-([0-9a-f]{8})(-\d+)?\.tar\.gz$`)
	temporaryName = regexp.MustCompile(`^backup-(\d{8}T\d{6}Z-[0-9a-f]{8}(-\d+)?\.(db|tar\.gz)|verify-[0-9a-f]{8}-[0-9a-f]{8}-\d+)\.tmp(-journal|-wal|-shm)?$`)
)

func (s *Service) prune(ctx context.Context, keep int) error {
	var rows []storeconfig.KeptBackup
	if err := s.db.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		rows, err = storeconfig.KeptBackups(ctx, tx)
		return err
	}); err != nil {
		return err
	}
	there := s.folders().ask
	doomed := outdated(rows, keep, func(row storeconfig.KeptBackup) bool {
		path := s.resolve(row.Path)
		return there(path, func() bool {
			info, err := os.Lstat(path)
			return err == nil && info.Mode().IsRegular()
		})
	})
	if len(doomed) > 0 {
		if err := s.db.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
			for _, id := range doomed {
				if err := storeconfig.PruneBackup(ctx, tx, id, s.clock.Now().Unix()); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return s.sweep(ctx)
}

func outdated(rows []storeconfig.KeptBackup, keep int, there func(storeconfig.KeptBackup) bool) (doomed []string) {
	type upgrade struct {
		schema  int
		version string
	}
	upgrades := map[upgrade][]string{}
	kept := map[bool]int{}
	for _, row := range rows {
		if !there(row) {
			continue
		}
		nightly := row.Trigger == "scheduled"
		if !row.Unusable {
			kept[nightly]++
		}
		over := kept[nightly] > keep || row.Unusable && kept[nightly] >= keep
		if keep > 0 && over && !row.Held {
			doomed = append(doomed, row.ID)
		} else if row.Trigger == "pre_upgrade" && !row.Unusable {
			key := upgrade{row.SchemaVersion, row.AppVersion}
			upgrades[key] = append(upgrades[key], row.ID)
		}
	}
	for _, attempts := range upgrades {
		if len(attempts) > 2 {
			doomed = append(doomed, attempts[1:len(attempts)-1]...)
		}
	}
	return doomed
}

func (s *Service) sweep(ctx context.Context) error {
	var pruned []storeconfig.BackupRun
	if err := s.db.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		pruned, err = storeconfig.PrunedFiles(ctx, tx)
		return err
	}); err != nil {
		return err
	}
	removed := s.folders().ask
	for _, run := range pruned {
		path := s.resolve(*run.LocalPath)
		if !archiveName.MatchString(filepath.Base(path)) || !removed(path, func() bool { return s.remove(path) && syncFolder(filepath.Dir(path)) == nil }) {
			continue
		}
		if err := s.db.Writer.Do(ctx, func(tx *sqlitex.Tx) error { return storeconfig.ForgetBackupFile(ctx, tx, run.ID) }); err != nil {
			return err
		}
	}
	return nil
}
