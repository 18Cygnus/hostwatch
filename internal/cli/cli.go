package cli

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"log/slog"

	"github.com/18cygnus/hostwatch/internal/version"
)

const usage = `hw is the hostwatch hub and agent in one program.

usage: hw <command> [flags]

commands:
  hub                  run the hub: web UI, API and databases (hw hub --help)
  agent                monitor this machine and report to a hub (hw agent --help)
  healthcheck          exit 0 when the hub on this machine is healthy
  restore              put a backup back (hw restore --help)
  bootstrap-token      print a new setup code, before the first user exists
  user create-admin    make an admin account
  user reset-password  set a new password for an account
  public-url set URL   change the public URL of the hub
  master-key show      print the recovery key
  version              print the version, also --version

restore, bootstrap-token, user and public-url need the hub to be stopped.

To start: run a hub with 'hw hub --data-dir DIR --config-dir DIR', or add this
server to a running hub with the command that Add host shows there.
`

var devCommand func(args []string, stdout, stderr io.Writer) int

func Run(args []string, stdout, stderr io.Writer) int {
	switch {
	case len(args) == 1 && (args[0] == "--help" || args[0] == "-h" || args[0] == "help"):
		fmt.Fprint(stdout, usage)
		return 0
	case len(args) > 0 && args[0] == "healthcheck":
		return healthcheck(args[1:], stdout, stderr)
	case len(args) > 0 && args[0] == "dev" && devCommand != nil:
		return devCommand(args[1:], stdout, stderr)
	case len(args) == 1 && (args[0] == "--version" || args[0] == "version"):
		fmt.Fprintf(stdout, "hw %s protocol_version=%d\n", version.Version, version.ProtocolVersion)
		return 0
	case len(args) > 0 && args[0] == "hub":
		return runHub(args[1:], stdout, stderr)
	case len(args) > 0 && args[0] == "agent":
		return agentCommand(args[1:], stdout, stderr)
	case len(args) > 0 && args[0] == "restore":
		return restore(args[1:], stdout, stderr)
	case len(args) > 0 && args[0] == "bootstrap-token":
		return bootstrapToken(args[1:], stdout, stderr)
	case len(args) >= 2 && args[0] == "master-key" && args[1] == "show":
		return showMasterKey(args[2:], stdout, stderr)
	case len(args) >= 2 && args[0] == "user" && args[1] == "create-admin":
		return createAdmin(args[2:], stdout, stderr)
	case len(args) >= 2 && args[0] == "user" && args[1] == "reset-password":
		return resetPassword(args[2:], stdout, stderr)
	case len(args) >= 2 && args[0] == "public-url" && args[1] == "set":
		return setPublicURL(args[2:], stdout, stderr)
	}
	fmt.Fprint(stderr, usage)
	return exitUsage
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
