package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"

	"github.com/18cygnus/hostwatch/internal/config"
	"github.com/18cygnus/hostwatch/internal/hub"
	"github.com/18cygnus/hostwatch/internal/secrets"
	"github.com/18cygnus/hostwatch/web"
)

const (
	exitError  = 1
	exitUsage  = 2
	exitIO     = 74
	exitConfig = 78

	folderHint = "this user may not use those folders: pass --data-dir DIR and --config-dir DIR that it can write, or run as the hub's own user"
)

func runHub(args []string, stdout, stderr io.Writer) int {
	cfg, code, ok := loadConfig("hw hub", config.Usage(), args, stdout, stderr)
	if !ok {
		return code
	}
	options := &slog.HandlerOptions{Level: cfg.LogLevel}
	var handler slog.Handler = slog.NewTextHandler(stderr, options)
	if cfg.LogFormat == "json" {
		handler = slog.NewJSONHandler(stderr, options)
	}
	log := slog.New(handler)
	slog.SetDefault(log)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	context.AfterFunc(ctx, stop)
	if err := hub.Run(ctx, hub.Options{Config: cfg, Log: log, UI: web.FS, AppJS: web.AppJS}); err != nil {
		fmt.Fprintln(stderr, "hw hub:", err)
		hintFolders(stderr, err)
		return exitCode(err)
	}
	return 0
}

func loadConfig(command, usage string, args []string, stdout, stderr io.Writer, own ...func(*flag.FlagSet)) (config.Hub, int, bool) {
	cfg, err := config.Load(args, os.Getenv, own...)
	switch {
	case errors.Is(err, flag.ErrHelp):
		fmt.Fprint(stdout, usage)
		return cfg, 0, false
	case errors.Is(err, config.ErrUsage):
		fmt.Fprintln(stderr, command+":", err)
		return cfg, exitUsage, false
	case err != nil:
		fmt.Fprintln(stderr, command+":", err)
		if command == "hw restore" && errors.Is(err, fs.ErrPermission) {
			fmt.Fprintln(stderr, "hw: run it as the hub's own user: sudo -u hostwatch hw restore ...")
		} else {
			hintFolders(stderr, err)
		}
		return cfg, exitConfig, false
	}
	return cfg, 0, true
}

func hintFolders(stderr io.Writer, err error) {
	var network *net.OpError
	if errors.Is(err, fs.ErrPermission) && !errors.As(err, &network) {
		fmt.Fprintln(stderr, "hw:", folderHint)
	}
}

func exitCode(err error) int {
	if errors.Is(err, secrets.ErrConfig) {
		return exitConfig
	}
	var network *net.OpError
	if !errors.As(err, &network) && (errors.Is(err, fs.ErrPermission) || errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EROFS)) {
		return exitIO
	}
	return exitError
}
