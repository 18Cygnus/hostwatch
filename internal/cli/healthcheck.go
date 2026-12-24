package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/18cygnus/hostwatch/internal/config"
)

const (
	healthcheckTimeout = 3 * time.Second
	healthcheckUsage   = `usage: hw healthcheck [--url URL]

Exit 0 when the hub answers 200, 1 when it does not within 3 seconds.
Without --url it asks http://127.0.0.1:<port of listen>/healthz, where listen
comes from HOSTWATCH_LISTEN or <config_dir>/hub.toml (HOSTWATCH_CONFIG_DIR).
`
)

func healthcheck(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("hw healthcheck", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	url := flags.String("url", "", "")
	err := flags.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(stdout, healthcheckUsage)
		return 0
	}
	if err != nil || flags.NArg() > 0 {
		fmt.Fprint(stderr, healthcheckUsage)
		return exitUsage
	}
	if *url == "" {
		cfg, err := config.Load(nil, os.Getenv)
		if err != nil {
			fmt.Fprintf(stderr, "hw healthcheck: %v (or pass --url)\n", err)
			return exitError
		}
		_, port, _ := net.SplitHostPort(cfg.Listen)
		*url = "http://127.0.0.1:" + port + "/healthz"
	}
	client := &http.Client{Timeout: healthcheckTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Get(*url)
	if err == nil {
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			err = fmt.Errorf("%s answered %s", resp.Request.URL.Redacted(), resp.Status)
		}
	}
	if err != nil {
		fmt.Fprintln(stderr, "hw healthcheck:", err)
		return exitError
	}
	return 0
}
