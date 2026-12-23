package cli

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"log/slog"
	"os"
	"os/signal"
	"runtime/debug"
	"strconv"
	"syscall"
	"time"

	"github.com/18cygnus/hostwatch/internal/agent/collect"
	"github.com/18cygnus/hostwatch/internal/agent/run"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/version"
)

const (
	defaultCredsFile = "/var/lib/hostwatch-agent/credentials.json"
	agentUsage       = `usage: hw agent <command> [options]

commands:
  run              collect and push metrics, enroll first when HW_TOKEN and HW_HUB_URL are set
  enroll           enroll this host and exit
  status           show the local state (exit 0 online, 1 retrying, 2 unauthorized, 3 incompatible, 4 not enrolled)
  version          show the agent version
  collect --once   print one sample

options (flag, then environment, then default):
`
)

func agentCommand(args []string, stdout, stderr io.Writer) int {
	var command string
	if len(args) > 0 {
		command, args = args[0], args[1:]
	}
	var o run.Options
	var interval string
	var force bool
	var wait int
	settings := []struct {
		value            *string
		name, env, usage string
	}{
		{&o.HubURL, "hub", "HW_HUB_URL", "hub URL, https"},
		{&o.Token, "token", "HW_TOKEN", "enrollment token, only used to enroll"},
		{&interval, "interval", "HW_INTERVAL", "seconds between samples, 10 to 60, default: hub hint or 15"},
		{&o.Name, "name", "HW_NAME", "host name in the hub, default: hostname"},
		{&o.Provider, "provider", "HW_PROVIDER", "provider label"},
		{&o.Region, "region", "HW_REGION", "region label"},
		{&o.Group, "group", "HW_GROUP", "group name or id, default: from the token"},
		{&o.CredsFile, "creds-file", "HW_CREDS_FILE", "credentials file, default " + defaultCredsFile},
	}
	flags := flag.NewFlagSet("hw agent", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	for _, s := range settings {
		flags.StringVar(s.value, s.name, "", s.usage+" ("+s.env+")")
	}
	flags.BoolVar(&o.AllowInsecureHTTP, "allow-insecure-http", false, "allow an http:// hub URL on a private LAN (HW_ALLOW_INSECURE_HTTP=1)")
	general := command == "--help" || command == "-h" || command == "help"
	if command == "enroll" || general {
		flags.BoolVar(&force, "force", false, "enroll: replace the credentials and register a new host")
	}
	if command == "status" || general {
		flags.IntVar(&wait, "wait", 0, "status: wait up to this many seconds for the first accepted push")
	}
	help := func(w io.Writer) {
		fmt.Fprint(w, agentUsage)
		flags.SetOutput(w)
		flags.PrintDefaults()
		fmt.Fprintln(w, "\nenvironment only: HW_NET_IFACES, HW_PROC_ROOT, HW_ROOT_FS, HW_LOG_LEVEL (debug, info, warn, error)")
	}
	switch command {
	case "--help", "-h", "help":
		help(stdout)
		return 0
	case "version":
		if len(args) == 0 {
			fmt.Fprintf(stdout, "hw agent %s commit=%s protocol_version=%d\n", version.Version, commit(), version.ProtocolVersion)
			return 0
		}
	case "collect":
		if len(args) == 1 && args[0] == "--once" {
			return collectOnce(stdout, stderr)
		}
	case "run", "enroll", "status":
		err := flags.Parse(args)
		if errors.Is(err, flag.ErrHelp) {
			help(stdout)
			return 0
		}
		if err != nil || flags.NArg() > 0 {
			fmt.Fprintln(stderr, "hw agent: unknown or invalid arguments, run hw agent --help")
			return 2
		}
		for _, s := range settings {
			*s.value = cmp.Or(*s.value, os.Getenv(s.env))
		}
		o.CredsFile = cmp.Or(o.CredsFile, defaultCredsFile)
		insecure, _ := strconv.ParseBool(os.Getenv("HW_ALLOW_INSECURE_HTTP"))
		o.AllowInsecureHTTP = o.AllowInsecureHTTP || insecure
		return agentRun(command, o, interval, force, time.Duration(wait)*time.Second, stdout, stderr)
	}
	help(stderr)
	return 2
}

func agentRun(command string, o run.Options, interval string, force bool, wait time.Duration, stdout, stderr io.Writer) int {
	exit := func(code int, err error) int {
		var coded *run.Error
		if errors.As(err, &coded) {
			code = coded.Code
		}
		if err != nil {
			fmt.Fprintln(stderr, "hw agent:", err)
		}
		return code
	}
	var level slog.Level
	if err := level.UnmarshalText([]byte(cmp.Or(os.Getenv("HW_LOG_LEVEL"), "info"))); err != nil {
		return exit(run.ExitConfig, errors.New("HW_LOG_LEVEL must be debug, info, warn or error"))
	}
	if interval != "" {
		seconds, err := strconv.Atoi(interval)
		if err != nil || seconds < 10 || seconds > 60 {
			return exit(run.ExitConfig, errors.New("interval must be 10 to 60 seconds"))
		}
		o.Interval = time.Duration(seconds) * time.Second
	}
	log.SetOutput(io.Discard)
	o.Log = slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: level}))
	o.Out, o.Clock, o.Source = stdout, clock.Real{}, newCollector(o.Log)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	context.AfterFunc(ctx, stop)
	var err error
	code := 0
	switch command {
	case "run":
		err = run.Run(ctx, o)
	case "enroll":
		err = run.Enroll(ctx, o, force)
	case "status":
		code, err = run.Status(ctx, o, wait)
	}
	if err != nil && code == 0 {
		code = 1
	}
	return exit(code, err)
}

func newCollector(log *slog.Logger) *collect.Collector {
	return collect.New(collect.Options{
		ProcRoot:  os.Getenv("HW_PROC_ROOT"),
		RootFS:    os.Getenv("HW_ROOT_FS"),
		NetIfaces: os.Getenv("HW_NET_IFACES"),
		Clock:     clock.Real{},
		Log:       log,
	})
}

func commit() string {
	info, _ := debug.ReadBuildInfo()
	if info != nil {
		for _, s := range info.Settings {
			if s.Key == "vcs.revision" {
				return s.Value
			}
		}
	}
	return "unknown"
}
