package cli

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"

	"github.com/18cygnus/hostwatch/internal/agent/collect"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/version"
)

func Run(args []string, stdout, stderr io.Writer) int {
	switch {
	case len(args) == 1 && (args[0] == "--version" || args[0] == "version"):
		fmt.Fprintf(stdout, "hw %s protocol_version=%d\n", version.Version, version.ProtocolVersion)
		return 0
	case len(args) > 0 && args[0] == "hub":
		return runHub(args[1:], stdout, stderr)
	case slices.Equal(args, []string{"agent", "collect", "--once"}):
		return collectOnce(stdout, stderr)
	case len(args) >= 2 && args[0] == "master-key" && args[1] == "show":
		return showMasterKey(args[2:], stdout, stderr)
	}
	fmt.Fprintln(stderr, "usage: hw hub [flags] | hw agent collect --once | hw master-key show [flags] | hw --version")
	return 2
}

func collectOnce(stdout, stderr io.Writer) int {
	sample := collect.New(collect.Options{
		ProcRoot:  os.Getenv("HW_PROC_ROOT"),
		RootFS:    os.Getenv("HW_ROOT_FS"),
		NetIfaces: os.Getenv("HW_NET_IFACES"),
		Clock:     clock.Real{},
		Log:       slog.New(slog.NewTextHandler(stderr, nil)),
	}).Collect(context.Background())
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
