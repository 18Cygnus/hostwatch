package version

import (
	"go/version"
	"strings"
)

const (
	ProtocolVersion = 1
	MinAgent        = "0.1.0"
)

var Version = "dev"

func Older(have, than string) bool {
	h, t := "go"+strings.TrimPrefix(have, "v"), "go"+strings.TrimPrefix(than, "v")
	return version.IsValid(h) && version.IsValid(t) && version.Compare(h, t) < 0
}
