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
	"syscall"
	"time"

	"github.com/18cygnus/hostwatch/internal/auth"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func bootstrapToken(args []string, stdout, stderr io.Writer) int {
	const command = "hw bootstrap-token"
	cfg, code, ok := loadConfig(command, "usage: hw bootstrap-token [--config-dir DIR] [--data-dir DIR]\n", args, stdout, stderr)
	if !ok {
		return code
	}
	fail := func(err error) int {
		fmt.Fprintln(stderr, command+":", err)
		return exitCode(err)
	}
	if err := ownsDatabase(cfg.DataDir, os.Geteuid()); err != nil {
		return fail(err)
	}
	ctx := context.Background()
	db, err := sqlitex.Open(ctx, sqlitex.Options{Dir: cfg.DataDir})
	if err != nil {
		return fail(err)
	}
	defer db.Close()
	setupCode, expires, err := auth.New(db.Hostwatch, clock.Real{}, slog.New(slog.NewTextHandler(stderr, nil)), nil).RotateSetupCode(ctx)
	if errors.Is(err, auth.ErrSetupCompleted) {
		return fail(errors.New("a user already exists, so there is no setup code. This alpha cannot reset a password yet"))
	}
	if err != nil {
		return fail(err)
	}
	fmt.Fprintf(stderr, "valid until %s; start the hub and enter this code\n", expires.UTC().Format(time.RFC3339))
	fmt.Fprintln(stdout, setupCode)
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
