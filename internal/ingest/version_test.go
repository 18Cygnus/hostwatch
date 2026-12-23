package ingest_test

import (
	"testing"

	"github.com/18cygnus/hostwatch/internal/ingest"
)

func TestFR_AGENT_09_OutdatedAgent(t *testing.T) {
	for version, want := range map[string]bool{
		"0.0.9": true, "v0.0.9": true, "0.0.10-rc1": true, "0.1.0": false, "v0.1.0": false, "0.10.0": false, "1.0.0": false,
		"0.1.0-rc1": false, "dev": false, "": false, "0.1": false,
	} {
		if got := ingest.AgentOutdated(version); got != want {
			t.Errorf("AgentOutdated(%q) = %v, want %v", version, got, want)
		}
	}
}
