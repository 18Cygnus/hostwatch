package main

import (
	"fmt"
	"os"

	"github.com/18cygnus/hostwatch/internal/version"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 1 && args[0] == "--version" {
		fmt.Println("hostwatch", version.Version)
		return 0
	}
	fmt.Fprintln(os.Stderr, "usage: hostwatch --version")
	return 2
}
