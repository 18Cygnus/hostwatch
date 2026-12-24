package version

import (
	"strings"

	"golang.org/x/mod/semver"
)

const (
	ProtocolVersion = 1
	MinAgent        = "0.1.0-alpha.1"
)

var Version = "dev"

func Older(have, than string) bool {
	h, t := "v"+strings.TrimPrefix(have, "v"), "v"+strings.TrimPrefix(than, "v")
	return semver.IsValid(h) && semver.IsValid(t) && semver.Compare(h, t) < 0
}
