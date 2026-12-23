//go:build dev

package devtools

import (
	"context"
	"encoding/json/v2"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/18cygnus/hostwatch/internal/agent/client"
)

const usage = `usage: hw dev seed --hub URL --email ADDRESS --password PASSWORD [--setup-code CODE] [--force]
       hw dev sim-agents --hub URL --token TOKEN [--n 30] [--interval 15s] [--profile healthy,cpu,flap,skew,disk] [--flood] [--duration 30m]
HW_DEV_PASSWORD and HW_TOKEN stand in for --password and --token.
`

func Command(args []string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	return command(ctx, args, stdout, stderr)
}

func command(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("hw dev", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var hubURL string
	flags.StringVar(&hubURL, "hub", "", "")
	var run func() (any, error)
	var valid func() bool
	switch {
	case len(args) > 0 && args[0] == "seed":
		var o seedOptions
		flags.StringVar(&o.email, "email", "", "")
		flags.StringVar(&o.password, "password", os.Getenv("HW_DEV_PASSWORD"), "")
		flags.StringVar(&o.setupCode, "setup-code", "", "")
		flags.BoolVar(&o.force, "force", false, "")
		valid = func() bool { return o.email != "" && o.password != "" }
		run = func() (any, error) { return seedHub(ctx, hubURL, o, stderr) }
	case len(args) > 0 && args[0] == "sim-agents":
		var o simOptions
		var profiles string
		flags.StringVar(&o.token, "token", os.Getenv("HW_TOKEN"), "")
		flags.IntVar(&o.hosts, "n", 30, "")
		flags.DurationVar(&o.interval, "interval", 15*time.Second, "")
		flags.DurationVar(&o.duration, "duration", 0, "")
		flags.StringVar(&profiles, "profile", healthy, "")
		flags.BoolVar(&o.flood, "flood", false, "")
		valid = func() bool {
			o.profiles = strings.Split(profiles, ",")
			unknown := slices.ContainsFunc(o.profiles, func(p string) bool { return !slices.Contains(knownProfiles, p) })
			return o.token != "" && !unknown && o.interval >= 10*time.Second && o.interval <= time.Minute && o.hosts >= 0 && (o.hosts > 0 || o.flood)
		}
		run = func() (any, error) { return simulate(ctx, hubURL, o, stderr) }
	}
	ok := run != nil && flags.Parse(args[1:]) == nil && flags.NArg() == 0 && valid()
	if ok {
		_, err := client.New(hubURL, true)
		ok = err == nil
	}
	if !ok {
		fmt.Fprint(stderr, usage)
		return 2
	}
	summary, err := run()
	if summary != nil {
		if werr := json.MarshalWrite(stdout, summary, json.Deterministic(true)); werr == nil {
			fmt.Fprintln(stdout)
		}
	}
	if err != nil {
		fmt.Fprintln(stderr, "hw dev:", err)
		return 1
	}
	return 0
}
