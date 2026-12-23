package cli

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/18cygnus/hostwatch/internal/secrets"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func masterKey(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := Run(append([]string{"master-key", "show"}, args...), &out, &errb)
	return code, out.String(), errb.String()
}

func clearKeyEnv(t *testing.T) {
	for _, name := range []string{"HOSTWATCH_MASTER_KEY", "HOSTWATCH_MASTER_KEY_FILE"} {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
}

func TestFR_SETUP_03_F3_13_ShowRefusesAnEmptyKeyVariable(t *testing.T) {
	clearKeyEnv(t)
	dir := t.TempDir()
	if _, err := secrets.Create(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOSTWATCH_MASTER_KEY", "")
	code, out, errb := masterKey(t, "--config-dir", dir)
	if code != 78 || out != "" || !strings.Contains(errb, "HOSTWATCH_MASTER_KEY is set but empty") {
		t.Fatalf("exit %d stdout %q stderr %q", code, out, errb)
	}
}

func TestFR_SETUP_03_F3_13_ShowPrintsAUsableRecoveryKeyWhileTheHubRuns(t *testing.T) {
	clearKeyEnv(t)
	root := t.TempDir()
	config, data := filepath.Join(root, "etc"), filepath.Join(root, "data")
	key, err := secrets.Create(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: data})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	snapshot := func() string {
		var all strings.Builder
		if err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			content, err := os.ReadFile(path)
			all.WriteString(path + "\n" + string(content))
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return all.String()
	}
	before := snapshot()

	code, out, errb := masterKey(t, "--config-dir", config, "--data-dir", data)
	if code != 0 || out != key.Recovery()+"\n" {
		t.Fatalf("exit %d stdout %q stderr %q", code, out, errb)
	}
	if !strings.Contains(errb, key.ID()) || !strings.Contains(errb, filepath.Join(config, "master.key")) {
		t.Fatalf("stderr %q", errb)
	}
	if snapshot() != before {
		t.Fatal("files changed")
	}

	moved := filepath.Join(root, "new-machine")
	if err := os.Mkdir(moved, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(moved, "master.key"), []byte(out), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOSTWATCH_CONFIG_DIR", moved)
	code, again, errb := masterKey(t)
	if code != 0 || again != out {
		t.Fatalf("restored key: exit %d stdout %q stderr %q", code, again, errb)
	}
}

func TestFR_SETUP_03_F3_13_ShowUsesTheEnvKey(t *testing.T) {
	clearKeyEnv(t)
	key, err := secrets.Create(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOSTWATCH_MASTER_KEY", strings.ToLower(key.Recovery()))
	dir := filepath.Join(t.TempDir(), "etc")
	code, out, errb := masterKey(t, "--config-dir", dir)
	if code != 0 || out != key.Recovery()+"\n" || !strings.Contains(errb, "HOSTWATCH_MASTER_KEY") {
		t.Fatalf("exit %d stdout %q stderr %q", code, out, errb)
	}
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("config folder created")
	}
}

func TestFR_SETUP_03_F3_13_ShowNeverCreatesOrPrintsOnFailure(t *testing.T) {
	clearKeyEnv(t)
	loose := t.TempDir()
	if _, err := secrets.Create(context.Background(), loose); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(loose, "master.key")
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(t.TempDir(), "etc")
	broken := t.TempDir()
	if err := os.WriteFile(filepath.Join(broken, "hub.toml"), []byte("listen = ["), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		args []string
		code int
		says string
	}{
		"no key":        {[]string{"--config-dir", empty}, 1, "does not exist"},
		"loose mode":    {[]string{"--config-dir", loose}, 78, "chmod 600 " + path},
		"unknown flag":  {[]string{"--config-dir", loose, "--nope"}, 2, "unknown flag"},
		"extra operand": {[]string{"--config-dir", loose, "extra"}, 2, "unexpected argument"},
		"bad hub.toml":  {[]string{"--config-dir", broken}, 78, "hub.toml"},
	} {
		code, out, errb := masterKey(t, c.args...)
		if code != c.code || out != "" || !strings.Contains(errb, c.says) {
			t.Errorf("%s: exit %d stdout %q stderr %q", name, code, out, errb)
		}
	}
	if _, err := os.Stat(empty); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("show created something")
	}
}

func TestNFR_19_UsageNamesEveryCommand(t *testing.T) {
	var out, errb bytes.Buffer
	if code := Run([]string{"nope"}, &out, &errb); code != 2 {
		t.Fatalf("exit %d", code)
	}
	for _, command := range []string{"hw hub", "hw agent collect --once", "hw master-key show", "hw --version"} {
		if !strings.Contains(errb.String(), command) {
			t.Errorf("usage misses %q: %s", command, errb.String())
		}
	}
}

func TestFR_SETUP_03_F3_13_ShowHelpExitsZeroWithoutReadingAKey(t *testing.T) {
	clearKeyEnv(t)
	dir := t.TempDir()
	if _, err := secrets.Create(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	for _, flag := range []string{"--help", "-h"} {
		code, out, errb := masterKey(t, "--config-dir", dir, flag)
		if code != 0 || errb != "" || !strings.HasPrefix(out, "usage: hw master-key show [--config-dir DIR]\n") {
			t.Fatalf("%s: exit %d stdout %q stderr %q", flag, code, out, errb)
		}
	}
}

func TestNFR_14_UsageErrorsNeverRepeatAnArgument(t *testing.T) {
	clearKeyEnv(t)
	key, err := secrets.Create(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	text := key.Recovery()
	bare := strings.ReplaceAll(text, "-", "")
	lower := strings.ToLower(bare)
	dir := t.TempDir()
	for _, command := range [][]string{
		{},
		{"hub", "--config-dir", dir},
		{"master-key", "show", "--config-dir", dir},
		{"master-key"},
		{"agent"},
		{"agent", "collect"},
		{"agent", "collect", "--once"},
		{"--version"},
		{"version"},
	} {
		for _, args := range [][]string{
			{text},
			{lower},
			{"--" + text},
			{"-" + lower},
			{"--" + lower + "=x"},
			{"--recovery-key=" + text},
			{"---" + text},
			{"-=" + text},
			{"--reset-metrics=" + text},
			{"--", text},
			{"--listen", "127.0.0.1:0", text},
		} {
			full := append(slices.Clone(command), args...)
			var out, errb bytes.Buffer
			code := Run(full, &out, &errb)
			if code != 2 {
				t.Errorf("%v: exit %d %s", full, code, errb.String())
			}
			printed := strings.ToUpper(strings.ReplaceAll(out.String()+errb.String(), "-", ""))
			for part := range slices.Chunk([]byte(bare), 8) {
				if len(part) == 8 && strings.Contains(printed, string(part)) {
					t.Errorf("%q shows %q: %s", full, part, errb.String())
					break
				}
			}
		}
	}
}

func TestNFR_14_UsageErrorsStillSayWhatIsWrong(t *testing.T) {
	for want, args := range map[string][]string{
		"unexpected argument (see --help)":                      {"hub", "--listen", "127.0.0.1:0", "extra"},
		"unknown flag, missing value or bad value (see --help)": {"hub", "--nope"},
	} {
		var out, errb bytes.Buffer
		if code := Run(args, &out, &errb); code != 2 || !strings.Contains(errb.String(), want) {
			t.Errorf("%v: exit %d %q, want %q", args, code, errb.String(), want)
		}
	}
}
