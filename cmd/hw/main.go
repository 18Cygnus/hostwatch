package main

import (
	"os"
	_ "time/tzdata"

	"github.com/18cygnus/hostwatch/internal/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:], os.Stdout, os.Stderr))
}
