package deploy

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/agent/creds"
)

var shells = [][]string{{"dash"}, {"busybox", "sh"}, {"bash", "--posix"}}

var machine = map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]

const mounts = `set -e
mount --bind "$HWT/bin" /usr/local/bin
mount --bind "$HWT/units" /etc/systemd/system
mount --bind "$HWT/lib" /var/lib
mount --bind "$HWT/run" /run
mount --bind "$HWT/passwd" /etc/passwd
mount --bind "$HWT/group" /etc/group
[ ! -d "$HWT/sbin" ] || mount --bind "$HWT/sbin" /usr/sbin
PATH=$SANDBOX_PATH
"$@"
`

var stubs = map[string]string{
	"systemctl": `echo "systemctl $*" >>"$HWT/calls"
case " ${FAKE_SYSTEMCTL_FAIL-} " in *" $1 "*) echo "stub: systemctl $1 failed" >&2; exit 1 ;; esac
case $1 in
enable) : >"$HWT/enabled" ;;
disable) rm -f "$HWT/enabled" "$HWT/active" ;;
stop) rm -f "$HWT/active" ;;
restart)
	: >"$HWT/active"
	[ -z "${REAL_AGENT-}" ] || /usr/local/bin/hw agent run </dev/null >>"$HWT/agent.log" 2>&1 9>&- &
	;;
is-active) [ -f "$HWT/active" ] && [ -z "${FAKE_CRASH-}" ] ;;
esac
`,
	"useradd": `echo "useradd $*" >>"$HWT/calls"
for name; do :; done
case " $* " in *" --user-group "*) echo "$name:x:0:" >>/etc/group ;; esac
echo "$name:x:0:0::/nonexistent:/usr/sbin/nologin" >>/etc/passwd
`,
	"userdel": `echo "userdel $*" >>"$HWT/calls"
for file in passwd group; do
	grep -v "^$1:" /etc/$file >"$HWT/edit" || :
	cat "$HWT/edit" >/etc/$file
done
`,
	"groupdel": `echo "groupdel $*" >>"$HWT/calls"
grep -v "^$1:" /etc/group >"$HWT/edit" || :
cat "$HWT/edit" >/etc/group
`,
	"runuser": `echo "runuser $*" >>"$HWT/calls"
shift 3
exec "$@"
`,
	"sleep": ``,
	"uname": `case $1 in
-s) echo "${FAKE_SYSTEM:-Linux}" ;;
-m) echo "${FAKE_MACHINE:-` + machine + `}" ;;
esac
`,
}

func fakeBinary(version string) []byte {
	return []byte(`#!/bin/sh
PATH=/usr/bin:/bin
case $2 in
enroll)
	for n in HW_TOKEN HW_HUB_URL HW_GROUP HW_NAME HW_PROVIDER HW_REGION HW_ALLOW_INSECURE_HTTP; do
		eval "printf '%s=%s\\0' $n \"\$$n\""
	done >"$HWT/enroll.env"
	printf '%s ' "$@" >"$HWT/enroll.args"
	if [ "${FAKE_ENROLL_EXIT:-0}" -ne 0 ]; then
		echo "hw agent: Token not recognised. Create a new one in Add host." >&2
		exit "$FAKE_ENROLL_EXIT"
	fi
	echo enroll >>"$HWT/enrolls"
	echo "host $(wc -l <"$HWT/enrolls")" >/var/lib/hostwatch-agent/credentials.json
	;;
status)
	printf '%s ' "$@" >"$HWT/status.args"
	echo "state: ${FAKE_STATE:-online}"
	echo "hub: ${FAKE_HUB-}"
	echo 'name: "app-jkt-03"'
	exit "${FAKE_STATUS_EXIT:-0}"
	;;
version) echo "hw agent ` + version + ` commit=TEST protocol_version=1" ;;
esac
`)
}

const shim = `#!/bin/sh
PATH=$SHIM_REAL_PATH
name=${0##*/}
env | grep -q hwe_TESTSECRET && echo "$name" >>"$HWT/leaked"
exec 8>>"$HWT/lock"
flock 8
echo "$name $*" >>"$HWT/steps"
step=$(wc -l <"$HWT/steps")
exec 8>&-
if [ "$step" -eq "${KILL_AT:-0}" ]; then
	case $KILL_MODE in
	after) "$name" "$@" ;;
	partial)
		case $name in
		cp) head -c 7 "$1" >"$2" ;;
		cat) head -c 7 ;;
		esac
		;;
	esac
	kill -9 0
fi
exec "$name" "$@"
`

var shimmed = []string{"cat", "chmod", "chown", "cp", "curl", "find", "flock", "getent", "grep", "id", "mkdir", "mktemp", "mv", "rm",
	"rmdir", "runuser", "sed", "sha256sum", "sleep", "sync", "systemctl", "tar", "uname", "useradd", "userdel", "groupdel"}

func sandboxes(t *testing.T) {
	t.Helper()
	t.Parallel()
	if out, err := exec.Command("unshare", "-rm", "true").CombinedOutput(); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("unshare -rm: %v %s", err, out)
		}
		t.Skipf("no user namespaces: %v %s", err, out)
	}
}

func parallel[T any](t *testing.T, values []T, test func(t *testing.T, i int, value T)) {
	for i, value := range values {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			t.Parallel()
			test(t, i, value)
		})
	}
}

func fullRun() bool { return os.Getenv("HW_FULL_INSTALL_TESTS") != "" }

func eachShell(t *testing.T, test func(t *testing.T, shell []string)) {
	sandboxes(t)
	run := shells[:1]
	if fullRun() {
		run = shells
	}
	for _, shell := range run {
		t.Run(strings.Join(shell, " "), func(t *testing.T) {
			if _, err := exec.LookPath(shell[0]); err != nil {
				if os.Getenv("CI") != "" {
					t.Fatal(err)
				}
				t.Skip(err)
			}
			t.Parallel()
			test(t, shell)
		})
	}
}

type box struct {
	t      *testing.T
	shell  []string
	root   string
	script string
	env    map[string]string
	prefix []string
}

func newBox(t *testing.T, shell []string, h *fakeHub) *box {
	t.Helper()
	b := &box{t: t, shell: shell, root: t.TempDir(), script: installScript, prefix: []string{"unshare", "-rm"}}
	for _, dir := range []string{"bin", "units", "lib", "run/systemd/system", "stubs", "shims", "tmp"} {
		if err := os.MkdirAll(b.path(dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{"passwd", "group"} {
		data, err := os.ReadFile("/etc/" + file)
		if err != nil {
			t.Fatal(err)
		}
		write(t, b.path(file), data, 0o644)
	}
	for name, body := range stubs {
		write(t, b.path("stubs", name), []byte("#!/bin/sh\nPATH=/usr/bin:/bin\n"+body), 0o755)
	}
	for _, name := range shimmed {
		write(t, b.path("shims", name), []byte(shim), 0o755)
	}
	real := b.path("stubs") + ":" + os.Getenv("PATH") + ":/usr/sbin:/sbin"
	b.env = map[string]string{
		"HWT": b.root, "PATH": os.Getenv("PATH") + ":/usr/sbin:/sbin", "TMPDIR": b.path("tmp"), "SHIM_REAL_PATH": real,
		"SANDBOX_PATH": b.path("shims") + ":" + real,
	}
	if h != nil {
		write(t, b.path("ca.pem"), h.ca(), 0o644)
		b.env["CURL_CA_BUNDLE"], b.env["SSL_CERT_FILE"] = b.path("ca.pem"), b.path("ca.pem")
	}
	return b
}

func (b *box) path(parts ...string) string {
	return filepath.Join(append([]string{b.root}, parts...)...)
}

type result struct {
	code           int
	stdout, stderr string
	killed         bool
}

func (b *box) run(args ...string) result {
	b.t.Helper()
	argv := append(slices.Clone(b.prefix), "/bin/sh", "-c", mounts, "mounts")
	argv = append(append(append(argv, b.shell...), "-s", "--"), args...)
	ctx, cancel := context.WithTimeout(b.t.Context(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir, cmd.Stdin = b.root, strings.NewReader(b.script)
	for k, v := range b.env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr, cmd.WaitDelay = &stdout, &stderr, 5*time.Second
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		b.t.Fatalf("%v: %s", err, stderr.String())
	}
	status := cmd.ProcessState.Sys().(syscall.WaitStatus)
	return result{cmd.ProcessState.ExitCode(), stdout.String(), stderr.String(), status.Signaled()}
}

func (b *box) ok(args ...string) result {
	b.t.Helper()
	r := b.run(args...)
	if r.code != 0 {
		b.t.Fatalf("%q: exit %d\n%s%s", args, r.code, r.stdout, r.stderr)
	}
	return r
}

func (b *box) read(parts ...string) string {
	b.t.Helper()
	data, err := os.ReadFile(b.path(parts...))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		b.t.Fatal(err)
	}
	return string(data)
}

func (b *box) exists(parts ...string) bool {
	_, err := os.Lstat(b.path(parts...))
	return err == nil
}

func (b *box) snapshot() map[string]string {
	b.t.Helper()
	files := map[string]string{}
	for _, dir := range []string{"bin", "units", "lib", "passwd", "group"} {
		err := filepath.WalkDir(b.path(dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || path == b.path(dir) && d.IsDir() {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			data := []byte{}
			if !d.IsDir() {
				data, err = os.ReadFile(path)
			}
			files[strings.TrimPrefix(path, b.root)] = fmt.Sprintf("%s %s", info.Mode(), data)
			return err
		})
		if err != nil {
			b.t.Fatal(err)
		}
	}
	return files
}

func (b *box) installed(h *fakeHub, version string) *box {
	b.t.Helper()
	b.env["HW_DOWNLOAD_BASE"] = h.release(b.t, version, fakeBinary(version))
	b.ok("--token", "hwe_TESTSECRET", "--hub", h.URL, "--version", version)
	return b
}

func TestAC_AGENT_30_SecondRunKeepsTheHost(t *testing.T) {
	eachShell(t, func(t *testing.T, shell []string) {
		h := newHub(t)
		b := newBox(t, shell, h)
		b.env["HW_DOWNLOAD_BASE"] = h.release(t, "0.1.0", fakeBinary("0.1.0"))
		first := b.ok("--token", "hwe_TESTSECRET", "--hub", h.URL, "--version", "0.1.0")
		if !strings.Contains(first.stdout, "Host app-jkt-03 is reporting. Open the hub to see it.") {
			t.Fatalf("stdout %q stderr %q", first.stdout, first.stderr)
		}
		creds := b.read("lib/hostwatch-agent/credentials.json")

		b.env["HW_DOWNLOAD_BASE"] = h.release(t, "0.2.0", fakeBinary("0.2.0")) + "/"
		b.ok("--version", "0.2.0")

		if got := b.read("lib/hostwatch-agent/credentials.json"); got != creds || b.read("enrolls") != "enroll\n" {
			t.Fatalf("credentials %q, want %q, enrolls %q", got, creds, b.read("enrolls"))
		}
		if b.read("bin/hw") != string(fakeBinary("0.2.0")) || !b.exists("active") || !b.exists("enabled") {
			t.Fatalf("binary not replaced or service not running: %s", b.read("calls"))
		}
		if got := b.read("units/hostwatch-agent.service"); got != scriptUnit(t) {
			t.Fatalf("installed unit differs from the one in install.sh:\n%s", got)
		}
		for name, mode := range map[string]fs.FileMode{"bin/hw": 0o755, "units/hostwatch-agent.service": 0o644, "lib/hostwatch-agent": 0o700} {
			info, err := os.Stat(b.path(name))
			if err != nil || info.Mode().Perm() != mode {
				t.Fatalf("%s: %v %v, want %o", name, info.Mode(), err, mode)
			}
		}
		if !strings.Contains(b.read("calls"), "useradd --system --no-create-home --home-dir /nonexistent --shell /usr/sbin/nologin --user-group hostwatch-agent\n") {
			t.Fatalf("calls %s", b.read("calls"))
		}
		if left, err := os.ReadDir(b.path("tmp")); err != nil || len(left) != 0 {
			t.Fatalf("temporary files left: %v %v", left, err)
		}
		if left, err := os.ReadDir(b.path("bin")); err != nil || len(left) != 1 {
			t.Fatalf("files in /usr/local/bin: %v %v", left, err)
		}
	})
}

func scriptUnit(t *testing.T) string {
	t.Helper()
	_, rest, found := strings.Cut(installScript, "\nput \"$UNIT\" <<'EOF'\n")
	unit, _, closed := strings.Cut(rest, "\nEOF\n")
	if !found || !closed {
		t.Fatal("install.sh no longer writes the unit from a here-document")
	}
	return unit + "\n"
}

func TestAC_AGENT_34_UnitRunsUnprivileged(t *testing.T) {
	unit := scriptUnit(t)
	for _, line := range []string{"User=hostwatch-agent", "Group=hostwatch-agent", "NoNewPrivileges=true", "CapabilityBoundingSet=",
		"ProtectHome=read-only", "TimeoutStopSec=10", "ExecStart=/usr/local/bin/hw agent run"} {
		if !slices.Contains(strings.Split(unit, "\n"), line) {
			t.Errorf("unit misses %q", line)
		}
	}
}

func TestFR_AGENT_11_TokenIsRefusedOnlyWhileTheServiceRuns(t *testing.T) {
	eachShell(t, func(t *testing.T, shell []string) {
		h := newHub(t)
		b := newBox(t, shell, h).installed(h, "0.1.0")
		before := b.snapshot()
		r := b.run("--token", "hwe_TESTSECRET2", "--version", "0.1.0")
		if r.code != 2 || !strings.Contains(r.stderr, "agent enroll --hub URL --token TOKEN --force") || !maps.Equal(before, b.snapshot()) {
			t.Fatalf("exit %d %q", r.code, r.stderr)
		}
		b.env["HW_TOKEN"] = "hwe_TESTSECRET2"
		if r := b.run("--version", "0.1.0"); r.code != 2 {
			t.Fatalf("HW_TOKEN: exit %d %q", r.code, r.stderr)
		}
		if err := os.Remove(b.path("active")); err != nil {
			t.Fatal(err)
		}
		if r := b.ok("--version", "0.1.0"); !strings.Contains(r.stdout, "the token is not used") || b.read("enrolls") != "enroll\n" {
			t.Fatalf("stdout %q enrolls %q", r.stdout, b.read("enrolls"))
		}
	})
}

func TestFR_AGENT_11_IntervalAndInsecureHTTPSurviveUpdates(t *testing.T) {
	eachShell(t, func(t *testing.T, shell []string) {
		h := newHub(t)
		b := newBox(t, shell, h)
		b.env["HW_DOWNLOAD_BASE"] = h.release(t, "0.1.0", fakeBinary("0.1.0"))
		b.ok("--token", "hwe_TESTSECRET", "--hub", "http://hub.lan", "--version", "0.1.0", "--interval", "30", "--allow-insecure-http")
		if !strings.Contains(b.read("enroll.env"), "HW_ALLOW_INSECURE_HTTP=1\x00") {
			t.Fatalf("enroll env %q", b.read("enroll.env"))
		}
		b.ok("--version", "0.1.0")
		for file, line := range map[string]string{"interval.conf": "HW_INTERVAL=30", "insecure-http.conf": "HW_ALLOW_INSECURE_HTTP=1"} {
			if got := b.read("units/hostwatch-agent.service.d", file); got != "[Service]\nEnvironment="+line+"\n" {
				t.Fatalf("%s: %q", file, got)
			}
		}
		b.ok("--version", "0.1.0", "--interval", "45")
		if got := b.read("units/hostwatch-agent.service.d/interval.conf"); !strings.Contains(got, "HW_INTERVAL=45") {
			t.Fatalf("interval %q", got)
		}
	})
}

func TestFR_AGENT_11_BinaryThatCannotRunIsNotInstalled(t *testing.T) {
	eachShell(t, func(t *testing.T, shell []string) {
		h := newHub(t)
		installed := newBox(t, shell, h).installed(h, "0.1.0")
		fresh := newBox(t, shell, h)
		broken := h.release(t, "0.2.0", []byte("#!/nonexistent\n"))
		for _, b := range []*box{fresh, installed} {
			b.env["HW_DOWNLOAD_BASE"] = broken
			before, calls := b.read("bin/hw"), len(b.read("calls"))
			args := []string{"--hub", h.URL, "--version", "0.2.0"}
			if b == fresh {
				args = append(args, "--token", "hwe_TESTSECRET")
			}
			r := b.run(args...)
			if r.code != 4 || !strings.Contains(r.stderr, "version 0.2.0 does not run on this host") {
				t.Errorf("exit %d %q", r.code, r.stderr)
			}
			if b.read("bin/hw") != before || strings.Contains(b.read("calls")[calls:], "systemctl") {
				t.Errorf("the working agent was touched: %q", b.read("calls")[calls:])
			}
		}
	})
}

func TestAC_AGENT_31_ArchiveMemberThatIsNotAFile(t *testing.T) {
	members := map[string]tar.Header{
		"symlink": {Name: "hw", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd", Mode: 0o777},
		"folder":  {Name: "hw/", Typeflag: tar.TypeDir, Mode: 0o755},
	}
	eachShell(t, func(t *testing.T, shell []string) {
		h := newHub(t)
		for name, member := range members {
			b := newBox(t, shell, h)
			b.env["HW_DOWNLOAD_BASE"] = h.archive(t, "0.1.0", member, nil)
			before := b.snapshot()
			r := b.run("--token", "hwe_TESTSECRET", "--hub", h.URL, "--version", "0.1.0")
			if r.code != 4 || !strings.Contains(r.stderr, "no usable hw binary") || !maps.Equal(before, b.snapshot()) {
				t.Errorf("%s: exit %d %q %v", name, r.code, r.stderr, b.snapshot())
			}
			if left, err := os.ReadDir(b.path("tmp")); err != nil || len(left) != 0 {
				t.Errorf("%s: temporary files left: %v %v", name, left, err)
			}
		}
	})
}

func TestFR_AGENT_11_OneRunAtATime(t *testing.T) {
	eachShell(t, func(t *testing.T, shell []string) {
		h := newHub(t)
		b := newBox(t, shell, h).installed(h, "0.1.0")
		lock, err := os.OpenFile(b.path("run/hostwatch-agent.lock"), os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close()
		if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
			t.Fatal(err)
		}
		write(t, b.path("bin/.hostwatch-agent.new"), []byte("owned by the other run"), 0o755)
		before, calls := b.snapshot(), b.read("calls")
		for _, args := range [][]string{{"--version", "0.1.0"}, {"--uninstall", "--purge"}} {
			r := b.run(args...)
			if r.code != 1 || !strings.Contains(r.stderr, "another run of this script") || !maps.Equal(before, b.snapshot()) || b.read("calls") != calls {
				t.Errorf("%q while locked: exit %d %q", args, r.code, r.stderr)
			}
		}
		if err := lock.Close(); err != nil {
			t.Fatal(err)
		}
		bases := []string{h.release(t, "0.2.0", fakeBinary("0.2.0")), h.release(t, "0.3.0", fakeBinary("0.3.0"))}
		for range 5 {
			var results [2]result
			var group sync.WaitGroup
			for i, version := range []string{"0.2.0", "0.3.0"} {
				other := *b
				other.env = maps.Clone(b.env)
				other.env["HW_DOWNLOAD_BASE"] = bases[i]
				group.Go(func() { results[i] = other.run("--version", version) })
			}
			group.Wait()
			done := 0
			for _, r := range results {
				switch {
				case r.code == 0:
					done++
				case r.code != 1 || !strings.Contains(r.stderr, "another run of this script"):
					t.Errorf("concurrent update: exit %d %q", r.code, r.stderr)
				}
			}
			if done == 0 {
				t.Error("concurrent updates: neither finished")
			}
		}
	})
}

func TestFR_AGENT_11_LockCannotBeHeldByOtherUsers(t *testing.T) {
	eachShell(t, func(t *testing.T, shell []string) {
		h := newHub(t)
		b := newBox(t, shell, h).installed(h, "0.1.0")
		info, err := os.Stat(b.path("run/hostwatch-agent.lock"))
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("lock file: %v %v, want 0600", info.Mode(), err)
		}
	})
}

func TestFR_AGENT_11_FilesReachTheDiskBeforeTheyReplaceOthers(t *testing.T) {
	sandboxes(t)
	h := newHub(t)
	steps := newBox(t, shells[0], h).installed(h, "0.1.0").read("steps")
	for _, move := range [][2]string{
		{"/usr/local/bin/.hostwatch-agent.new", "/usr/local/bin/hw"},
		{"/etc/systemd/system/hostwatch-agent.service.new", "/etc/systemd/system/hostwatch-agent.service"},
	} {
		synced := strings.Index(steps, "sync "+move[0]+"\n")
		if moved := strings.Index(steps, "mv -f "+move[0]+" "+move[1]+"\n"); synced < 0 || moved < synced {
			t.Errorf("%s: synced at %d, moved at %d", move[1], synced, moved)
		}
	}
}

func TestFR_AGENT_11_MachineWithoutNobody(t *testing.T) {
	eachShell(t, func(t *testing.T, shell []string) {
		h := newHub(t)
		b := newBox(t, shell, h).installed(h, "0.1.0")
		write(t, b.path("stubs/getent"), []byte("#!/bin/sh\n[ \"$2\" = nobody ] || exec /usr/bin/getent \"$@\"\nexit 2\n"), 0o755)
		before := b.snapshot()
		r := b.run("--version", "0.1.0")
		if r.code != 1 || !strings.Contains(r.stderr, "has no user nobody") || !maps.Equal(before, b.snapshot()) {
			t.Errorf("exit %d %q", r.code, r.stderr)
		}
	})
}

func TestFR_AGENT_11_PathWithoutSbin(t *testing.T) {
	eachShell(t, func(t *testing.T, shell []string) {
		h := newHub(t)
		b := newBox(t, shell, h)
		b.env["HW_DOWNLOAD_BASE"] = h.release(t, "0.1.0", fakeBinary("0.1.0"))
		if err := os.Mkdir(b.path("sbin"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(b.path("stubs/useradd"), b.path("sbin/useradd")); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(b.path("shims/useradd")); err != nil {
			t.Fatal(err)
		}
		var kept []string
		for _, dir := range filepath.SplitList(b.env["SANDBOX_PATH"]) {
			if !strings.HasSuffix(dir, "/sbin") {
				kept = append(kept, dir)
			}
		}
		b.env["SANDBOX_PATH"] = strings.Join(kept, ":")
		b.ok("--token", "hwe_TESTSECRET", "--hub", h.URL, "--version", "0.1.0")
	})
}

func TestAC_AGENT_31_BadDownloadChangesNothing(t *testing.T) {
	name := archiveName("0.2.0")
	html := content([]byte("<!doctype html><title>Sign in</title>"))
	cases := map[string]map[string]func(good http.HandlerFunc) http.HandlerFunc{
		"checksum mismatch": {"checksums.txt": func(http.HandlerFunc) http.HandlerFunc {
			return content([]byte(strings.Repeat("a", 64) + "  " + name + "\n"))
		}},
		"archive not listed": {"checksums.txt": func(http.HandlerFunc) http.HandlerFunc {
			return content([]byte(strings.Repeat("a", 64) + "  other.tar.gz\n"))
		}},
		"truncated with a length": {name: func(http.HandlerFunc) http.HandlerFunc {
			return func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Length", "100000")
				_, _ = w.Write([]byte("\x1f\x8b"))
			}
		}},
		"truncated without a length": {name: func(good http.HandlerFunc) http.HandlerFunc {
			return func(w http.ResponseWriter, r *http.Request) {
				full := httptest.NewRecorder()
				good(full, r)
				_, _ = w.Write(full.Body.Bytes()[:full.Body.Len()/2])
				w.(http.Flusher).Flush()
			}
		}},
		"archive 404":          {name: func(http.HandlerFunc) http.HandlerFunc { return http.NotFound }},
		"checksums 404":        {"checksums.txt": func(http.HandlerFunc) http.HandlerFunc { return http.NotFound }},
		"archive is a page":    {name: func(http.HandlerFunc) http.HandlerFunc { return html }},
		"checksums are a page": {"checksums.txt": func(http.HandlerFunc) http.HandlerFunc { return html }},
		"both are pages": {name: func(http.HandlerFunc) http.HandlerFunc { return html },
			"checksums.txt": func(http.HandlerFunc) http.HandlerFunc { return html }},
		"redirect to plain http": {name: func(http.HandlerFunc) http.HandlerFunc {
			return http.RedirectHandler("http://127.0.0.1:9/x", http.StatusFound).ServeHTTP
		}},
	}
	eachShell(t, func(t *testing.T, shell []string) {
		var plain atomic.Int32
		insecure := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { plain.Add(1) }))
		t.Cleanup(insecure.Close)
		h := newHub(t)
		installed := newBox(t, shell, h).installed(h, "0.1.0")
		fresh := newBox(t, shell, h)
		fails := func(label, base string) {
			for _, b := range []*box{fresh, installed} {
				b.env["HW_DOWNLOAD_BASE"] = base
				before, calls := b.snapshot(), b.read("calls")
				args := []string{"--hub", h.URL, "--version", "0.2.0"}
				if b == fresh {
					args = append(args, "--token", "hwe_TESTSECRET")
				}
				r := b.run(args...)
				if r.code != 4 || !strings.Contains(r.stderr, "0.2.0") || !strings.Contains(r.stderr, base) || !strings.Contains(r.stderr, "Nothing was changed") {
					t.Errorf("%s: exit %d %q", label, r.code, r.stderr)
				}
				after := strings.ReplaceAll(strings.TrimPrefix(b.read("calls"), calls), "runuser -u nobody -- /usr/local/bin/hw agent version\n", "")
				if !maps.Equal(before, b.snapshot()) || after != "" {
					t.Errorf("%s: something changed, calls %q", label, after)
				}
			}
		}
		for label, breaks := range cases {
			base := h.release(t, "0.2.0", fakeBinary("0.2.0"))
			h.mu.Lock()
			for file, broken := range breaks {
				h.files["/dl/0.2.0/"+file] = broken(h.files["/dl/0.2.0/"+file])
			}
			h.mu.Unlock()
			fails(label, base)
		}
		fails("plain http", insecure.URL+"/dl")
		for _, b := range []*box{fresh, installed} {
			delete(b.env, "CURL_CA_BUNDLE")
			delete(b.env, "SSL_CERT_FILE")
		}
		fails("untrusted certificate", h.release(t, "0.2.0", fakeBinary("0.2.0")))
		if plain.Load() != 0 {
			t.Errorf("%d requests sent over plain HTTP", plain.Load())
		}
	})
}

func TestFR_AGENT_11_ExitCodes(t *testing.T) {
	eachShell(t, func(t *testing.T, shell []string) {
		h := newHub(t)
		base := h.release(t, "0.1.0", fakeBinary("0.1.0"))
		install := []string{"--token", "hwe_TESTSECRET", "--hub", h.URL, "--version", "0.1.0"}
		for _, c := range []struct {
			label   string
			code    int
			message string
			setup   func(*box)
			args    []string
		}{
			{"success", 0, "is reporting", nil, install},
			{"help", 0, "Exit codes:", nil, []string{"--help"}},
			{"not root", 1, "sudo sh -s", func(b *box) {
				b.prefix = []string{"unshare", "--user", "--map-user=1000", "--map-group=1000", "--mount", "--keep-caps"}
			}, install},
			{"unexpected failure", 1, "stopped by the error above", func(b *box) {
				write(t, b.path("stubs/useradd"), []byte("#!/bin/sh\necho no useradd >&2\nexit 9\n"), 0o755)
			}, install},
			{"unknown option", 2, "unknown option --tokn, run with --help", nil, []string{"--tokn=hwe_TESTSECRET"}},
			{"stray argument", 2, "unexpected argument", nil, []string{"hwe_TESTSECRET"}},
			{"missing value", 2, "--token needs a value", nil, []string{"--token"}},
			{"missing token", 2, "--token is required", nil, []string{"--hub", h.URL, "--version", "0.1.0"}},
			{"missing hub", 2, "--hub is required", nil, []string{"--token", "x", "--version", "0.1.0"}},
			{"missing version", 2, "pass --version", nil, []string{"--token", "x", "--hub", h.URL}},
			{"bad interval", 2, "10 to 60", nil, append(slices.Clone(install), "--interval", "5")},
			{"purge alone", 2, "--uninstall", nil, []string{"--purge"}},
			{"32 bit", 3, "with Docker", func(b *box) {
				b.prefix = append(b.prefix, "setarch", "i686")
				if err := os.Remove(b.path("shims/uname")); err != nil {
					t.Fatal(err)
				}
				if err := os.Remove(b.path("stubs/uname")); err != nil {
					t.Fatal(err)
				}
			}, install},
			{"other system", 3, "Linux with systemd", func(b *box) { b.env["FAKE_SYSTEM"] = "Darwin" }, install},
			{"no systemd", 3, "with Docker", func(b *box) {
				if err := os.Remove(b.path("run/systemd/system")); err != nil {
					t.Fatal(err)
				}
			}, install},
			{"download", 4, "cannot download version 9.9.9", nil, []string{"--token", "x", "--hub", h.URL, "--version", "9.9.9"}},
			{"enrollment", 5, "Token not recognised", func(b *box) { b.env["FAKE_ENROLL_EXIT"] = "1" }, install},
			{"restart fails", 6, "journalctl -u hostwatch-agent", func(b *box) { b.env["FAKE_SYSTEMCTL_FAIL"] = "restart" }, install},
			{"enable fails", 6, "cannot enable", func(b *box) { b.env["FAKE_SYSTEMCTL_FAIL"] = "enable" }, install},
			{"crash loop", 6, "run this again with --version", func(b *box) { b.env["FAKE_CRASH"] = "1" }, install},
			{"credentials refused", 7, "agent enroll --hub URL --token TOKEN --force", func(b *box) {
				b.env["FAKE_STATUS_EXIT"], b.env["FAKE_STATE"] = "2", "unauthorized"
			}, install},
			{"no push", 7, "no push within 60 seconds", func(b *box) {
				b.env["FAKE_STATUS_EXIT"], b.env["FAKE_STATE"] = "1", "retrying"
			}, install},
		} {
			if c.label == "other system" && shell[0] == "busybox" || c.label == "not root" && os.Geteuid() == 0 {
				continue
			}
			if c.label == "32 bit" && runtime.GOARCH != "amd64" {
				t.Run(c.label, func(t *testing.T) { t.Skipf("setarch i686 runs only on x86, this machine is %s", runtime.GOARCH) })
				continue
			}
			b := newBox(t, shell, h)
			b.env["HW_DOWNLOAD_BASE"] = base
			if c.label == "download" {
				b.env["HW_DOWNLOAD_BASE"] = h.URL + "/none"
			}
			if c.setup != nil {
				c.setup(b)
			}
			r := b.run(c.args...)
			if r.code != c.code || !strings.Contains(r.stdout+r.stderr, c.message) {
				t.Errorf("%s: exit %d, want %d with %q\n%s%s", c.label, r.code, c.code, c.message, r.stdout, r.stderr)
			}
			if strings.Contains(r.stdout+r.stderr, "hwe_TESTSECRET") {
				t.Errorf("%s: the token is printed", c.label)
			}
			if c.code >= 1 && c.code <= 4 && c.label != "unexpected failure" && b.exists("bin/hw") {
				t.Errorf("%s: binary installed", c.label)
			}
			if c.code == 7 && (!b.exists("active") || !strings.Contains(r.stderr, "state: "+b.env["FAKE_STATE"])) {
				t.Errorf("%s: agent must stay installed: %s", c.label, r.stderr)
			}
		}
	})
}

var hostile = []string{
	"a b", `a"b`, `a'b`, "$(touch pwned)", "`touch pwned`", "a;touch pwned", "a\ntouch pwned", "a&&touch pwned|b>pwned",
	" lead and trail ", "*", `back\slash\n`, "-n", "${HOME}", "%s", "--purge", "é 日本",
}

func TestFR_AGENT_11_ValuesReachTheAgentUnchanged(t *testing.T) {
	eachShell(t, func(t *testing.T, shell []string) {
		h := newHub(t)
		base := h.release(t, "0.1.0", fakeBinary("0.1.0"))
		parallel(t, hostile, func(t *testing.T, i int, value string) {
			b := newBox(t, shell, h)
			b.env["HW_DOWNLOAD_BASE"] = base
			env := i%2 == 1
			args := []string{"--version", "0.1.0", "--hub", value}
			for _, name := range []string{"token", "group", "name", "provider", "region"} {
				if env {
					b.env["HW_"+strings.ToUpper(name)] = value
				} else {
					args = append(args, "--"+name, value)
				}
			}
			b.ok(args...)
			want := ""
			for _, name := range []string{"HW_TOKEN", "HW_HUB_URL", "HW_GROUP", "HW_NAME", "HW_PROVIDER", "HW_REGION"} {
				want += name + "=" + value + "\x00"
			}
			if got := b.read("enroll.env"); got != want+"HW_ALLOW_INSECURE_HTTP=\x00" {
				t.Errorf("%q (env %v): agent got %q", value, env, got)
			}
			if got := b.read("enroll.args"); got != "agent enroll --creds-file /var/lib/hostwatch-agent/credentials.json " {
				t.Errorf("%q: agent arguments %q", value, got)
			}
			if b.exists("pwned") {
				t.Fatalf("%q was executed", value)
			}
			for _, option := range []string{"--version", "--interval"} {
				b := newBox(t, shell, h)
				b.env["HW_DOWNLOAD_BASE"] = base
				r := b.run("--token", "x", "--hub", h.URL, "--version", "0.1.0", option, value)
				if r.code != 2 || b.exists("bin/hw") || b.exists("pwned") {
					t.Errorf("%s %q: exit %d %q", option, value, r.code, r.stderr)
				}
			}
			b = newBox(t, shell, h)
			b.env["HW_DOWNLOAD_BASE"] = value
			if r := b.run("--token", "x", "--hub", h.URL, "--version", "0.1.0"); r.code != 4 || b.exists("bin/hw") || b.exists("pwned") {
				t.Errorf("HW_DOWNLOAD_BASE %q: exit %d %q", value, r.code, r.stderr)
			}
		})
	})
}

func TestFR_AGENT_11_HubFillsTheScript(t *testing.T) {
	eachShell(t, func(t *testing.T, shell []string) {
		h := newHub(t)
		base := h.release(t, "0.1.0", fakeBinary("0.1.0"))
		urls := append(slices.Clone(hostile), h.URL, `'; touch pwned; '`, `'\''`)
		parallel(t, urls, func(t *testing.T, _ int, url string) {
			b := newBox(t, shell, h)
			b.env["HW_DOWNLOAD_BASE"], b.script = base, InstallScript(url, "0.1.0")
			b.ok("--token", "hwe_TESTSECRET")
			if got := b.read("enroll.env"); !strings.Contains(got, "\x00HW_HUB_URL="+url+"\x00") || b.exists("pwned") {
				t.Errorf("%q: agent got %q", url, got)
			}
		})
		b := newBox(t, shell, h)
		b.env["HW_DOWNLOAD_BASE"], b.script = base, InstallScript(h.URL, `0.1.0';touch pwned;'`)
		if r := b.run("--token", "x"); r.code != 2 || b.exists("pwned") {
			t.Errorf("hostile version: exit %d %q", r.code, r.stderr)
		}
		if strings.Contains(InstallScript("u", "v"), "__HOSTWATCH_HUB_URL__") || strings.Contains(InstallScript("u", "v"), "__HOSTWATCH_VERSION__") {
			t.Error("markers left")
		}
	})
}

func TestFR_AGENT_11_ComposeTemplate(t *testing.T) {
	got := AgentCompose("https://hub.example.net/a'b$c", "0.1.0", "hwe_TEST")
	for _, want := range []string{
		"image: 'ghcr.io/18cygnus/hostwatch-agent:0.1.0'\n", "HW_HUB_URL: 'https://hub.example.net/a''b$$c'\n", "HW_TOKEN: 'hwe_TEST'\n",
		"network_mode: host\n", "read_only: true\n", `cap_drop: ["ALL"]`, `security_opt: ["no-new-privileges:true"]`,
		"hostwatch-agent-data:/var/lib/hostwatch-agent\n", "/proc:/host/proc:ro\n", "/:/host/root:ro,rslave\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("compose misses %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "__HOSTWATCH_") {
		t.Errorf("markers left:\n%s", got)
	}
	hostileVersion := AgentCompose("u", "1'$x\n    privileged: true", "t")
	if want := "image: 'ghcr.io/18cygnus/hostwatch-agent:1''$$x\n    privileged: true'\n"; !strings.Contains(hostileVersion, want) {
		t.Errorf("the version leaves its quotes, want %q:\n%s", want, hostileVersion)
	}
}

func TestFR_AGENT_11_UninstallRemovesOnlyOurFiles(t *testing.T) {
	combos := [][]string{{"--uninstall"}, {"--purge"}, {"--uninstall", "--purge"}}
	eachShell(t, func(t *testing.T, shell []string) {
		h := newHub(t)
		others := func(b *box) {
			write(t, b.path("bin/hw-other"), []byte("x"), 0o755)
			write(t, b.path("units/other.service"), []byte("x"), 0o644)
			write(t, b.path("lib/other"), []byte("x"), 0o644)
		}
		for _, args := range combos {
			b := newBox(t, shell, h)
			others(b)
			write(t, b.path("bin/hw"), []byte("another tool called hw"), 0o755)
			before := b.snapshot()
			r := b.run(args...)
			if want := map[bool]int{true: 2, false: 0}[args[0] == "--purge"]; r.code != want || !maps.Equal(before, b.snapshot()) {
				t.Errorf("never installed %q: exit %d %q %v", args, r.code, r.stderr, b.snapshot())
			}
		}
		for _, args := range combos {
			b := newBox(t, shell, h)
			others(b)
			before := b.snapshot()
			b.installed(h, "0.1.0")
			b.ok("--version", "0.1.0", "--interval", "30")
			installed := b.snapshot()
			r := b.run(args...)
			switch {
			case args[0] == "--purge":
				if r.code != 2 || !maps.Equal(installed, b.snapshot()) {
					t.Errorf("%q: exit %d %q", args, r.code, r.stderr)
				}
				continue
			case r.code != 0 || !strings.Contains(r.stdout, map[int]string{
				1: "Delete the host in the hub only when you also remove them with --uninstall --purge",
				2: "agent and credentials removed. Delete this host in the hub.",
			}[len(args)]):
				t.Errorf("%q: exit %d %q %q", args, r.code, r.stdout, r.stderr)
			}
			if b.exists("bin/hw") || b.exists("units/hostwatch-agent.service") || b.exists("units/hostwatch-agent.service.d") ||
				b.exists("active") || b.exists("enabled") {
				t.Errorf("%q left files: %v", args, b.snapshot())
			}
			purged := len(args) == 2
			if b.exists("lib/hostwatch-agent") == purged || strings.Contains(b.read("passwd"), "hostwatch-agent") == purged ||
				strings.Contains(b.read("group"), "hostwatch-agent") == purged {
				t.Errorf("%q: state and user must be %v", args, map[bool]string{true: "removed", false: "kept"}[purged])
			}
			if purged && !maps.Equal(before, b.snapshot()) {
				t.Errorf("%q: leftover or removed files: %v, before %v", args, b.snapshot(), before)
			}
			b.ok("--uninstall", "--purge")
			if !maps.Equal(before, b.snapshot()) {
				t.Errorf("%q then purge: %v, before %v", args, b.snapshot(), before)
			}
		}
		b := newBox(t, shell, h).installed(h, "0.1.0")
		write(t, b.path("units/hostwatch-hub.service"), []byte("hub"), 0o644)
		if err := os.Mkdir(b.path("units/hostwatch-agent.service.d"), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, b.path("units/hostwatch-agent.service.d/admin.conf"), []byte("mine"), 0o644)
		r := b.ok("--uninstall")
		if !b.exists("bin/hw") || !b.exists("units/hostwatch-hub.service") || !b.exists("units/hostwatch-agent.service.d/admin.conf") ||
			!strings.Contains(r.stdout, "the hub on this machine uses it") {
			t.Errorf("hub or admin files removed: %v %q", b.snapshot(), r.stdout)
		}
	})
}

func TestFR_AGENT_11_AnotherProgramCalledHwIsLeftAlone(t *testing.T) {
	const foreign = "#!/bin/sh\necho some other tool\n"
	programs := map[string]func(t *testing.T, path string){
		"program": func(t *testing.T, path string) { write(t, path, []byte(foreign), 0o755) },
		"folder": func(t *testing.T, path string) {
			if err := os.Mkdir(path, 0o755); err != nil {
				t.Fatal(err)
			}
		},
		"broken link": func(t *testing.T, path string) {
			if err := os.Symlink("/nowhere", path); err != nil {
				t.Fatal(err)
			}
		},
	}
	eachShell(t, func(t *testing.T, shell []string) {
		h := newHub(t)
		base := h.release(t, "0.1.0", fakeBinary("0.1.0"))
		for name, place := range programs {
			b := newBox(t, shell, h)
			b.env["HW_DOWNLOAD_BASE"] = base
			place(t, b.path("bin/hw"))
			info, err := os.Lstat(b.path("bin/hw"))
			if err != nil {
				t.Fatal(err)
			}
			r := b.run("--token", "hwe_TESTSECRET", "--hub", h.URL, "--version", "0.1.0")
			after, err := os.Lstat(b.path("bin/hw"))
			if r.code != 1 || !strings.Contains(r.stderr, "/usr/local/bin/hw is another program") ||
				err != nil || !os.SameFile(info, after) || b.exists("lib/hostwatch-agent") || b.exists("units/hostwatch-agent.service") {
				t.Errorf("install over a %s: exit %d %q", name, r.code, r.stderr)
			}
		}
		b := newBox(t, shell, h).installed(h, "0.1.0")
		b.ok("--uninstall")
		write(t, b.path("bin/hw"), []byte(foreign), 0o755)
		r := b.ok("--uninstall", "--purge")
		if b.read("bin/hw") != foreign || !strings.Contains(r.stdout, "/usr/local/bin/hw is not hostwatch") || b.exists("lib/hostwatch-agent") {
			t.Errorf("uninstall removed another program: %q %v", r.stdout, b.snapshot())
		}
	})
}

func TestFR_AGENT_11_SettingsIgnoredOnAnEnrolledHostAreNamed(t *testing.T) {
	eachShell(t, func(t *testing.T, shell []string) {
		h := newHub(t)
		b := newBox(t, shell, h).installed(h, "0.1.0")
		b.env["FAKE_HUB"] = h.URL
		for _, args := range [][]string{{"--version", "0.1.0"}, {"--version", "0.1.0", "--hub", h.URL + "/"}} {
			if r := b.ok(args...); strings.Contains(r.stdout, "not https") || strings.Contains(r.stdout, "only apply") {
				t.Errorf("%q: %q", args, r.stdout)
			}
		}
		r := b.ok("--version", "0.1.0", "--hub", "https://new-hub.example")
		if want := "this host reports to " + h.URL + ", not https://new-hub.example"; !strings.Contains(r.stdout, want) {
			t.Errorf("moved hub: %q", r.stdout)
		}
		for _, option := range []string{"--name", "--group", "--provider", "--region"} {
			if r := b.ok("--version", "0.1.0", option, "x"); !strings.Contains(r.stdout, "only apply when a host enrolls") {
				t.Errorf("%s: %q", option, r.stdout)
			}
		}
	})
}

func TestFR_AGENT_11_EveryWaitHasALimit(t *testing.T) {
	eachShell(t, func(t *testing.T, shell []string) {
		h := newHub(t)
		b := newBox(t, shell, h).installed(h, "0.1.0")
		if got := b.read("status.args"); got != "agent status --wait 60 --creds-file /var/lib/hostwatch-agent/credentials.json " {
			t.Errorf("the first push is awaited with %q", got)
		}
		downloads := 0
		for _, step := range strings.Split(b.read("steps"), "\n") {
			if strings.HasPrefix(step, "curl ") {
				downloads++
				if !strings.Contains(step, " --connect-timeout 30 --max-time 600 ") {
					t.Errorf("download without a time limit: %q", step)
				}
			}
		}
		if downloads != 2 {
			t.Errorf("%d downloads, want the archive and checksums.txt", downloads)
		}
	})
}

func TestFR_AGENT_11_UserWithoutItsGroup(t *testing.T) {
	eachShell(t, func(t *testing.T, shell []string) {
		h := newHub(t)
		b := newBox(t, shell, h)
		b.env["HW_DOWNLOAD_BASE"] = h.release(t, "0.1.0", fakeBinary("0.1.0"))
		write(t, b.path("passwd"), []byte(b.read("passwd")+"hostwatch-agent:x:0:0::/nonexistent:/usr/sbin/nologin\n"), 0o644)
		args := []string{"--token", "hwe_TESTSECRET", "--hub", h.URL, "--version", "0.1.0"}
		r := b.run(args...)
		if r.code != 1 || !strings.Contains(r.stderr, "groupadd --system hostwatch-agent") || b.exists("lib/hostwatch-agent") || b.exists("bin/hw") {
			t.Fatalf("exit %d %q", r.code, r.stderr)
		}
		write(t, b.path("group"), []byte(b.read("group")+"hostwatch-agent:x:0:\n"), 0o644)
		b.ok(args...)
	})
}

func TestFR_AGENT_11_OnTheHubMachineHwBelongsToTheHub(t *testing.T) {
	eachShell(t, func(t *testing.T, shell []string) {
		h := newHub(t)
		hubBinary := string(fakeBinary("0.5.0"))
		onHubMachine := func(binary string) *box {
			b := newBox(t, shell, h)
			write(t, b.path("units/hostwatch-hub.service"), []byte("hub"), 0o644)
			if binary != "" {
				write(t, b.path("bin/hw"), []byte(binary), 0o755)
			}
			b.env["HW_DOWNLOAD_BASE"] = h.release(t, "0.1.0", fakeBinary("0.1.0"))
			return b
		}

		b := onHubMachine(hubBinary)
		b.script = InstallScript(h.URL, "0.1.0")
		for _, args := range [][]string{{"--token", "hwe_TESTSECRET"}, nil, {"--version", "0.5.0"}} {
			r := b.ok(args...)
			if !strings.Contains(r.stdout, "this machine runs the hostwatch hub, the agent uses its /usr/local/bin/hw, version 0.5.0\n") {
				t.Errorf("%q: no note: %q", args, r.stdout)
			}
		}
		if b.read("bin/hw") != hubBinary || strings.Contains(b.read("steps"), "curl ") || !b.exists("active") ||
			!b.exists("lib/hostwatch-agent/credentials.json") || b.read("units/hostwatch-agent.service") != scriptUnit(t) {
			t.Errorf("not installed around the hub's binary: %q %v", b.read("steps"), b.snapshot())
		}

		before, calls := b.snapshot(), len(b.read("calls"))
		r := b.run("--version", "0.1.0")
		if r.code != 2 || !strings.Contains(r.stderr, "version 0.5.0") || !strings.Contains(r.stderr, "--version 0.1.0") ||
			!maps.Equal(before, b.snapshot()) || strings.Contains(b.read("calls")[calls:], "systemctl") {
			t.Errorf("another version: exit %d %q %q", r.code, r.stderr, b.read("calls")[calls:])
		}

		b.env["FAKE_CRASH"] = "1"
		if r := b.run(); r.code != 6 || strings.Contains(r.stderr, "--version") {
			t.Errorf("crash on the hub machine: exit %d %q", r.code, r.stderr)
		}

		for label, binary := range map[string]string{"missing": "", "cannot run": "#!/nonexistent\n"} {
			b := onHubMachine(binary)
			before := b.snapshot()
			r := b.run("--token", "hwe_TESTSECRET", "--hub", h.URL, "--version", "0.1.0")
			if r.code != 1 || !strings.Contains(r.stderr, "runs the hostwatch hub, but /usr/local/bin/hw is missing or does not run. Repair the hub first") ||
				!maps.Equal(before, b.snapshot()) || b.exists("lib/hostwatch-agent") || strings.Contains(b.read("steps"), "curl ") {
				t.Errorf("hub binary %s: exit %d %q", label, r.code, r.stderr)
			}
		}
	})
}

func TestFR_AGENT_11_KilledAtAnyStepThenRunAgain(t *testing.T) {
	if !fullRun() {
		t.Skip("hundreds of installs: runs with HW_FULL_INSTALL_TESTS=1, as the agent-install job does")
	}
	sandboxes(t)
	shell := shells[0]
	h := newHub(t)
	oldBase, newBase := h.release(t, "0.1.0", fakeBinary("0.1.0")), h.release(t, "0.2.0", fakeBinary("0.2.0"))
	old, current := string(fakeBinary("0.1.0")), string(fakeBinary("0.2.0"))
	for _, upgrade := range []bool{false, true} {
		args := []string{"--token", "hwe_TESTSECRET", "--hub", h.URL, "--version", "0.2.0", "--interval", "20"}
		if upgrade {
			args = []string{"--version", "0.2.0", "--interval", "20"}
		}
		prepared := func() *box {
			b := newBox(t, shell, h)
			if upgrade {
				b.env["HW_DOWNLOAD_BASE"] = oldBase
				b.ok("--token", "hwe_TESTSECRET", "--hub", h.URL, "--version", "0.1.0")
				write(t, b.path("steps"), nil, 0o644)
			}
			b.env["HW_DOWNLOAD_BASE"] = newBase
			return b
		}
		complete := prepared()
		complete.ok(args...)
		steps := strings.Split(strings.TrimSpace(complete.read("steps")), "\n")
		var group sync.WaitGroup
		slots := make(chan struct{}, 6)
		kill := func(at int, mode string) {
			slots <- struct{}{}
			group.Go(func() {
				defer func() { <-slots }()
				b := prepared()
				b.env["KILL_AT"], b.env["KILL_MODE"] = strconv.Itoa(at), mode
				first := b.run(args...)
				label := fmt.Sprintf("upgrade=%v killed %s step %d (%s)", upgrade, mode, at, lastLine(b.read("steps")))
				if !first.killed {
					t.Errorf("%s: was not killed, exit %d %q", label, first.code, first.stderr)
				}
				if got := b.read("bin/hw"); got != current && got != map[bool]string{true: old}[upgrade] {
					t.Errorf("%s: /usr/local/bin/hw is %q", label, got)
				}
				delete(b.env, "KILL_AT")
				again := b.run(args...)
				if again.code == 2 && strings.Contains(again.stderr, "run without --token") && b.exists("active") {
					again = b.run("--version", "0.2.0", "--interval", "20")
				}
				if again.code != 0 || b.read("bin/hw") != current || b.read("units/hostwatch-agent.service") != scriptUnit(t) ||
					!b.exists("active") || !b.exists("enabled") || !b.exists("lib/hostwatch-agent/credentials.json") ||
					!strings.Contains(b.read("units/hostwatch-agent.service.d/interval.conf"), "HW_INTERVAL=20") {
					t.Errorf("%s: second run exit %d %q", label, again.code, again.stderr)
				}
			})
		}
		for i, step := range steps {
			kill(i+1, "before")
			kill(i+1, "after")
			if strings.HasPrefix(step, "cp ") || strings.HasPrefix(step, "cat ") {
				kill(i+1, "partial")
			}
		}
		group.Wait()
		if !slices.ContainsFunc(steps, func(s string) bool { return strings.HasPrefix(s, "curl ") }) ||
			!slices.ContainsFunc(steps, func(s string) bool { return strings.HasPrefix(s, "systemctl restart") }) {
			t.Errorf("upgrade=%v: kill points %q", upgrade, steps)
		}
	}
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return lines[len(lines)-1]
}

func TestFR_AGENT_11_TruncatedScriptRunsNothing(t *testing.T) {
	eachShell(t, func(t *testing.T, shell []string) {
		b := newBox(t, shell, nil)
		b.prefix = nil
		run := func(script string) string {
			cmd := exec.Command(shell[0], append(slices.Clone(shell[1:]), "-s", "--", "--token", "x")...)
			cmd.Stdin, cmd.Dir = strings.NewReader(script), b.root
			cmd.Env = []string{"HWT=" + b.root, "SHIM_REAL_PATH=/usr/bin:/bin", "PATH=" + b.path("shims")}
			var out bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &out
			_ = cmd.Run()
			return out.String()
		}
		var group sync.WaitGroup
		slots := make(chan struct{}, 8)
		for n := 0; n <= strings.LastIndex(installScript, "}"); n++ {
			slots <- struct{}{}
			group.Go(func() {
				defer func() { <-slots }()
				if out := run(installScript[:n]); strings.HasPrefix(out, "hostwatch:") || strings.Contains(out, "\nhostwatch:") || strings.Contains(out, "Install, update") {
					t.Errorf("cut after %d bytes (%q) ran: %q", n, installScript[max(0, n-40):n], out)
				}
			})
		}
		group.Wait()
		if steps := b.read("steps"); steps != "" {
			t.Errorf("a cut script ran commands: %q", steps)
		}
		if os.Geteuid() != 0 {
			if out := run(installScript); !strings.Contains(out, "hostwatch: run this as root") || b.read("steps") == "" && shell[0] != "busybox" {
				t.Fatalf("the complete script did not run: %q", out)
			}
		}
	})
}

func TestFR_AGENT_11_TokenOnlyReachesTheEnrollment(t *testing.T) {
	eachShell(t, func(t *testing.T, shell []string) {
		h := newHub(t)
		for _, env := range []bool{false, true} {
			b := newBox(t, shell, h)
			b.env["HW_DOWNLOAD_BASE"] = h.release(t, "0.1.0", fakeBinary("0.1.0"))
			b.env["token"] = "set by the caller"
			args := []string{"--hub", h.URL, "--version", "0.1.0"}
			if env {
				b.env["HW_TOKEN"] = "hwe_TESTSECRET"
			} else {
				args = append(args, "--token", "hwe_TESTSECRET")
			}
			r := b.ok(args...)
			if out := r.stdout + r.stderr + b.read("calls") + b.read("steps") + b.read("enroll.args"); strings.Contains(out, "hwe_TESTSECRET") {
				t.Errorf("token in output or arguments:\n%s", out)
			}
			for path, data := range b.snapshot() {
				if strings.Contains(data, "hwe_TESTSECRET") {
					t.Errorf("token in %s", path)
				}
			}
			if leaked := b.read("leaked"); leaked != "runuser\n" {
				t.Errorf("token in the environment of %q, want only runuser", leaked)
			}
			if !strings.Contains(b.read("enroll.env"), "HW_TOKEN=hwe_TESTSECRET\x00") {
				t.Errorf("enroll env %q", b.read("enroll.env"))
			}
		}
	})
}

var realBinary = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "hw-build")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	cmd := exec.Command("go", "build", "-trimpath", "-o", filepath.Join(dir, "hw"), "../cmd/hw")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("%w: %s", err, out)
	}
	return os.ReadFile(filepath.Join(dir, "hw"))
})

func TestAC_AGENT_30_WithTheRealAgent(t *testing.T) {
	sandboxes(t)
	binary, err := realBinary()
	if err != nil {
		t.Fatal(err)
	}
	h := newHub(t)
	b := newBox(t, []string{"dash"}, h)
	b.prefix = []string{"unshare", "-rmpf", "--mount-proc", "--kill-child"}
	b.env["REAL_AGENT"] = "1"
	b.env["HW_DOWNLOAD_BASE"] = h.release(t, "0.1.0", binary)
	group := `prod "$(touch pwned)'; uptime`
	first := b.run("--token", "hwe_TESTSECRET", "--hub", h.URL, "--version", "0.1.0", "--name", "app-jkt-03", "--group", group, "--region", "a\nb")
	if first.code != 0 || !strings.Contains(first.stdout, "Host app-jkt-03 is reporting.") {
		t.Fatalf("exit %d %q %q %s", first.code, first.stdout, first.stderr, b.read("agent.log"))
	}
	creds := b.read("lib/hostwatch-agent/credentials.json")
	b.ok("--version", "0.1.0")
	enrolls, pushes := h.seen()
	if len(enrolls) != 1 || len(pushes) < 2 || b.read("lib/hostwatch-agent/credentials.json") != creds {
		t.Fatalf("enrolls %d pushes %d", len(enrolls), len(pushes))
	}
	if e := enrolls[0]; *e.Group != group || *e.Region != "a\nb" || *e.Name != "app-jkt-03" || h.tokens[0] != "Bearer hwe_TESTSECRET" || b.exists("pwned") {
		t.Fatalf("enroll %q %q %q", *e.Name, *e.Group, *e.Region)
	}
	if log := b.read("agent.log"); strings.Contains(log, "hwe_") || strings.Contains(log, "hwa_TESTTEST") {
		t.Fatalf("secret in the agent log: %s", log)
	}
}

func TestFR_AGENT_11_H6_07_AVersionMayCarryTheTagPrefix(t *testing.T) {
	eachShell(t, func(t *testing.T, shell []string) {
		h := newHub(t)
		b := newBox(t, shell, h)
		b.env["HW_DOWNLOAD_BASE"] = h.release(t, "0.1.0", fakeBinary("0.1.0"))
		b.ok("--token", "hwe_TESTSECRET", "--hub", h.URL, "--version", "v0.1.0")
		if b.read("bin/hw") != string(fakeBinary("0.1.0")) {
			t.Fatal(b.read("calls"))
		}
	})
}

func TestFR_AGENT_11_H6_07_AReinstallOnAnHTTPHubWithoutTheFlagSaysWhy(t *testing.T) {
	eachShell(t, func(t *testing.T, shell []string) {
		h := newHub(t)
		b := newBox(t, shell, h)
		b.env["HW_DOWNLOAD_BASE"] = h.release(t, "0.1.0", fakeBinary("0.1.0"))
		b.ok("--token", "hwe_TESTSECRET", "--hub", "http://hub.lan", "--version", "0.1.0", "--allow-insecure-http")
		if err := creds.Save(b.path("lib/hostwatch-agent/credentials.json"), creds.Credentials{Version: creds.Version, HubURL: "http://hub.lan", HostID: "hst_TEST", AgentSecret: "hwa_TEST"}); err != nil {
			t.Fatal(err)
		}
		b.ok("--version", "0.1.0")
		b.ok("--uninstall")
		before := b.snapshot()
		r := b.run("--version", "0.1.0")
		if r.code != 2 || !strings.Contains(r.stderr, "--allow-insecure-http") || !maps.Equal(before, b.snapshot()) {
			t.Fatalf("exit %d: %s%s", r.code, r.stdout, r.stderr)
		}
		b.ok("--version", "0.1.0", "--allow-insecure-http")
	})
}

func TestFR_AGENT_11_R0_10_APrereleaseIsDownloadedFromItsOwnTag(t *testing.T) {
	eachShell(t, func(t *testing.T, shell []string) {
		h := newHub(t)
		const version = "0.1.0-alpha.1"
		b := newBox(t, shell, h)
		b.script, b.env["https_proxy"] = InstallScript(h.URL, version), "http://127.0.0.1:1"
		want := "https://github.com/18Cygnus/hostwatch/releases/download/v" + version + "/" + archiveName(version)
		if r := b.run("--token", "hwe_TESTSECRET"); r.code != 4 || !strings.Contains(r.stderr, want) {
			t.Fatalf("exit %d %q", r.code, r.stderr)
		}
		delete(b.env, "https_proxy")
		b.env["HW_DOWNLOAD_BASE"] = h.release(t, version, fakeBinary(version))
		b.ok("--token", "hwe_TESTSECRET", "--version", "v"+version)
		if b.read("bin/hw") != string(fakeBinary(version)) {
			t.Fatal(b.read("calls"))
		}
	})
}
