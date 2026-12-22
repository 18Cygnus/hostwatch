package cli

import (
	"fmt"
	"io"
	"os"

	"github.com/18cygnus/hostwatch/internal/config"
	"github.com/18cygnus/hostwatch/internal/secrets"
)

func showMasterKey(args []string, stdout, stderr io.Writer) int {
	cfg, err := config.Load(args, os.Getenv)
	if err != nil {
		fmt.Fprintln(stderr, "hw master-key show:", err)
		return 78
	}
	key, source, err := secrets.Load(cfg.ConfigDir, os.LookupEnv)
	if err != nil {
		fmt.Fprintln(stderr, "hw master-key show:", err)
		return 1
	}
	fmt.Fprintf(stderr, "key id %s, read from %s\n", key.ID(), source)
	fmt.Fprintln(stdout, key.Recovery())
	return 0
}
