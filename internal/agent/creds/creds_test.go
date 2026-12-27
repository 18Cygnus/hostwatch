package creds

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"math/rand/v2"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

var sampleCreds = Credentials{
	Version: 1, HubURL: "https://hub.example.net", HostID: "hst_01TEST", AgentSecret: "hwa_TESTTESTTEST", Name: "app",
}

func path(t *testing.T) string { return filepath.Join(t.TempDir(), "state", "credentials.json") }

func mode(t *testing.T, path string) fs.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

func save(t *testing.T, path string, v Credentials) {
	t.Helper()
	if err := Save(path, v); err != nil {
		t.Fatal(err)
	}
}

func saveState(t *testing.T, path string, s State) {
	t.Helper()
	if err := SaveState(path, s); err != nil {
		t.Fatal(err)
	}
}

func files(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestAC_AGENT_27_AC_SEC_13_FilesArePrivateFromCreation(t *testing.T) {
	old := syscall.Umask(0)
	defer syscall.Umask(old)
	p := path(t)
	save(t, p, sampleCreds)
	saveState(t, StatePath(p), State{Version: 1, State: "online"})
	if d, c, s := mode(t, filepath.Dir(p)), mode(t, p), mode(t, StatePath(p)); d != 0o700 || c != 0o600 || s != 0o600 {
		t.Fatalf("modes %o %o %o", d, c, s)
	}
	got, err := Open(p, slog.New(slog.DiscardHandler))
	if err != nil || got != sampleCreds {
		t.Fatalf("%+v %v", got, err)
	}
	state, err := ReadState(StatePath(p))
	if err != nil || state.State != "online" {
		t.Fatalf("%+v %v", state, err)
	}
}

func TestFR_AGENT_03_LooseModeIsRepairedWithAWarning(t *testing.T) {
	p := path(t)
	save(t, p, sampleCreds)
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	if _, err := Open(p, slog.New(slog.NewTextHandler(&logs, nil))); err != nil {
		t.Fatal(err)
	}
	if mode(t, p) != 0o600 || !strings.Contains(logs.String(), "level=WARN") || strings.Contains(logs.String(), "hwa_") {
		t.Fatalf("mode %o logs %s", mode(t, p), logs.String())
	}
}

func TestFR_AGENT_03_AnotherUsersFileIsRefused(t *testing.T) {
	info, err := os.Stat("/etc/passwd")
	if err != nil || info.Sys().(*syscall.Stat_t).Uid == uint32(os.Geteuid()) {
		t.Skip("no file owned by another user")
	}
	if _, err := Open("/etc/passwd", slog.New(slog.DiscardHandler)); err == nil || !strings.Contains(err.Error(), "owned by") {
		t.Fatal(err)
	}
}

func TestFR_AGENT_03_BrokenFilesAreRefused(t *testing.T) {
	good := `{"version":1,"hub_url":"https://h","host_id":"hst_1","agent_secret":"hwa_x"}`
	for name, body := range map[string]string{
		"empty":       "",
		"truncated":   good[:20],
		"not json":    "nope",
		"version":     strings.Replace(good, `:1,`, `:2,`, 1),
		"no url":      strings.Replace(good, "https://h", "", 1),
		"bad host id": strings.Replace(good, "hst_", "x", 1),
		"bad secret":  strings.Replace(good, "hwa_x", "hwa_x\\n", 1),
		"no secret":   strings.Replace(good, "hwa_x", "", 1),
		"spaced":      strings.Replace(good, "hwa_x", "hwa_a b", 1),
		"escape id":   strings.Replace(good, "hst_1", "hst_\\u001b[2J", 1),
	} {
		p := filepath.Join(t.TempDir(), "credentials.json")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Read(p); err == nil || errors.Is(err, fs.ErrNotExist) || strings.Contains(err.Error(), "hwa_x") ||
			!strings.Contains(err.Error(), "run hw agent enroll --hub URL --token TOKEN --force") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := Read(filepath.Join(t.TempDir(), "missing")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestFR_AGENT_03_PrepareFailsBeforeAnythingIsWritten(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{filepath.Join(file, "credentials.json"), t.TempDir()} {
		if err := Prepare(p); err == nil {
			t.Errorf("%s: no error", p)
		}
	}
	p := path(t)
	if err := Prepare(p); err != nil || len(files(t, filepath.Dir(p))) != 0 {
		t.Fatal(err, files(t, filepath.Dir(p)))
	}
}

func child(mode, path string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$")
	cmd.Env = append(os.Environ(), "CREDS_HELPER="+mode, "CREDS_PATH="+path)
	return cmd
}

func TestHelperProcess(t *testing.T) {
	p := os.Getenv("CREDS_PATH")
	switch os.Getenv("CREDS_HELPER") {
	case "full disk":
		signal.Ignore(syscall.SIGXFSZ)
		if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: 8, Max: 8}); err != nil {
			t.Fatal(err)
		}
		saved, prepared := Save(p, sampleCreds), Prepare(p)
		signal.Reset()
		if saved == nil || prepared == nil {
			os.Exit(1)
		}
		os.Exit(0)
	case "lock":
		if _, err := Lock(t.Context(), p); err != nil {
			os.Exit(1)
		}
		os.Stdout.WriteString("locked\n")
		time.Sleep(time.Minute)
	case "forever":
		for i := 0; ; i++ {
			next := sampleCreds
			next.Name = strings.Repeat("n", 1+i%5000)
			if err := Save(p, next); err != nil {
				os.Exit(1)
			}
		}
	}
}

func TestFR_AGENT_03_ASymlinkTargetKeepsItsMode(t *testing.T) {
	dir := t.TempDir()
	target, link := filepath.Join(dir, "other"), filepath.Join(dir, "credentials.json")
	if err := cmp.Or(os.WriteFile(target, []byte("not credentials"), 0o644), os.Symlink(target, link)); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(link, slog.New(slog.DiscardHandler)); err == nil {
		t.Fatal("accepted")
	}
	if got := mode(t, target); got != 0o644 {
		t.Fatalf("target mode changed to %o", got)
	}
}

func TestFR_AGENT_03_ALeftoverTemporaryFileIsReplaced(t *testing.T) {
	p := path(t)
	save(t, p, sampleCreds)
	outside := filepath.Join(t.TempDir(), "outside")
	if err := cmp.Or(os.WriteFile(outside, []byte("keep"), 0o644), os.Symlink(outside, p+".tmp")); err != nil {
		t.Fatal(err)
	}
	save(t, p, sampleCreds)
	data, err := os.ReadFile(outside)
	if err != nil || string(data) != "keep" || !slices.Equal(files(t, filepath.Dir(p)), []string{"credentials.json"}) {
		t.Fatal(string(data), err, files(t, filepath.Dir(p)))
	}
}

func TestFR_AGENT_02_TheEnrollmentLockIsExclusiveAndDiesWithItsProcess(t *testing.T) {
	p := path(t)
	holder := child("lock", p)
	out, err := holder.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	defer holder.Process.Kill()
	if line, err := bufio.NewReader(out).ReadString('\n'); line != "locked\n" {
		t.Fatal(line, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if _, err := Lock(ctx, p); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("locked twice: %v", err)
	}
	if err := holder.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	holder.Wait()
	for range 2 {
		release, err := Lock(t.Context(), p)
		if err != nil {
			t.Fatal(err)
		}
		release()
	}
	if mode(t, filepath.Dir(p)) != 0o700 || len(files(t, filepath.Dir(p))) != 0 {
		t.Fatal(files(t, filepath.Dir(p)))
	}
}

func TestFR_AGENT_03_FullDiskKeepsTheOldFile(t *testing.T) {
	p := path(t)
	save(t, p, sampleCreds)
	if out, err := child("full disk", p).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	got, err := Read(p)
	if err != nil || got != sampleCreds || len(files(t, filepath.Dir(p))) != 1 {
		t.Fatalf("%+v %v %v", got, err, files(t, filepath.Dir(p)))
	}
}

func TestFR_AGENT_03_KillDuringSaveNeverLeavesAHalfFile(t *testing.T) {
	p := path(t)
	save(t, p, sampleCreds)
	for range 60 {
		cmd := child("forever", p)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(20*time.Millisecond + rand.N(30*time.Millisecond))
		if err := cmd.Process.Kill(); err != nil {
			t.Fatal(err)
		}
		cmd.Wait()
		if _, err := Read(p); err != nil || mode(t, p) != 0o600 {
			t.Fatal(err)
		}
		if names := files(t, filepath.Dir(p)); len(names) > 2 {
			t.Fatalf("temporary files pile up: %v", names)
		}
		for _, name := range files(t, filepath.Dir(p)) {
			if got := mode(t, filepath.Join(filepath.Dir(p), name)); got != 0o600 {
				t.Fatalf("%s has mode %o", name, got)
			}
		}
	}
}
