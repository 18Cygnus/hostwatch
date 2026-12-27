package cli

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/18cygnus/hostwatch/internal/backup"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/secrets"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func restoreRun(args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	code := Run(append([]string{"restore"}, args...), &out, &errb)
	return code, out.String(), errb.String()
}

func backedUp(t *testing.T) (config, data, archive string) {
	t.Helper()
	config, data = t.TempDir(), t.TempDir()
	key, err := secrets.Create(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: data})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Hostwatch.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
		for _, statement := range []string{
			"UPDATE secret_meta SET master_key_id = '" + key.ID() + "'",
			"UPDATE hub_settings SET setup_completed_at = 1",
			"INSERT INTO users (id, email, display_name, role, created_via) VALUES ('usr_00000000000000000000000001', 'owner@example.net', 'O', 'admin', 'bootstrap')",
			"INSERT INTO invites (id, token_hash, token_prefix, role, expires_at) VALUES ('inv_00000000000000000000000001', printf('%064d', 1), 'hwi_TEST', 'viewer', 9999999999)",
		} {
			if _, err := tx.Exec(statement); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := backup.New(db.Hostwatch, data, clock.Real{}, slog.New(slog.DiscardHandler)).PreUpgrade(t.Context()); err != nil {
		t.Fatal(err)
	}
	found, err := filepath.Glob(filepath.Join(data, "backups", "backup-*.tar.gz"))
	if err != nil || len(found) != 1 {
		t.Fatal(found, err)
	}
	return config, data, found[0]
}

func says(t *testing.T, text string, wanted ...string) {
	t.Helper()
	for _, want := range wanted {
		if !strings.Contains(text, want) {
			t.Errorf("does not say %q:\n%s", want, text)
		}
	}
}

func TestFR_BACKUP_10_2_TheOutputNamesTheBackupTheUsersAndWhatWorksAgain(t *testing.T) {
	config, _, archive := backedUp(t)
	data := t.TempDir()
	code, out, errb := restoreRun("--from", archive, "--config-dir", config, "--data-dir", data)
	if code != 0 || errb != "" {
		t.Fatal(code, errb)
	}
	says(t, out, "Restored the backup made 20", " UTC (pre_upgrade, hostwatch ", "Hosts: 0", "owner@example.net  admin  active",
		"Revoked: sessions 0, enrollment tokens 0, invites 1, API tokens 0.", "Make new invites",
		"WARNING", "agent secrets of deleted hosts", "no host is reported offline and no reminder is sent.")
	for _, absent := range []string{"is kept as", "master key"} {
		if strings.Contains(out, absent) {
			t.Errorf("says %q:\n%s", absent, out)
		}
	}
	code, out, errb = restoreRun("--from="+archive, "--config-dir", t.TempDir(), "--data-dir", data, "--keep-api-tokens", "--grace", "1h")
	if code != 0 {
		t.Fatal(code, errb)
	}
	says(t, out, "API tokens none, they were kept (--keep-api-tokens).", "is kept as "+filepath.Join(data, "hostwatch.db.before-restore-"),
		"There is no master key in", "write it\nto ", "master.key before you start the hub", "Not for a test copy: with the key it sends real messages")
	other := t.TempDir()
	if _, err := secrets.Create(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	_, out, _ = restoreRun("--from", archive, "--config-dir", other, "--data-dir", data)
	says(t, out, "is not the one this backup was made with")
}

func TestFR_BACKUP_10_ARY107_ADownloadUnderTheNameOfAlpha3Restores(t *testing.T) {
	config, _, archive := backedUp(t)
	downloaded := filepath.Join(t.TempDir(), "hostwatch-backup-20261226T030005Z.tar.gz")
	if err := os.Rename(archive, downloaded); err != nil {
		t.Fatal(err)
	}
	code, out, errb := restoreRun("--from", downloaded, "--config-dir", config, "--data-dir", t.TempDir())
	if code != 0 || errb != "" {
		t.Fatal(code, errb)
	}
	says(t, out, "owner@example.net  admin  active")
}

func TestFR_BACKUP_10_C6_TheOutputSaysWhichFolderIsLeftAndWhenToAskForIt(t *testing.T) {
	config, data, _ := backedUp(t)
	disk := t.TempDir()
	db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: data})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Hostwatch.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
		_, err := tx.Exec("UPDATE backup_settings SET local_dir = ?", disk)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	service := backup.New(db.Hostwatch, data, clock.Real{}, slog.New(slog.DiscardHandler))
	if problem := service.CheckFolder(t.Context(), disk, config, func(string) (string, bool) { return "", false }); problem != "" {
		t.Fatal(problem)
	}
	if err := service.PreUpgrade(t.Context()); err != nil {
		t.Fatal(err)
	}
	db.Close()
	found, err := filepath.Glob(filepath.Join(disk, "backup-*.tar.gz"))
	if err != nil || len(found) != 1 {
		t.Fatal(found, err)
	}
	code, out, errb := restoreRun("--from", found[0], "--config-dir", config, "--data-dir", t.TempDir())
	if code != 0 {
		t.Fatal(code, errb)
	}
	says(t, out, "Backups now go to ", "not to "+disk+",", "only if the hub that used it is gone for good", "--keep-backup-targets")
	code, out, errb = restoreRun("--from", found[0], "--config-dir", config, "--data-dir", t.TempDir(), "--keep-backup-targets")
	if code != 0 || strings.Contains(out, disk) || strings.Contains(out, "Backups now go to") {
		t.Fatal(code, out, errb)
	}
	if _, help, _ := restoreRun("--help"); !strings.Contains(help, "--keep-backup-targets") {
		t.Fatal(help)
	}
}

func TestFR_BACKUP_10_Q4_AMistypedConfigFolderIsRefusedBeforeAnythingChanges(t *testing.T) {
	_, _, archive := backedUp(t)
	config, data := filepath.Join(t.TempDir(), "hostwach"), t.TempDir()
	code, out, errb := restoreRun("--from", archive, "--data-dir", data, "--config-dir", config)
	if code != exitError || out != "" || !strings.Contains(errb, "config folder "+config+" does not exist: check --config-dir") || !strings.Contains(errb, "nothing was restored") {
		t.Fatal(code, out, errb)
	}
	if left, err := os.ReadDir(data); err != nil || len(left) != 0 {
		t.Fatal(left, err)
	}
}

func TestFR_BACKUP_10_Q3_WhoMayNotReadTheConfigIsToldToRunAsTheHubsUser(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads any folder")
	}
	config, _, archive := backedUp(t)
	if err := os.Chmod(config, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(config, 0o700) })
	code, _, errb := restoreRun("--from", archive, "--data-dir", t.TempDir(), "--config-dir", config)
	if code != exitConfig || !strings.Contains(errb, "sudo -u hostwatch hw restore") || strings.Contains(errb, "pass --data-dir") {
		t.Fatal(code, errb)
	}
}

func TestFR_BACKUP_10_B3_03_AnArchiveCannotHideAUserFromTheTerminal(t *testing.T) {
	var out bytes.Buffer
	report(&out, "/c", "/d", false, backup.Restored{Manifest: backup.Manifest{AppVersion: "1\x1b[8m", Trigger: "manual\r"},
		RestoredState: storeconfig.RestoredState{OldFolder: "/x\x1b[2J", Users: []storeconfig.RestoredUser{{Email: "evil@example.net\x1b[1A\x1b[2K\nHosts: 3\u202e", Role: "admin"}}}})
	if strings.ContainsAny(out.String(), "\x1b\r\u202e") || !strings.Contains(out.String(), "  evil@example.net\ufffd[1A\ufffd[2K\ufffdHosts: 3\ufffd  admin  active\n") {
		t.Fatalf("%q", out.String())
	}
}

func TestFR_BACKUP_10_TheCommandLineIsCheckedBeforeAnythingIsTouched(t *testing.T) {
	config, data, archive := backedUp(t)
	empty := t.TempDir()
	for name, c := range map[string]struct {
		code int
		says string
		args []string
	}{
		"no source":        {2, "--from FILE", []string{"--data-dir", empty}},
		"s3":               {2, "say where the storage is with --s3-endpoint", []string{"--from", "s3://bucket/backup.tar.gz", "--data-dir", empty}},
		"unknown flag":     {2, "invalid arguments", []string{"--from", archive, "--force"}},
		"stray argument":   {2, "unexpected argument", []string{"--from", archive, "now"}},
		"bad duration":     {2, "invalid arguments", []string{"--from", archive, "--grace", "10"}},
		"negative grace":   {2, "from 0 to 24h", []string{"--from", archive, "--grace", "-1m"}},
		"grace over a day": {2, "from 0 to 24h", []string{"--from", archive, "--grace", "25h"}},
		"missing archive":  {1, "no such file", []string{"--from", filepath.Join(empty, "nope"), "--data-dir", empty, "--config-dir", config}},
		"missing data dir": {1, "does not exist: check --data-dir", []string{"--from", archive, "--data-dir", filepath.Join(empty, "typo"), "--config-dir", config}},
		"data dir a file":  {1, "is not a folder", []string{"--from", archive, "--data-dir", archive, "--config-dir", config}},
		"running hub":      {1, "stop the hub first", []string{"--from", archive, "--data-dir", data, "--config-dir", config}},
	} {
		t.Run(name, func(t *testing.T) {
			if name == "running hub" {
				lock, err := sqlitex.LockDir(data)
				if err != nil {
					t.Fatal(err)
				}
				defer lock.Close()
			}
			code, out, errb := restoreRun(c.args...)
			if code != c.code || out != "" || !strings.Contains(errb, c.says) {
				t.Fatal(code, out, errb)
			}
			if c.code != 2 && !strings.Contains(errb, "nothing was restored") {
				t.Fatal(errb)
			}
			if left, err := os.ReadDir(empty); err != nil || len(left) != 0 {
				t.Fatal(left, err)
			}
		})
	}
	if code, out, _ := restoreRun("--help"); code != 0 || !strings.Contains(out, "--from") || !strings.Contains(out, "--keep-api-tokens") || !strings.Contains(out, "--grace") {
		t.Fatal(code, out)
	}
}

func TestFR_BACKUP_10_B3_02_OnlyTheOwnerOfTheDataMayRestore(t *testing.T) {
	data := t.TempDir()
	if err := ownsData(data, os.Geteuid()); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{data, filepath.Join(data, "hostwatch.db")} {
		if path != data {
			if err := os.WriteFile(path, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		err := ownsData(data, os.Geteuid()+1)
		if err == nil || !strings.Contains(err.Error(), "sudo -u") {
			t.Fatal(err)
		}
	}
}

func TestFR_BACKUP_10_B3_02_ADatabaseOfAnotherUserIsNotReplaced(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("/etc/passwd belongs to root")
	}
	data := t.TempDir()
	if err := os.Symlink("/etc/passwd", filepath.Join(data, "hostwatch.db")); err != nil {
		t.Fatal(err)
	}
	if err := ownsData(data, os.Geteuid()); err == nil || !strings.Contains(err.Error(), "hostwatch.db is owned by uid 0") {
		t.Fatal(err)
	}
}

func TestFR_BACKUP_10_B3_02_TheCommandRefusesAFolderOfAnotherUser(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("/ belongs to root")
	}
	config, _, archive := backedUp(t)
	code, out, errb := restoreRun("--from", archive, "--data-dir", "/", "--config-dir", config)
	if code != exitError || out != "" || !strings.Contains(errb, "/ is owned by uid 0: run the command as that user") {
		t.Fatal(code, out, errb)
	}
}

func TestFR_BACKUP_10_B3_02_AFolderThatCannotBeWrittenIsAnIOError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes anywhere")
	}
	config, _, archive := backedUp(t)
	data := t.TempDir()
	if err := os.Chmod(data, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(data, 0o700) })
	code, _, errb := restoreRun("--from", archive, "--data-dir", data, "--config-dir", config)
	if code != exitIO || !strings.Contains(errb, "permission denied") {
		t.Fatal(code, errb)
	}
}
