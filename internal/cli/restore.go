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

	"github.com/18cygnus/hostwatch/internal/backup"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/secrets"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const restoreUsage = `usage: hw restore --from FILE [--config-dir DIR] [--data-dir DIR] [--keep-api-tokens] [--grace 10m]

Puts a backup back into the data folder of a hub that is stopped. The database
that is there is kept next to it as hostwatch.db.before-restore-<time>.

  --from              the backup, a backup-....tar.gz file
  --config-dir        the hub's config folder, default "/etc/hostwatch"
  --data-dir          the hub's data folder, default "/var/lib/hostwatch"
  --keep-api-tokens   leave API tokens working, they are revoked otherwise
  --grace             how long after now no host is reported offline, default "10m"
`

func restore(args []string, stdout, stderr io.Writer) int {
	const command = "hw restore"
	set := flag.NewFlagSet(command, flag.ContinueOnError)
	set.SetOutput(io.Discard)
	from := set.String("from", "", "")
	keep := set.Bool("keep-api-tokens", false, "")
	grace := set.Duration("grace", 0, "")
	set.String("config-dir", "", "")
	set.String("data-dir", "", "")
	usage := func(problem string) int {
		fmt.Fprintln(stderr, command+":", problem)
		return exitUsage
	}
	switch err := set.Parse(args); {
	case errors.Is(err, flag.ErrHelp):
		fmt.Fprint(stdout, restoreUsage)
		return 0
	case err != nil || set.NArg() > 0:
		return usage("invalid arguments (see hw restore --help)")
	case *from == "":
		return usage("say which backup with --from FILE (see hw restore --help)")
	case strings.HasPrefix(*from, "s3://"):
		return usage("this version cannot read from S3: download the archive from your bucket, then run hw restore --from with that file")
	}
	options := backup.RestoreOptions{Archive: *from, KeepAPITokens: *keep, Clock: clock.Real{}, Lookup: os.LookupEnv}
	var folders []string
	set.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "grace":
			options.Grace = grace
		case "config-dir", "data-dir":
			folders = append(folders, "--"+f.Name+"="+f.Value.String())
		}
	})
	if *grace < 0 || *grace > 24*time.Hour {
		return usage("--grace must be from 0 to 24h")
	}
	cfg, code, ok := loadConfig(command, restoreUsage, folders, stdout, stderr)
	if !ok {
		return code
	}
	fail := func(err error) int {
		fmt.Fprintln(stderr, command+":", err)
		fmt.Fprintln(stderr, command+": nothing was restored, the hub's database is as it was")
		return exitCode(err)
	}
	if err := ownsData(cfg.DataDir, os.Geteuid()); err != nil {
		return fail(err)
	}
	options.ConfigDir, options.DataDir = cfg.ConfigDir, cfg.DataDir
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	restored, err := backup.Restore(ctx, options)
	if err != nil && !errors.Is(err, sqlitex.ErrUnsynced) {
		return fail(err)
	}
	report(stdout, cfg.ConfigDir, cfg.DataDir, *keep, restored)
	if err != nil {
		fmt.Fprintln(stderr, command+":", err)
		return exitCode(err)
	}
	return 0
}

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

func report(out io.Writer, configDir, dataDir string, keptTokens bool, r backup.Restored) {
	at := func(t time.Time) string { return t.UTC().Format("2006-01-02 15:04:05 MST") }
	fmt.Fprintf(out, "Restored the backup made %s (%s, hostwatch %s).\n\nHosts: %d\nUsers:\n", at(r.CreatedAt), r.Trigger, r.AppVersion, r.Hosts)
	table := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	for _, u := range r.Users {
		status := "active"
		if u.Disabled {
			status = "disabled"
		}
		fmt.Fprintf(table, "  %s\t%s\t%s\n", u.Email, u.Role, status)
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
WARNING: the database is as it was at %s. Whatever was removed or revoked
after that works again: agent secrets of deleted hosts, and users who were
removed, disabled or made viewers since. Sign in and check Users and Hosts.
Hosts added after that time are not there: enroll them again.
`, at(r.CreatedAt))
	if r.Kept != "" {
		fmt.Fprintf(out, "\nThe database that was here is kept as %s\nDelete it yourself once you are sure.\n", r.Kept)
	}
	if r.OldFolder != "" {
		fmt.Fprintf(out, "\nThis is not the data folder the backup was made in, so backups now go to %s\ninstead of %s. Change it under Backups if %s is right for this hub.\n",
			filepath.Join(dataDir, "backups"), r.OldFolder, r.OldFolder)
	}
	if r.Key != "" {
		problem := "There is no master key in " + configDir
		if r.Key == backup.OtherKey {
			problem = "The master key in " + configDir + " is not the one this backup was made with"
		}
		fmt.Fprintf(out, "\n%s.\nNotification channels, the heartbeat URL and the S3 secret cannot be read and\nsend nothing until you enter them again. If you have the recovery key, write it\nto %s before you start the hub.\n",
			problem, secrets.KeyFile(configDir))
	}
	fmt.Fprintf(out, "\nStart the hub now. No host is reported offline before %s.\n", at(r.GraceUntil))
}
