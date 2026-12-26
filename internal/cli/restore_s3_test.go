package cli

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/backup"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/netguard"
	"github.com/18cygnus/hostwatch/internal/secrets"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

func backupAgain(t *testing.T, db *sqlitex.DB, data string) error {
	later := clock.NewFake(time.Now().Add(time.Minute))
	return backup.New(db.Hostwatch, data, later, slog.New(slog.DiscardHandler)).PreUpgrade(t.Context())
}

func inBucket(t *testing.T) (fake *testkit.S3, config string, args []string) {
	t.Helper()
	fake = testkit.NewS3(t, time.Now)
	config, data, _ := backedUp(t)
	key, _, err := secrets.Load(config, os.LookupEnv)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: data})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Hostwatch.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
		if _, err := tx.Exec(`UPDATE backup_settings SET s3_enabled = 1, s3_endpoint = ?, s3_bucket = ?, s3_access_key = 'k',
			s3_secret_enc = ?, s3_key_id = ?`, fake.URL, fake.Bucket, key.Seal(secrets.S3Secret(), []byte("s")), key.ID()); err != nil {
			return err
		}
		_, err := tx.Exec("UPDATE backup_runs SET s3_status = 'ok', s3_key = 'hub/older.tar.gz'")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := backupAgain(t, db, data); err != nil {
		t.Fatal(err)
	}
	found, err := filepath.Glob(filepath.Join(data, "backups", "backup-*.tar.gz"))
	if err != nil || len(found) != 2 {
		t.Fatal(found, err)
	}
	archive, err := os.ReadFile(slices.Max(found))
	if err != nil {
		t.Fatal(err)
	}
	fake.Put("hub/backup.tar.gz", archive)
	t.Setenv("HOSTWATCH_S3_ACCESS_KEY", testkit.S3AccessKey)
	t.Setenv("HOSTWATCH_S3_SECRET_KEY", testkit.S3SecretKey)
	real := restoreGuard
	restoreGuard = testkit.Guard
	t.Cleanup(func() { restoreGuard = real })
	return fake, config, []string{"--from", "s3://" + fake.Bucket + "/hub/backup.tar.gz", "--s3-endpoint", fake.URL,
		"--s3-region", testkit.S3Region, "--config-dir", config}
}

func restored(t *testing.T, data string) (enabled, keys int) {
	t.Helper()
	db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: data})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Hostwatch.Reader.Do(t.Context(), func(tx *sqlitex.Tx) error {
		return tx.QueryRow("SELECT s3_enabled, (SELECT count(*) FROM backup_runs WHERE s3_key IS NOT NULL) FROM backup_settings").Scan(&enabled, &keys)
	}); err != nil {
		t.Fatal(err)
	}
	return enabled, keys
}

func TestFR_BACKUP_10_FR_BACKUP_05_B2_07_RestoreFetchesTheArchiveAndLeavesTheBucketAlone(t *testing.T) {
	fake, _, args := inBucket(t)
	data := t.TempDir()
	code, out, errb := restoreRun(append(args, "--data-dir", data)...)
	if code != 0 {
		t.Fatal(code, errb)
	}
	says(t, out, "Restored the backup made 20", "owner@example.net", "Copies to S3 are switched off", fake.Bucket+" at "+fake.URL,
		"--keep-backup-targets", "docs/deploy/s3.md")
	if enabled, keys := restored(t, data); enabled != 0 || keys != 0 {
		t.Fatal(enabled, keys)
	}
	if got := fake.Requests(); !slices.Equal(got, []string{"GET /hw-backups/hub/backup.tar.gz"}) {
		t.Fatal(got)
	}
	left, err := filepath.Glob(filepath.Join(data, "*"))
	if err != nil || slices.ContainsFunc(left, func(path string) bool { return strings.Contains(filepath.Base(path), "tmp") }) {
		t.Fatal(left, err)
	}
}

func TestFR_BACKUP_10_B2_07_KeepBackupTargetsKeepsCopyingToS3(t *testing.T) {
	_, _, args := inBucket(t)
	data := t.TempDir()
	code, out, errb := restoreRun(append(args, "--data-dir", data, "--keep-backup-targets")...)
	if code != 0 {
		t.Fatal(code, errb)
	}
	if enabled, keys := restored(t, data); enabled != 1 || keys != 1 || strings.Contains(out, "switched off") {
		t.Fatal(enabled, keys, out)
	}
}

func TestFR_BACKUP_10_B2_07_AFailedRestoreFromS3ChangesNothing(t *testing.T) {
	for name, tt := range map[string]struct {
		code int
		says string
		edit func(*testing.T, *testkit.S3, []string) []string
	}{
		"cut off": {1, "connect_failed", func(_ *testing.T, fake *testkit.S3, args []string) []string {
			fake.SetFault(func(w http.ResponseWriter, _ *http.Request, _ []byte) bool {
				w.Header().Set("Content-Length", "100000")
				w.Write([]byte("only a part"))
				return true
			})
			return args
		}},
		"larger than any backup": {1, "too_large", func(_ *testing.T, fake *testkit.S3, args []string) []string {
			fake.SetFault(func(w http.ResponseWriter, _ *http.Request, _ []byte) bool {
				w.Header().Set("Content-Length", strconv.Itoa(3<<30))
				w.Write([]byte("the start"))
				return true
			})
			return args
		}},
		"a part stored as the whole": {1, "unexpected EOF", func(_ *testing.T, fake *testkit.S3, args []string) []string {
			data, _ := fake.Object("hub/backup.tar.gz")
			fake.Put("hub/backup.tar.gz", data[:len(data)-20])
			return args
		}},
		"not an archive": {1, "gzip: invalid header", func(_ *testing.T, fake *testkit.S3, args []string) []string {
			fake.Put("hub/backup.tar.gz", []byte("<html>not a backup</html>"))
			return args
		}},
		"no such object": {1, "s3://hw-backups/hub/other: s3: object_not_found", func(_ *testing.T, _ *testkit.S3, args []string) []string {
			args[1] = "s3://hw-backups/hub/other"
			return args
		}},
		"wrong secret": {1, "s3: access_denied", func(t *testing.T, _ *testkit.S3, args []string) []string {
			t.Setenv("HOSTWATCH_S3_SECRET_KEY", "WRONG")
			return args
		}},
		"the bucket in the host name": {1, "blocked_target", func(_ *testing.T, _ *testkit.S3, args []string) []string {
			return append(args, "--s3-virtual-host")
		}},
		"a metadata address": {1, "blocked_target", func(_ *testing.T, _ *testkit.S3, args []string) []string {
			args[3] = "http://169.254.169.254"
			return args
		}},
		"no key": {2, "set HOSTWATCH_S3_ACCESS_KEY and HOSTWATCH_S3_SECRET_KEY", func(t *testing.T, _ *testkit.S3, args []string) []string {
			t.Setenv("HOSTWATCH_S3_ACCESS_KEY", "")
			return args
		}},
		"no secret": {2, "set HOSTWATCH_S3_ACCESS_KEY", func(t *testing.T, _ *testkit.S3, args []string) []string {
			t.Setenv("HOSTWATCH_S3_SECRET_KEY", "")
			return args
		}},
		"no object named": {2, "s3://BUCKET/KEY", func(_ *testing.T, _ *testkit.S3, args []string) []string {
			args[1] = "s3://hw-backups"
			return args
		}},
		"no bucket named": {2, "s3://BUCKET/KEY", func(_ *testing.T, _ *testkit.S3, args []string) []string {
			args[1] = "s3:///hub/backup.tar.gz"
			return args
		}},
		"a bad endpoint": {2, "--s3-endpoint", func(_ *testing.T, _ *testkit.S3, args []string) []string {
			args[3] = "nas.lan:3900"
			return args
		}},
	} {
		t.Run(name, func(t *testing.T) {
			fake, _, args := inBucket(t)
			_, data, _ := backedUp(t)
			before, err := os.ReadFile(filepath.Join(data, "hostwatch.db"))
			if err != nil {
				t.Fatal(err)
			}
			code, out, errb := restoreRun(append(tt.edit(t, fake, args), "--data-dir", data)...)
			if code != tt.code || !strings.Contains(errb, tt.says) || out != "" || strings.Contains(errb, testkit.S3SecretKey) {
				t.Fatalf("%d %q %q, want %d %q", code, out, errb, tt.code, tt.says)
			}
			after, err := os.ReadFile(filepath.Join(data, "hostwatch.db"))
			if err != nil || string(after) != string(before) {
				t.Fatal("the database changed", err)
			}
			if left, _ := filepath.Glob(filepath.Join(data, "restore.tmp*")); len(left) != 0 {
				t.Fatal("left behind", left)
			}
		})
	}
}

func TestFR_CHECK_12_B2_08_TheRestoreMayReachAPrivateAddressAndNeverAMetadataOne(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	guard := restoreGuard()
	if _, err := guard.Resolve(ctx, "10.0.0.5"); err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"169.254.169.254", "127.0.0.1", "fd00:ec2::254"} {
		var refused *netguard.Error
		if _, err := guard.Resolve(ctx, host); err == nil || !errors.As(err, &refused) || refused.Code != netguard.BlockedTarget {
			t.Fatal(host, err)
		}
	}
}
