package cli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/secrets"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const childTmpfs = "HW_TEST_CHILD_TMPFS"

func mountSmallDisk() {
	spec := os.Getenv(childTmpfs)
	if spec == "" {
		return
	}
	size, rest, _ := strings.Cut(spec, ":")
	dir, state, _ := strings.Cut(rest, ":")
	if err := syscall.Mount("none", dir, "tmpfs", 0, "size="+size); err != nil {
		os.Exit(125)
	}
	if state == "used" {
		db, err := sqlitex.Open(context.Background(), sqlitex.Options{Dir: filepath.Join(dir, "data")})
		if err != nil {
			os.Exit(125)
		}
		db.Close()
		filler, err := os.Create(filepath.Join(dir, "filler"))
		if err != nil {
			os.Exit(125)
		}
		for block := make([]byte, 1024); ; {
			if _, err := filler.Write(block); err != nil {
				break
			}
		}
		filler.Close()
	}
}

func onSmallDisk(t *testing.T, size, state string) (int, string) {
	t.Helper()
	disk := t.TempDir()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), childTmpfs+"="+size+":"+disk+":"+state,
		childArgs+"="+strings.Join(hubArgs(t.TempDir(), filepath.Join(disk, "data")), "\n"))
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags:  syscall.CLONE_NEWUSER | syscall.CLONE_NEWNS,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}},
		Pdeathsig:   syscall.SIGKILL,
	}
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := cmd.Start(); err != nil {
		t.Skipf("no user namespace here: %v", err)
	}
	timeout := time.AfterFunc(20*time.Second, func() { cmd.Process.Kill() })
	defer timeout.Stop()
	cmd.Wait()
	if cmd.ProcessState.ExitCode() == 125 {
		t.Skip("cannot mount a tmpfs here")
	}
	return cmd.ProcessState.ExitCode(), output.String()
}

func TestFR_HUB_12_H6_01_AStartOnAFullDiskExitsWith74AndSaysSo(t *testing.T) {
	for name, disk := range map[string]struct{ size, state string }{
		"empty data folder": {"256k", "fresh"},
		"databases exist":   {"4m", "used"},
	} {
		t.Run(name, func(t *testing.T) {
			code, output := onSmallDisk(t, disk.size, disk.state)
			if code != 74 || !strings.Contains(output, "no space left on device") || !strings.Contains(output, ".db") {
				t.Fatalf("exit %d:\n%s", code, output)
			}
		})
	}
}

func recoveryKey(t *testing.T) string {
	t.Helper()
	key, err := secrets.Create(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return key.Recovery()
}

func files(t *testing.T, root string) (found []string) {
	t.Helper()
	filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && (strings.HasSuffix(path, ".tmp") || strings.HasSuffix(path, "-journal")) {
			found = append(found, path)
		}
		return nil
	})
	return found
}

func TestFR_HUB_12_H6_01_EveryFailingStartStageLeavesNothingBehind(t *testing.T) {
	key := recoveryKey(t)
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	type dirs struct{ config, data string }
	write := func(t *testing.T, path string, mode os.FileMode, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		name    string
		prepare func(t *testing.T, d *dirs) (extra []string)
		code    int
		want    []string
		never   []string
	}{
		{"configuration", func(t *testing.T, d *dirs) []string { return []string{"--db-readers", "0"} }, 78, []string{"db_readers"}, nil},
		{"listen", func(t *testing.T, d *dirs) []string { return []string{"--listen", taken.Addr().String()} }, 1, []string{"address already in use"}, nil},
		{"lock on the data folder", func(t *testing.T, d *dirs) []string {
			db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: d.data})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { db.Close() })
			return nil
		}, 1, []string{"stop the hub first"}, nil},
		{"damaged database", func(t *testing.T, d *dirs) []string {
			write(t, filepath.Join(d.data, "hostwatch.db"), 0o600, strings.Repeat("not a database ", 100))
			return nil
		}, 1, []string{"hostwatch.db"}, nil},
		{"damaged metrics database", func(t *testing.T, d *dirs) []string {
			write(t, filepath.Join(d.data, "metrics.db"), 0o600, strings.Repeat("not a database ", 100))
			return nil
		}, 1, []string{"metrics.db"}, nil},
		{"empty key variable", func(t *testing.T, d *dirs) []string {
			t.Setenv("HOSTWATCH_MASTER_KEY", "")
			return nil
		}, 78, []string{"HOSTWATCH_MASTER_KEY is set but empty"}, nil},
		{"two key variables", func(t *testing.T, d *dirs) []string {
			t.Setenv("HOSTWATCH_MASTER_KEY", key)
			t.Setenv("HOSTWATCH_MASTER_KEY_FILE", "/run/secrets/key")
			return nil
		}, 78, []string{"not both"}, []string{key}},
		{"bad key variable", func(t *testing.T, d *dirs) []string {
			t.Setenv("HOSTWATCH_MASTER_KEY", "not-a-key")
			return nil
		}, 78, []string{"HOSTWATCH_MASTER_KEY"}, []string{"not-a-key"}},
		{"relative key file", func(t *testing.T, d *dirs) []string {
			t.Setenv("HOSTWATCH_MASTER_KEY_FILE", "key")
			return nil
		}, 78, []string{"absolute"}, nil},
		{"missing key file", func(t *testing.T, d *dirs) []string {
			t.Setenv("HOSTWATCH_MASTER_KEY_FILE", filepath.Join(d.config, "nowhere"))
			return nil
		}, 78, []string{"HOSTWATCH_MASTER_KEY_FILE", "nowhere"}, nil},
		{"damaged key", func(t *testing.T, d *dirs) []string {
			write(t, filepath.Join(d.config, "master.key"), 0o600, "short")
			return nil
		}, 78, []string{"master.key"}, nil},
		{"key open to others", func(t *testing.T, d *dirs) []string {
			write(t, filepath.Join(d.config, "master.key"), 0o644, key)
			return nil
		}, 78, []string{"chmod 600"}, []string{key}},
		{"config folder is the data folder", func(t *testing.T, d *dirs) []string {
			t.Setenv("HOSTWATCH_MASTER_KEY", key)
			d.config = d.data
			return nil
		}, 78, []string{"config folder", "inside"}, []string{"move the key", key}},
		{"read-only config folder without a key", func(t *testing.T, d *dirs) []string {
			if os.Geteuid() == 0 && !unprivilegedModes(t) {
				t.Skip("modes do not stop root")
			}
			if err := os.Chmod(d.config, 0o500); err != nil {
				t.Fatal(err)
			}
			return nil
		}, 74, []string{"no master key in", "master.key"}, nil},
		{"data folder cannot be made", func(t *testing.T, d *dirs) []string {
			write(t, d.data+".file", 0o600, "")
			d.data = filepath.Join(d.data+".file", "data")
			return nil
		}, 1, []string{"not a directory"}, nil},
	}
	start := func(t *testing.T, args []string) (int, string) {
		var out, errb bytes.Buffer
		code := Run(args, &out, &errb)
		return code, errb.String()
	}
	if code, output := start(t, hubArgs(t.TempDir(), t.TempDir(), "--db-readers", "0")); code != 78 {
		t.Fatal(code, output)
	}
	start(t, hubArgs(t.TempDir(), t.TempDir(), "--listen", taken.Addr().String()))
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			d := dirs{filepath.Join(root, "config"), filepath.Join(root, "data")}
			for _, dir := range []string{d.config, d.data} {
				if err := os.Mkdir(dir, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			extra := c.prepare(t, &d)
			t.Cleanup(func() { os.Chmod(d.config, 0o700) })
			before := runtime.NumGoroutine()
			code, output := start(t, hubArgs(d.config, d.data, extra...))
			if code != c.code || strings.Contains(output, "goroutine ") {
				t.Errorf("exit %d, want %d:\n%s", code, c.code, output)
			}
			for _, want := range c.want {
				if !strings.Contains(output, want) {
					t.Errorf("the message does not mention %q:\n%s", want, output)
				}
			}
			for _, never := range c.never {
				if strings.Contains(output, never) {
					t.Errorf("the message holds %q:\n%s", never, output)
				}
			}
			for end := time.Now().Add(5 * time.Second); runtime.NumGoroutine() > before; time.Sleep(10 * time.Millisecond) {
				if time.Now().After(end) {
					stacks := make([]byte, 1<<20)
					t.Fatalf("%d goroutines, %d before:\n%s", runtime.NumGoroutine(), before, stacks[:runtime.Stack(stacks, true)])
				}
			}
			if left := files(t, root); left != nil {
				t.Errorf("left behind: %v", left)
			}
		})
	}
}

func unprivilegedModes(t *testing.T) bool {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o700)
	return errors.Is(os.WriteFile(filepath.Join(dir, "x"), nil, 0o600), fs.ErrPermission)
}

func TestFR_HUB_12_H6_02_SIGTERMWhileAnotherProcessHoldsTheKeyLockStopsTheHub(t *testing.T) {
	config, data := t.TempDir(), t.TempDir()
	held, err := os.Open(config)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), childArgs+"="+strings.Join(hubArgs(config, data), "\n"))
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	stuck := time.AfterFunc(20*time.Second, func() { cmd.Process.Kill() })
	defer stuck.Stop()
	var log strings.Builder
	lines := bufio.NewScanner(stderr)
	for lines.Scan() {
		log.WriteString(lines.Text() + "\n")
		if strings.Contains(lines.Text(), "level=WARN") && strings.Contains(lines.Text(), "lock") && strings.Contains(lines.Text(), config) {
			break
		}
	}
	begin := time.Now()
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	for lines.Scan() {
	}
	if err := cmd.Wait(); err != nil || time.Since(begin) > 5*time.Second || !strings.Contains(log.String(), "lock") {
		t.Fatalf("exit after %v: %v\n%s", time.Since(begin), err, log.String())
	}
	if _, err := os.Lstat(filepath.Join(config, "master.key")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a key was made while the folder was locked: %v", err)
	}
}

func TestFR_AGENT_02_H6_07_ASecondInterruptEndsAnEnrollmentTheHubNeverAnswers(t *testing.T) {
	asked, release := make(chan struct{}), make(chan struct{})
	hub := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		close(asked)
		<-release
	}))
	defer hub.Close()
	defer close(release)
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), childArgs+"="+strings.Join([]string{"agent", "enroll", "--hub", hub.URL, "--token", "hwe_TESTTESTTEST",
		"--allow-insecure-http", "--creds-file", filepath.Join(t.TempDir(), "credentials.json")}, "\n"))
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() {
		cmd.Wait()
		close(ended)
	}()
	defer cmd.Process.Kill()
	<-asked
	for i, wait := range []time.Duration{500 * time.Millisecond, 10 * time.Second} {
		cmd.Process.Signal(os.Interrupt)
		select {
		case <-ended:
			if i == 0 {
				t.Fatal("the first interrupt cut the enrollment off")
			}
		case <-time.After(wait):
			if i == 1 {
				t.Fatal("still running after the second interrupt")
			}
		}
	}
}
