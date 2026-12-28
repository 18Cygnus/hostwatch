package version

import (
	"os"
	"regexp"
	"testing"
)

func TestVersionDefault(t *testing.T) {
	if Version != "dev" {
		t.Fatalf("Version = %q, want %q (set only through -ldflags -X)", Version, "dev")
	}
}

func TestFR_AGENT_09_OlderVersionComparison(t *testing.T) {
	for _, c := range []struct {
		have, want string
		older      bool
	}{{"0.1.0", "0.2.0", true}, {"0.10.0", "0.9.0", false}, {"v1.0.0-rc1", "1.0.1", true}, {"1.0.0", "1.0.0", false}, {"dev", "9.0.0", false},
		{"1.0.0", "", false}, {"", "0.1.0", false}, {"v0.0.9", "0.1.0", true}, {"0.0.10-rc1", "0.1.0", true}, {"0.1", "0.1.0", false},
		{"0.1.0-alpha.1", "0.1.0-alpha.2", true}, {"0.1.0-alpha.2", "0.1.0-alpha.10", true}, {"0.1.0-alpha.2", "0.1.0-alpha.1", false},
		{"0.1.0-alpha.1", "0.1.0", true}, {"0.1.0", "0.1.0-alpha.1", false}, {"v0.1.0-alpha.1", "0.1.0-alpha.1", false},
		{"0.1.0-alpha.3", "0.1.0-rc.1", true}, {"0.1.0-rc.1", "0.1.0-alpha.3", false}, {"0.1.0-rc.2", "0.1.0-rc.10", true}, {"0.1.0-rc.1", "0.1.0", true}, {"0.1.0", "0.1.0-rc.1", false}} {
		if got := Older(c.have, c.want); got != c.older {
			t.Errorf("Older(%q, %q) = %v", c.have, c.want, got)
		}
	}
}

func TestFR_AGENT_09_R0_10_AgentsOfTheNewestReleaseAreNotOutdated(t *testing.T) {
	changelog, err := os.ReadFile("../../CHANGELOG.md")
	if err != nil {
		t.Fatal(err)
	}
	released := regexp.MustCompile(`(?m)^## (\d\S*)`).FindStringSubmatch(string(changelog))
	if released == nil {
		t.Fatal("CHANGELOG.md has no version heading")
	}
	if Older(released[1], MinAgent) || !Older("0.0.9", MinAgent) {
		t.Fatalf("MinAgent %s does not fit the release %s", MinAgent, released[1])
	}
}
