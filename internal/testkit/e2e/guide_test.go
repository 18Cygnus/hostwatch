package e2e

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestFR_BACKUP_01_ARY111_A16_APastedBlockThatAsksForThePasswordReadsWhatIsTypedAfterIt(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip(err)
	}
	guide, err := os.ReadFile("../../../docs/deploy/hub.md")
	if err != nil {
		t.Fatal(err)
	}
	const stubs = "curl() { case \"$*\" in *@-*) cat >/dev/null ;; esac; }\nsleep() { :; }\n"
	asking := 0
	for _, part := range strings.Split(string(guide), "\n```sh\n")[1:] {
		block, _, _ := strings.Cut(part, "\n```")
		if !strings.Contains(block, "read -r -s") {
			continue
		}
		asking++
		shell := exec.CommandContext(t.Context(), "bash")
		shell.Dir = t.TempDir()
		shell.Stdin = strings.NewReader(stubs + block + "\ntyped-password\nprintf 'read:%s:' \"$PASSWORD\"\n")
		out, err := shell.Output()
		if err != nil || !strings.Contains(string(out), "read:typed-password:") {
			t.Error("the block ate its own lines as the password:", err, string(out), block)
		}
	}
	if asking != 1 {
		t.Fatal("blocks that ask for the password:", asking)
	}
}
