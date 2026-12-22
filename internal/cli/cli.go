package cli

import (
	"fmt"
	"io"

	"github.com/18cygnus/hostwatch/internal/version"
)

func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 1 && (args[0] == "--version" || args[0] == "version") {
		fmt.Fprintf(stdout, "hw %s protocol_version=%d\n", version.Version, version.ProtocolVersion)
		return 0
	}
	fmt.Fprintln(stderr, "usage: hw --version")
	return 2
}
