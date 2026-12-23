//go:build dev

package cli

import "github.com/18cygnus/hostwatch/internal/devtools"

func init() { devCommand = devtools.Command }
