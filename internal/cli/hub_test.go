package cli

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/web"
)

const childArgs = "HW_TEST_CHILD_ARGS"

func TestMain(m *testing.M) {
	mountSmallDisk()
	if args := os.Getenv(childArgs); args != "" {
		os.Exit(Run(strings.Split(args, "\n"), os.Stdout, os.Stderr))
	}
	os.Exit(m.Run())
}

func hubArgs(config, data string, extra ...string) []string {
	return append([]string{"hub", "--config-dir", config, "--data-dir", data, "--listen", "127.0.0.1:0"}, extra...)
}

func TestFR_HUB_12_H1_01_FR_HUB_11_HubServesTheUIAndExitsZeroOnSIGTERM(t *testing.T) {
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), childArgs+"="+strings.Join(hubArgs(t.TempDir(), t.TempDir(), "--log-format", "json"), "\n"))
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	var log bytes.Buffer
	lines := bufio.NewScanner(io.TeeReader(stderr, &log))
	var address string
	for lines.Scan() {
		if m := regexp.MustCompile(`"address":"([^"]+)"`).FindStringSubmatch(lines.Text()); m != nil {
			address = m[1]
		}
		if strings.Contains(lines.Text(), `"msg":"ready"`) {
			break
		}
	}
	res, err := http.Get("http://" + address + "/healthz")
	if err != nil {
		t.Fatalf("%v\n%s", err, log.String())
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || string(body) != `{"status":"ok"}` {
		t.Fatalf("healthz %d %s", res.StatusCode, body)
	}
	index, err := fs.ReadFile(web.FS, "index.html")
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string][]byte{"/": index, "/js/app.js": web.AppJS()} {
		res, err := http.Get("http://" + address + path)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != 200 || !bytes.Equal(body, want) || !strings.Contains(res.Header.Get("Content-Security-Policy"), "script-src 'self'") {
			t.Errorf("%s: %d, %d bytes, want %d", path, res.StatusCode, len(body), len(want))
		}
	}
	begin := time.Now()
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	for lines.Scan() {
	}
	if err := cmd.Wait(); err != nil || time.Since(begin) > 15*time.Second {
		t.Fatalf("exit after %v: %v\n%s", time.Since(begin), err, log.String())
	}
}

func TestFR_HUB_01_H1_12_StartFailuresAreClear(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	locked := t.TempDir()
	db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: locked})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	toml := func(body string) string {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "hub.toml"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	readonly := t.TempDir()
	if err := os.Chmod(readonly, 0o500); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		args []string
		code int
		want []string
	}{
		"port in use":   {hubArgs(t.TempDir(), t.TempDir(), "--listen", taken.Addr().String()), 1, []string{taken.Addr().String(), "address already in use"}},
		"lock held":     {hubArgs(t.TempDir(), locked), 1, []string{"hub.lock", "stop the hub first"}},
		"bad toml":      {hubArgs(toml("listen = ["), t.TempDir()), 78, []string{"hub.toml"}},
		"unknown key":   {hubArgs(toml("lisen = \"x\""), t.TempDir()), 78, []string{"hub.toml", "lisen"}},
		"bad value":     {hubArgs(t.TempDir(), t.TempDir(), "--db-readers", "0"), 78, []string{"db_readers"}},
		"cannot write":  {hubArgs(t.TempDir(), filepath.Join(readonly, "data")), 74, []string{"permission denied"}},
		"unknown flag":  {hubArgs(t.TempDir(), t.TempDir(), "--nope"), 2, []string{"unknown flag"}},
		"stray argment": {hubArgs(t.TempDir(), t.TempDir(), "extra"), 2, []string{"unexpected argument"}},
	} {
		if name == "cannot write" && os.Geteuid() == 0 {
			continue
		}
		var out, errb bytes.Buffer
		code := Run(c.args, &out, &errb)
		if code != c.code || strings.Contains(errb.String(), "goroutine ") {
			t.Errorf("%s: exit %d, want %d: %s", name, code, c.code, errb.String())
		}
		for _, want := range c.want {
			if !strings.Contains(errb.String(), want) {
				t.Errorf("%s: message %q does not mention %q", name, errb.String(), want)
			}
		}
	}
}

func TestFR_HUB_01_HubHelpListsEveryOption(t *testing.T) {
	var out, errb bytes.Buffer
	if code := Run([]string{"hub", "--help"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d %s", code, errb.String())
	}
	for _, flag := range []string{"--listen", "--config-dir", "--data-dir", "--public-url", "--trusted-proxies", "--log-level", "--log-format", "--check-concurrency", "--db-readers", "--reset-metrics", `"127.0.0.1:8080"`} {
		if !strings.Contains(out.String(), flag) {
			t.Errorf("help misses %s:\n%s", flag, out.String())
		}
	}
}

func TestH1_12_ExitCodeTellsDiskFailuresFromNetworkOnes(t *testing.T) {
	bind := func(errno syscall.Errno) error {
		return &net.OpError{Op: "listen", Net: "tcp", Err: os.NewSyscallError("bind", errno)}
	}
	disk := func(errno syscall.Errno) error {
		return fmt.Errorf("hostwatch.db: %w", &fs.PathError{Op: "open", Path: "x", Err: errno})
	}
	for err, want := range map[error]int{
		bind(syscall.EACCES):     1,
		bind(syscall.EADDRINUSE): 1,
		disk(syscall.EACCES):     74,
		disk(syscall.ENOSPC):     74,
		disk(syscall.EROFS):      74,
		disk(syscall.ENOENT):     1,
		errors.New("locked"):     1,
	} {
		if got := exitCode(err); got != want {
			t.Errorf("%v: exit %d, want %d", err, got, want)
		}
	}
}
