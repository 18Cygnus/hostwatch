package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/18cygnus/hostwatch/internal/auth"
	"github.com/18cygnus/hostwatch/internal/backup"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func bootstrapToken(args []string, stdout, stderr io.Writer) int {
	const command = "hw bootstrap-token"
	cfg, code, ok := loadConfig(command, "usage: hw bootstrap-token [--config-dir DIR] [--data-dir DIR]\n", args, stdout, stderr)
	if !ok {
		return code
	}
	return stoppedHub(command, cfg, stderr, func(ctx context.Context, accounts *auth.Service) error {
		setupCode, expires, err := accounts.RotateSetupCode(ctx)
		if errors.Is(err, auth.ErrSetupCompleted) {
			return errors.New("a user already exists, so there is no setup code: make an admin with hw user create-admin, or set a password with hw user reset-password")
		}
		if err != nil {
			return err
		}
		fmt.Fprintf(stderr, "valid until %s; start the hub and enter this code\n", expires.UTC().Format(time.RFC3339))
		fmt.Fprintln(stdout, setupCode)
		return nil
	})
}

func stoppedHub(command string, cfg config.Hub, stderr io.Writer, run func(context.Context, *auth.Service) error) int {
	fail := func(err error) int {
		fmt.Fprintln(stderr, command+":", err)
		hintFolders(stderr, err)
		return exitCode(err)
	}
	if err := ownsDatabase(cfg.DataDir, os.Geteuid()); err != nil {
		return fail(err)
	}
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(stderr, nil))
	db, err := sqlitex.Open(ctx, sqlitex.Options{Dir: cfg.DataDir, PreMetrics: func(ctx context.Context, f sqlitex.File) error {
		return backup.New(f, cfg.DataDir, clock.Real{}, log).PreMetrics(ctx)
	}})
	if err != nil {
		if strings.HasPrefix(err.Error(), "metrics.db: ") {
			err = fmt.Errorf("%w. Start hw hub --reset-metrics once, stop it, and run this again", err)
		}
		return fail(err)
	}
	defer db.Close()
	if err := run(ctx, auth.New(db.Hostwatch, clock.Real{}, log, nil)); err != nil {
		return fail(err)
	}
	return 0
}

func ownsDatabase(dataDir string, uid int) error {
	path := filepath.Join(dataDir, "hostwatch.db")
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s does not exist: check --data-dir, or start the hub once, which prints a setup code", path)
	}
	if err != nil {
		return err
	}
	if owner := int(info.Sys().(*syscall.Stat_t).Uid); owner != uid {
		return fmt.Errorf("%s is owned by uid %d: run the command as that user, for example with `sudo -u '#%d'`", path, owner, owner)
	}
	return nil
}
