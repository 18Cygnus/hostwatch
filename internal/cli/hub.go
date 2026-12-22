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
)

const (
	exitError  = 1
	exitUsage  = 2
	exitIO     = 74
	exitConfig = 78
)

func runHub(args []string, stdout, stderr io.Writer) int {
	cfg, err := config.Load(args, os.Getenv)
	switch {
	case errors.Is(err, flag.ErrHelp):
		fmt.Fprint(stdout, config.Usage())
		return 0
	case errors.Is(err, config.ErrUsage):
		fmt.Fprintln(stderr, "hw hub:", err)
		return exitUsage
	case err != nil:
		fmt.Fprintln(stderr, "hw hub:", err)
		return exitConfig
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
	if err := hub.Run(ctx, hub.Options{Config: cfg, Log: log}); err != nil {
		fmt.Fprintln(stderr, "hw hub:", err)
		return exitCode(err)
	}
	return 0
}

func exitCode(err error) int {
	var network *net.OpError
	if !errors.As(err, &network) && (errors.Is(err, fs.ErrPermission) || errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EROFS)) {
		return exitIO
	}
	return exitError
}
