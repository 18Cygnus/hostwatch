package cli

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"log/slog"

	"github.com/18cygnus/hostwatch/internal/version"
)

var devCommand func(args []string, stdout, stderr io.Writer) int

func Run(args []string, stdout, stderr io.Writer) int {
	switch {
	case len(args) > 0 && args[0] == "dev" && devCommand != nil:
		return devCommand(args[1:], stdout, stderr)
	case len(args) == 1 && (args[0] == "--version" || args[0] == "version"):
		fmt.Fprintf(stdout, "hw %s protocol_version=%d\n", version.Version, version.ProtocolVersion)
		return 0
	case len(args) > 0 && args[0] == "hub":
		return runHub(args[1:], stdout, stderr)
	case len(args) > 0 && args[0] == "agent":
		return agentCommand(args[1:], stdout, stderr)
	case len(args) > 0 && args[0] == "bootstrap-token":
		return bootstrapToken(args[1:], stdout, stderr)
	case len(args) >= 2 && args[0] == "master-key" && args[1] == "show":
		return showMasterKey(args[2:], stdout, stderr)
	}
	fmt.Fprintln(stderr, "usage: hw hub [flags] | hw agent collect --once | hw agent --help | hw bootstrap-token [flags] | hw master-key show [flags] | hw --version")
	return 2
}

func collectOnce(stdout, stderr io.Writer) int {
	sample := newCollector(slog.New(slog.NewTextHandler(stderr, nil))).Collect(context.Background())
	err := json.MarshalWrite(stdout, sample)
	if err == nil {
		_, err = fmt.Fprintln(stdout)
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}
