package e2e

import (
	"context"
	"encoding/json/v2"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func guideBlock(t *testing.T) string {
	t.Helper()
	guide, err := os.ReadFile("../../../docs/deploy/hub.md")
	if err != nil {
		t.Fatal(err)
	}
	_, part, found := strings.Cut(string(guide), "\n## Backups on another disk\n")
	part, _, _ = strings.Cut(part, "\n## ")
	_, block, opened := strings.Cut(part, "```sh\nHUB=")
	block, _, closed := strings.Cut(block, "\n```")
	if !found || !opened || !closed {
		t.Fatal("the guide has no block that sets the folder")
	}
	return "HUB=" + block
}

func TestFR_BACKUP_01_Q1_Q6_TheGuideBlockMakesNoBackupOfAFolderTheHubRefused(t *testing.T) {
	for _, tool := range []string{"bash", "curl"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(err)
		}
	}
	const awkward = `quote " and \ backslash`
	w := newWorld(t)
	w.start()
	b := w.admin()
	change, err := json.Marshal(map[string]string{"current_password": password, "new_password": awkward})
	if err != nil {
		t.Fatal(err)
	}
	b.want(204, "POST", "/api/v1/me/password", string(change))
	disk := t.TempDir()
	paste := func(folder string) string {
		t.Helper()
		script := strings.NewReplacer("https://hub.example.net", w.url, "you@example.net", email,
			"FOLDER=/mnt/usb/hostwatch", "FOLDER="+folder, "sleep 10", "sleep 2").Replace(guideBlock(t))
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		shell := exec.CommandContext(ctx, "bash", "-c", script)
		shell.Dir, shell.Stdin = t.TempDir(), strings.NewReader(awkward+"\n")
		out, err := shell.CombinedOutput()
		if err != nil {
			t.Fatal(err, string(out))
		}
		return string(out)
	}
	if out := paste("/nowhere/at/all"); !strings.Contains(out, "no backup was made") || !strings.Contains(out, "does not exist") || strings.Contains(out, `"status":"ok"`) {
		t.Fatal(out)
	}
	if got := b.want(200, "GET", "/api/v1/backups", "").list("items"); len(got) != 0 {
		t.Fatal("a backup was made although the folder was refused", got)
	}
	if out := paste(disk); !strings.Contains(out, `"status":"ok"`) || strings.Contains(out, "no backup was made") {
		t.Fatal(out)
	}
	if left, _ := os.ReadDir(disk); len(left) != 2 {
		t.Fatal("the mark and one archive:", left)
	}
}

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
	if asking != 2 {
		t.Fatal("blocks that ask for the password:", asking)
	}
}
