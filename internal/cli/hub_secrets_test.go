package cli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/secrets"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func buildHW(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "hw")
	if out, err := exec.Command("go", "build", "-o", bin, "../../cmd/hw").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return bin
}

type hubRun struct {
	log   string
	code  int
	ready bool
}

func runHW(t *testing.T, bin, config, data string) hubRun {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "hub", "--config-dir", config, "--data-dir", data, "--listen", "127.0.0.1:0")
	cmd.Env = slices.DeleteFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(v, "HOSTWATCH_") })
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	var run hubRun
	var address string
	for lines := bufio.NewScanner(stderr); lines.Scan(); {
		log.WriteString(lines.Text() + "\n")
		if m := regexp.MustCompile(`msg=listening address=(\S+)`).FindStringSubmatch(lines.Text()); m != nil {
			address = m[1]
		}
		if !strings.Contains(lines.Text(), "msg=ready") {
			continue
		}
		run.ready = true
		res, err := http.Get("http://" + address + "/healthz")
		if err != nil {
			t.Fatalf("%v\n%s", err, log.String())
		}
		res.Body.Close()
		if res.StatusCode != 200 {
			t.Fatalf("healthz %d\n%s", res.StatusCode, log.String())
		}
		if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
	}
	cmd.Wait()
	run.log, run.code = log.String(), cmd.ProcessState.ExitCode()
	return run
}

func keyFile(t *testing.T, config string) []byte {
	t.Helper()
	path := filepath.Join(config, "master.key")
	info, err := os.Stat(path)
	if err != nil || info.Mode() != 0o600 || info.Size() != 32 {
		t.Fatalf("%v %v", info, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func inDatabase(t *testing.T, data string, fn func(*sqlitex.Tx) error) {
	t.Helper()
	db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: data})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Hostwatch.Writer.Do(t.Context(), fn); err != nil {
		t.Fatal(err)
	}
}

func TestFR_SETUP_01_F3_01_RealHubCreatesTheKeyAndStartsWithoutIt(t *testing.T) {
	bin := buildHW(t)
	root := t.TempDir()
	config, data := filepath.Join(root, "etc"), filepath.Join(root, "data")
	started := func() hubRun {
		t.Helper()
		run := runHW(t, bin, config, data)
		if !run.ready || run.code != 0 {
			t.Fatalf("ready %v exit %d\n%s", run.ready, run.code, run.log)
		}
		return run
	}

	first := started()
	key := keyFile(t, config)
	second := started()
	if !bytes.Equal(key, keyFile(t, config)) {
		t.Fatal("second start changed the key")
	}
	if strings.Contains(first.log+second.log, "level=WARN") {
		t.Fatalf("warned:\n%s%s", first.log, second.log)
	}

	old, _, err := secrets.Load(config, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	inDatabase(t, data, func(tx *sqlitex.Tx) error {
		_, err := tx.Exec("UPDATE backup_settings SET s3_secret_enc = ?, s3_key_id = ?", old.Seal(secrets.S3Secret(), []byte("TESTS3SECRET")), old.ID())
		return err
	})
	if err := os.Rename(filepath.Join(config, "master.key"), filepath.Join(root, "master.key.lost")); err != nil {
		t.Fatal(err)
	}

	without := started()
	if bytes.Equal(key, keyFile(t, config)) {
		t.Fatal("no new key")
	}
	for _, want := range []string{"level=WARN", "the master key changed", "previous_key_id=" + old.ID(), "key_state=missing"} {
		if !strings.Contains(without.log, want) {
			t.Fatalf("log lacks %q:\n%s", want, without.log)
		}
	}
	var flags string
	inDatabase(t, data, func(tx *sqlitex.Tx) error {
		return tx.QueryRow("SELECT key_state || s3_needs_reentry FROM secret_meta, backup_settings").Scan(&flags)
	})
	if flags != "missing1" {
		t.Fatalf("state %q", flags)
	}
}

func TestFR_SETUP_01_F3_10_RealHubRefusesAKeyInTheDataFolder(t *testing.T) {
	bin := buildHW(t)
	for name, config := range map[string]func(data string) string{
		"config folder is the data folder": func(data string) string { return data },
		"config folder below the data":     func(data string) string { return filepath.Join(data, "etc") },
	} {
		t.Run(name, func(t *testing.T) {
			data := t.TempDir()
			run := runHW(t, bin, config(data), data)
			if run.ready || run.code != 78 || !strings.Contains(run.log, "is inside "+data) || !strings.Contains(run.log, "use a config folder outside it") {
				t.Fatalf("ready %v exit %d\n%s", run.ready, run.code, run.log)
			}
			if _, err := os.Stat(filepath.Join(config(data), "master.key")); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("a key was created: %v", err)
			}
		})
	}
}
