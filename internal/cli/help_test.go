package cli

import (
	"bytes"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

var commands = []string{"hub", "agent", "healthcheck", "restore", "bootstrap-token", "user create-admin", "user reset-password",
	"public-url set URL", "master-key show", "version"}

func TestNFR_19_R0_08_HelpNamesEveryCommandAndTheNextStep(t *testing.T) {
	for _, arg := range []string{"--help", "-h", "help"} {
		code, out, errb := hw(arg)
		if code != 0 || errb != "" {
			t.Fatalf("%s: exit %d, stderr %q", arg, code, errb)
		}
		for _, want := range append(commands, "hw hub --data-dir", "Add host") {
			if !strings.Contains(out, want) {
				t.Errorf("%s does not mention %q:\n%s", arg, want, out)
			}
		}
	}
	_, help, _ := hw("--help")
	for _, args := range [][]string{nil, {"nope"}, {"--help", "extra"}} {
		if code, out, errb := hw(args...); code != 2 || out != "" || errb != help {
			t.Errorf("%q: exit %d %q %q", args, code, out, errb)
		}
	}
}

func TestNFR_19_R0_08_EveryListedCommandExists(t *testing.T) {
	_, help, _ := hw("--help")
	_, list, _ := strings.Cut(help, "commands:\n")
	list, _, _ = strings.Cut(list, "\n\n")
	var listed []string
	for line := range strings.Lines(list) {
		name, _, _ := strings.Cut(strings.TrimSpace(line), "  ")
		listed = append(listed, name)
	}
	if strings.Join(listed, " ") != strings.Join(commands, " ") {
		t.Fatalf("listed %q", listed)
	}
	for _, command := range commands {
		args := append(strings.Fields(strings.TrimSuffix(command, " URL")), "--help")
		if command == "version" {
			args = args[:1]
		}
		if code, out, errb := hw(args...); code != 0 || out == "" {
			t.Errorf("%q: exit %d %q %q", args, code, out, errb)
		}
	}
}

func TestFR_HUB_01_R0_08_AnOrdinaryUserIsToldAboutTheFolderFlags(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root may write anywhere")
	}
	for _, name := range []string{"HOSTWATCH_MASTER_KEY", "HOSTWATCH_MASTER_KEY_FILE"} {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
	locked := filepath.Join(t.TempDir(), "locked")
	if err := os.Mkdir(locked, 0o500); err != nil {
		t.Fatal(err)
	}
	unreadable := t.TempDir()
	if err := os.WriteFile(filepath.Join(unreadable, "hub.toml"), nil, 0); err != nil {
		t.Fatal(err)
	}
	open := t.TempDir()
	for name, args := range map[string][]string{
		"data dir":   {"--config-dir", open, "--data-dir", filepath.Join(locked, "data")},
		"config dir": {"--config-dir", filepath.Join(locked, "config"), "--data-dir", open},
		"hub.toml":   {"--config-dir", unreadable, "--data-dir", open},
	} {
		code, _, errb := hw(append([]string{"hub", "--listen", "127.0.0.1:0"}, args...)...)
		if code == 0 || !strings.Contains(errb, "permission denied") || !strings.Contains(errb, "--data-dir") || !strings.Contains(errb, "--config-dir") {
			t.Errorf("%s: exit %d %s", name, code, errb)
		}
	}
}

func TestFR_HUB_01_R0_08_OtherStartFailuresDoNotBlameTheFolders(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	code, _, errb := hw("hub", "--listen", busy.Addr().String(), "--config-dir", t.TempDir(), "--data-dir", t.TempDir())
	if code != 1 || strings.Contains(errb, "--data-dir") {
		t.Errorf("exit %d %s", code, errb)
	}
}

func TestFR_HUB_01_R0_08_OnlyAForbiddenFileAsksForOtherFolders(t *testing.T) {
	for name, c := range map[string]struct {
		err    error
		hinted bool
	}{
		"forbidden file": {&fs.PathError{Op: "mkdir", Path: "/var/lib/hostwatch", Err: syscall.EACCES}, true},
		"forbidden port": {&net.OpError{Op: "listen", Err: os.NewSyscallError("bind", syscall.EACCES)}, false},
		"full disk":      {&fs.PathError{Op: "write", Path: "x", Err: syscall.ENOSPC}, false},
		"anything else":  {errors.New("metrics.db: database was written by a newer hostwatch"), false},
	} {
		var out bytes.Buffer
		if hintFolders(&out, c.err); (out.Len() > 0) != c.hinted {
			t.Errorf("%s: %q", name, out.String())
		}
	}
}
