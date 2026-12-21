package version

import "testing"

func TestVersionDefault(t *testing.T) {
	if Version != "dev" {
		t.Fatalf("Version = %q, want %q (set only through -ldflags -X)", Version, "dev")
	}
}

func TestProtocolVersionIsOne(t *testing.T) {
	if ProtocolVersion != 1 {
		t.Fatalf("ProtocolVersion = %d, want 1", ProtocolVersion)
	}
}
