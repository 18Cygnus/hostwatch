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
		fmt.Fprintf(stdout, "hostwatch %s protocol_version=%d\n", version.Version, version.ProtocolVersion)
		return 0
	case slices.Equal(args, []string{"agent", "collect", "--once"}):
		return collectOnce(stdout, stderr)
	}
	fmt.Fprintln(stderr, "usage: hostwatch --version | hostwatch agent collect --once")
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
