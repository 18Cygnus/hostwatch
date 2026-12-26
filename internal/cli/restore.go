package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"
	"unicode"

	"github.com/18cygnus/hostwatch/internal/backup"
	"github.com/18cygnus/hostwatch/internal/backup/s3"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/netguard"
	"github.com/18cygnus/hostwatch/internal/secrets"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const restoreUsage = `usage: hw restore --from FILE [--config-dir DIR] [--data-dir DIR] [--keep-api-tokens]
                  [--keep-backup-targets] [--grace 10m]
       hw restore --from s3://BUCKET/KEY --s3-endpoint URL [--s3-region NAME]
                  [--s3-virtual-host] [the options above]

Puts a backup back into the data folder of a hub that is stopped. The database
that is there is kept next to it as hostwatch.db.before-restore-<time>.

  --from              the backup: a backup-....tar.gz file, or s3://BUCKET/KEY
  --s3-endpoint       the address of the S3 storage, such as http://nas.lan:9000.
                      The keys come from the environment variables
                      HOSTWATCH_S3_ACCESS_KEY and HOSTWATCH_S3_SECRET_KEY
  --s3-region         the region of the storage, default us-east-1
  --s3-virtual-host   put the bucket in the host name instead of the path
  --config-dir        the hub's config folder, default "/etc/hostwatch"
  --data-dir          the hub's data folder, default "/var/lib/hostwatch"
  --keep-api-tokens   leave API tokens working, they are revoked otherwise
  --keep-backup-targets
                      keep a backup folder outside the data folder and the copies
                      to S3 as they were, both are dropped otherwise. Only when
                      the hub that used them is gone for good: two hubs in one
                      place delete each other's backups
  --grace             how long no host is reported offline and no reminder sent,
                      default is the hub's own setting, 10m unless it was changed
`

func restore(args []string, stdout, stderr io.Writer) int {
	const command = "hw restore"
	var from string
	var bucket s3.Bucket
	var virtualHost bool
	options := backup.RestoreOptions{Clock: clock.Real{}, Lookup: os.LookupEnv}
	cfg, code, ok := loadConfig(command, restoreUsage, args, stdout, stderr, func(f *flag.FlagSet) {
		f.StringVar(&from, "from", "", "")
		f.BoolVar(&options.KeepAPITokens, "keep-api-tokens", false, "")
		f.BoolVar(&options.KeepBackupTargets, "keep-backup-targets", false, "")
		f.StringVar(&bucket.Endpoint, "s3-endpoint", "", "")
		f.StringVar(&bucket.Region, "s3-region", "", "")
		f.BoolVar(&virtualHost, "s3-virtual-host", false, "")
		f.Func("grace", "", func(value string) error {
			grace, err := time.ParseDuration(value)
			options.Grace = &grace
			return err
		})
	})
	if !ok {
		return code
	}
	usage := func(problem string) int {
		fmt.Fprintln(stderr, command+":", problem)
		return exitUsage
	}
	location, remote := strings.CutPrefix(from, "s3://")
	name, key, _ := strings.Cut(location, "/")
	bucket.Name, bucket.PathStyle = name, !virtualHost
	bucket.AccessKey, _ = os.LookupEnv("HOSTWATCH_S3_ACCESS_KEY")
	bucket.SecretKey, _ = os.LookupEnv("HOSTWATCH_S3_SECRET_KEY")
	_, endpointErr := s3.ParseEndpoint(bucket.Endpoint)
	switch {
	case from == "":
		return usage("say which backup with --from FILE (see hw restore --help)")
	case remote && (name == "" || key == ""):
		return usage("write the backup as --from s3://BUCKET/KEY")
	case remote && endpointErr != nil:
		return usage("say where the storage is with --s3-endpoint http://HOST:PORT or https://HOST")
	case remote && (bucket.AccessKey == "" || bucket.SecretKey == ""):
		return usage("set HOSTWATCH_S3_ACCESS_KEY and HOSTWATCH_S3_SECRET_KEY")
	case options.Grace != nil && (*options.Grace < 0 || *options.Grace > 24*time.Hour):
		return usage("--grace must be from 0 to 24h")
	}
	fail := func(err error) int {
		fmt.Fprintln(stderr, command+":", err)
		fmt.Fprintln(stderr, command+": nothing was restored, the hub's database is as it was")
		return exitCode(err)
	}
	if err := ownsData(cfg.DataDir, os.Geteuid()); err != nil {
		return fail(err)
	}
	if _, err := os.Stat(cfg.ConfigDir); errors.Is(err, fs.ErrNotExist) {
		return fail(fmt.Errorf("the config folder %s does not exist: check --config-dir", cfg.ConfigDir))
	}
	options.Archive, options.ConfigDir, options.DataDir = from, cfg.ConfigDir, cfg.DataDir
	if remote {
		bucket.Client, bucket.Clock = restoreGuard(), options.Clock
		options.Fetch = backup.Download(bucket, key)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	restored, err := backup.Restore(ctx, options)
	if err != nil && !errors.Is(err, sqlitex.ErrUnsynced) {
		return fail(err)
	}
	report(stdout, cfg.ConfigDir, cfg.DataDir, options.KeepAPITokens, restored)
	if err != nil {
		fmt.Fprintln(stderr, command+":", err)
		return exitCode(err)
	}
	return 0
}

var restoreGuard = func() *netguard.Guard { return netguard.New(func() bool { return true }) }

func ownsData(dataDir string, uid int) error {
	info, err := os.Stat(dataDir)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("the data folder %s does not exist: check --data-dir, or create it for the hub's user first", dataDir)
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("the data folder %s is not a folder", dataDir)
	}
	if err := owned(dataDir, info, uid); err != nil {
		return err
	}
	database := filepath.Join(dataDir, "hostwatch.db")
	if info, err = os.Stat(database); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return owned(database, info, uid)
}

func owned(path string, info fs.FileInfo, uid int) error {
	if owner := int(info.Sys().(*syscall.Stat_t).Uid); owner != uid {
		return fmt.Errorf("%s is owned by uid %d: run the command as that user, for example with `sudo -u '#%d'`", path, owner, owner)
	}
	return nil
}

func shown(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return unicode.ReplacementChar
	}, text)
}

func report(out io.Writer, configDir, dataDir string, keptTokens bool, r backup.Restored) {
	at := func(t time.Time) string { return t.UTC().Format("2006-01-02 15:04:05 MST") }
	fmt.Fprintf(out, "Restored the backup made %s (%s, hostwatch %s).\n\nHosts: %d\nUsers:\n", at(r.CreatedAt), shown(r.Trigger), shown(r.AppVersion), r.Hosts)
	table := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	for _, u := range r.Users {
		status := "active"
		if u.Disabled {
			status = "disabled"
		}
		fmt.Fprintf(table, "  %s\t%s\t%s\n", shown(u.Email), u.Role, status)
	}
	table.Flush()
	tokens := fmt.Sprint(r.APITokens)
	if keptTokens {
		tokens = "none, they were kept (--keep-api-tokens)"
	}
	fmt.Fprintf(out, "\nRevoked: sessions %d, enrollment tokens %d, invites %d, API tokens %s.\n", r.Sessions, r.EnrollmentTokens, r.Invites, tokens)
	if r.Invites > 0 {
		fmt.Fprintln(out, "Make new invites for people who have not joined yet.")
	}
	fmt.Fprintf(out, `
WARNING: the database is as it was at %s. Whatever was
removed or revoked after that works again: agent secrets of deleted hosts, and
users who were disabled or made viewers since. Look at the users above, then
sign in and delete the hosts you had removed: after the time below they are
reported offline. Hosts added after the backup are not there: enroll them again.
`, at(r.CreatedAt))
	if r.Kept != "" {
		fmt.Fprintf(out, "\nThe database that was here is kept as %s\nDelete it yourself once you are sure.\n", r.Kept)
	}
	if r.OldBucket != "" {
		fmt.Fprintf(out, `
Copies to S3 are switched off: the hub of this backup sent them to
%s. To switch them on again, follow "Switch S3 on again" in
docs/deploy/s3.md, or run the restore once more with --keep-backup-targets. Do
either only if that hub is gone for good: two hubs in one bucket delete each
other's backups.
`, shown(r.OldBucket))
	}
	if r.OldFolder != "" {
		fmt.Fprintf(out, `
Backups now go to %s,
not to %s, which is outside the data folder. To use it again, run
the restore once more with --keep-backup-targets,
only if the hub that used it is gone for good:
two hubs in one folder delete each other's backups.
`, filepath.Join(dataDir, "backups"), shown(r.OldFolder))
	}
	if r.Key != "" {
		problem := "There is no master key in " + configDir
		if r.Key == backup.OtherKey {
			problem = "The master key in " + configDir + " is not the one this backup was made with"
		}
		fmt.Fprintf(out, "\n%s.\nNotification channels, the heartbeat URL and the S3 secret cannot be read and\nsend nothing until you enter them again. If you have the recovery key, write it\nto %s before you start the hub.\nNot for a test copy: with the key it sends real messages and calls your\nheartbeat URL.\n",
			problem, secrets.KeyFile(configDir))
	}
	fmt.Fprintf(out, "\nStart the hub now. Until %s no host is reported offline and no reminder is sent.\n", at(r.GraceUntil))
}
