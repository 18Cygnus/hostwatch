package cli

import (
	"fmt"
	"io"
	"os"

	"github.com/18cygnus/hostwatch/internal/secrets"
)

func showMasterKey(args []string, stdout, stderr io.Writer) int {
	cfg, code, ok := loadConfig("hw master-key show", "usage: hw master-key show [--config-dir DIR]\n", args, stdout, stderr)
	if !ok {
		return code
	}
	key, source, err := secrets.Load(cfg.ConfigDir, os.LookupEnv)
	if err != nil {
		fmt.Fprintln(stderr, "hw master-key show:", err)
		return exitCode(err)
	}
	fmt.Fprintf(stderr, "key id %s, read from %s\n", key.ID(), source)
	fmt.Fprintln(stdout, key.Recovery())
	return 0
}
