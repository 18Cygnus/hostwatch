package version

import "testing"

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
		{"1.0.0", "", false}, {"", "0.1.0", false}, {"v0.0.9", "0.1.0", true}, {"0.0.10-rc1", "0.1.0", true}, {"0.1", "0.1.0", false}} {
		if got := Older(c.have, c.want); got != c.older {
			t.Errorf("Older(%q, %q) = %v", c.have, c.want, got)
		}
	}
}
