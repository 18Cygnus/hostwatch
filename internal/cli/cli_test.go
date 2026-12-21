package cli

import (
	"bytes"
	"testing"
)

func TestNFR_19_VersionPrintsVersionAndProtocol(t *testing.T) {
	for _, arg := range []string{"--version", "version"} {
		var out, errb bytes.Buffer
		if code := Run([]string{arg}, &out, &errb); code != 0 {
			t.Fatalf("%s: exit %d", arg, code)
		}
		if got, want := out.String(), "hostwatch dev protocol_version=1\n"; got != want {
			t.Fatalf("%s: stdout %q, want %q", arg, got, want)
		}
	}
}

func TestUnknownArgsExitTwo(t *testing.T) {
	var out, errb bytes.Buffer
	if code := Run([]string{"nope"}, &out, &errb); code != 2 {
		t.Fatalf("exit %d, want 2", code)
	}
	if out.Len() != 0 || errb.Len() == 0 {
		t.Fatalf("stdout %q stderr %q", out.String(), errb.String())
	}
}
