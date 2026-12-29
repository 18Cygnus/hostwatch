package deploy

import (
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

const agentService = "hostwatch-agent"

type machineTest struct {
	*testing.T
	hub      *fakeHub
	bases    map[string]string
	revision string
}

func realMachine(t *testing.T) *machineTest {
	t.Helper()
	if os.Getenv("HW_REAL_INSTALL") == "" {
		t.Skip("installs on this machine: run only on a disposable one, as root, with HW_REAL_INSTALL=1")
	}
	if os.Geteuid() != 0 {
		t.Fatal("HW_REAL_INSTALL needs root")
	}
	m := &machineTest{T: t, hub: newHub(t), bases: map[string]string{}}
	m.revision = strings.TrimSpace(m.command("git", "rev-parse", "HEAD"))
	const ca = "/usr/local/share/ca-certificates/hostwatch-test.crt"
	write(t, ca, m.hub.ca(), 0o644)
	t.Cleanup(func() {
		m.command("rm", "-f", ca)
		m.command("update-ca-certificates", "--fresh")
	})
	m.command("update-ca-certificates")
	return m
}

func onARealMachine(t *testing.T) *machineTest {
	t.Helper()
	m := realMachine(t)
	for _, version := range []string{"0.0.1", "0.0.2"} {
		binary := m.build(version)
		m.bases[version] = m.hub.release(t, version, binary)
		m.hub.files["/"+version+"/install.sh"] = content([]byte(InstallScript(m.hub.URL, version)))
	}
	return m
}

func (m *machineTest) build(version string) []byte {
	m.Helper()
	out := filepath.Join(m.TempDir(), "hw")
	m.command("env", "CGO_ENABLED=0", "go", "build", "-buildvcs=false",
		"-ldflags", "-s -w -X github.com/18cygnus/hostwatch/internal/version.Version="+version, "-o", out, "../cmd/hw")
	if got := m.command("file", out); !strings.Contains(got, "statically linked") {
		m.Fatalf("not static: %s", got)
	}
	binary, err := os.ReadFile(out)
	if err != nil {
		m.Fatal(err)
	}
	return binary
}

func (m *machineTest) image(target, name string) (image, version string) {
	m.Helper()
	version = os.Getenv("HW_IMAGE_VERSION")
	built := version != ""
	version = cmp.Or(version, "0.0.1")
	image = "ghcr.io/18cygnus/" + name + ":" + version
	if !built {
		m.command("docker", "build", "-q", "-f", "docker/Dockerfile", "--target", target, "--build-arg", "VERSION="+version, "--build-arg", "REVISION="+m.revision, "-t", image, "..")
	}
	labels := m.command("docker", "image", "inspect", "-f",
		`{{index .Config.Labels "org.opencontainers.image.version"}} {{index .Config.Labels "org.opencontainers.image.revision"}}`, image)
	if want := version + " " + m.revision + "\n"; labels != want {
		m.Errorf("%s is labelled %q, want %q", image, labels, want)
	}
	if user := m.command("docker", "image", "inspect", "-f", "{{.Config.User}}", image); user != "65532:65532\n" {
		m.Errorf("%s: user %q", image, user)
	}
	for _, shell := range []string{"/bin/sh", "/bin/bash", "/busybox/sh"} {
		if out, err := exec.Command("docker", "run", "--rm", "--entrypoint", shell, image, "-c", "true").CombinedOutput(); err == nil {
			m.Errorf("%s has %s: %s", image, shell, out)
		}
	}
	container := strings.TrimSpace(m.command("docker", "create", image))
	for _, path := range []string{"/THIRD_PARTY_LICENSES", "/usr/share/doc/ca-certificates/copyright"} {
		m.command("docker", "cp", container+":"+path, filepath.Join(m.TempDir(), "notice"))
	}
	licence := filepath.Join(m.TempDir(), "LICENSE")
	m.command("docker", "cp", container+":/LICENSE", licence)
	m.command("cmp", licence, "../LICENSE")
	m.command("docker", "rm", container)
	if got := m.command("docker", "run", "--rm", image, "--version"); got != "hw "+version+" protocol_version=1\n" {
		m.Errorf("%s: %q", image, got)
	}
	return image, version
}

func (m *machineTest) healthy(container string) {
	m.Helper()
	status := ""
	for range 180 {
		if status = strings.TrimSpace(m.command("docker", "inspect", "-f", "{{.State.Health.Status}}", container)); status == "healthy" {
			return
		}
		time.Sleep(time.Second)
	}
	m.Fatalf("%s is %s:\n%s", container, status, m.command("docker", "inspect", "-f", "{{json .State.Health}}", container))
}

func (m *machineTest) command(name string, args ...string) string {
	m.Helper()
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		m.Fatalf("%s %q: %v\n%s", name, args, err, out)
	}
	return string(out)
}

func (m *machineTest) install(version, shell string, args ...string) (int, string) {
	m.Helper()
	cmd := exec.Command("sh", append([]string{"-c", `curl -fsSL "$0" | ` + shell + ` -s -- "$@"`, m.hub.URL + "/" + version + "/install.sh"}, args...)...)
	cmd.Env = append(os.Environ(), "HW_DOWNLOAD_BASE="+m.bases[version])
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		m.Fatal(err)
	}
	m.Logf("install %s with %s %q: exit %d\n%s", version, shell, args, cmd.ProcessState.ExitCode(), out)
	return cmd.ProcessState.ExitCode(), string(out)
}

func (m *machineTest) mustInstall(version, shell string, args ...string) {
	m.Helper()
	if code, out := m.install(version, shell, args...); code != 0 || !strings.Contains(out, "is reporting. Open the hub to see it.") {
		m.Fatalf("exit %d: %s", code, out)
	}
}

func (m *machineTest) property(name string) string {
	m.Helper()
	return strings.TrimSpace(m.command("systemctl", "show", "--value", "-p", name, agentService))
}

func (m *machineTest) nextDisks(after int) []string {
	m.Helper()
	for range 600 {
		_, pushes := m.hub.seen()
		for i := len(pushes) - 1; i > after; i-- {
			for _, sample := range pushes[i].Samples {
				var names []string
				for _, d := range sample.Disks {
					names = append(names, d.Mount)
				}
				if len(names) > 0 {
					return names
				}
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	m.Fatal("no push with disks within 60 seconds")
	return nil
}

func (m *machineTest) pushCount() int {
	_, pushes := m.hub.seen()
	return len(pushes)
}

func (m *machineTest) loopDevice(name string) string {
	m.Helper()
	image := filepath.Join(m.TempDir(), name)
	m.command("truncate", "-s", "64M", image)
	m.command("mkfs.ext4", "-q", image)
	device := strings.TrimSpace(m.command("losetup", "--find", "--show", image))
	m.Cleanup(func() { m.command("losetup", "-d", device) })
	return device
}

func (m *machineTest) separateHome() {
	m.Helper()
	old := m.TempDir()
	m.command("mount", "--rbind", "/home", old)
	m.command("mount", "--make-rslave", old)
	m.command("mount", m.loopDevice("home.img"), "/home")
	m.Cleanup(func() {
		m.command("umount", "-R", "-l", "/home")
		m.command("umount", "-R", "-l", old)
	})
	entries, err := os.ReadDir(old)
	if err != nil {
		m.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() {
			m.command("mkdir", "-p", "/home/"+e.Name())
			m.command("mount", "--rbind", filepath.Join(old, e.Name()), "/home/"+e.Name())
		}
	}
}

func (m *machineTest) hungFuse() (asked <-chan struct{}, release func()) {
	m.Helper()
	dir := "/mnt/hostwatch-hung"
	m.command("mkdir", "-p", dir)
	device := m.loopDevice("fuse.img")
	fd, err := syscall.Open("/dev/fuse", syscall.O_RDWR, 0)
	if err != nil {
		m.Fatal(err)
	}
	if err := syscall.Mount(device, dir, "fuseblk", 0, fmt.Sprintf("fd=%d,rootmode=40000,user_id=0,group_id=0,allow_other", fd)); err != nil {
		m.Fatal(err)
	}
	statfs := make(chan struct{}, 64)
	go func() {
		buf := make([]byte, 1<<17)
		le := binary.LittleEndian
		for {
			if _, err := syscall.Read(fd, buf); err != nil {
				if errors.Is(err, syscall.EINTR) || errors.Is(err, syscall.ENOENT) {
					continue
				}
				return
			}
			op, unique := le.Uint32(buf[4:]), le.Uint64(buf[8:])
			reply := func(errno int32, body []byte) {
				out := le.AppendUint64(le.AppendUint32(le.AppendUint32(nil, uint32(16+len(body))), uint32(errno)), unique)
				_, _ = syscall.Write(fd, append(out, body...))
			}
			switch op {
			case 26:
				body := make([]byte, 64)
				le.PutUint32(body, 7)
				le.PutUint32(body[4:], 31)
				le.PutUint32(body[20:], 65536)
				reply(0, body)
			case 3:
				body := make([]byte, 104)
				le.PutUint64(body[16:], 1)
				le.PutUint32(body[76:], syscall.S_IFDIR|0o755)
				le.PutUint32(body[80:], 2)
				reply(0, body)
			case 17:
				statfs <- struct{}{}
			case 2, 42:
			default:
				reply(-int32(syscall.ENOSYS), nil)
			}
		}
	}()
	released := false
	release = func() {
		if !released {
			released = true
			_ = syscall.Unmount(dir, syscall.MNT_FORCE|syscall.MNT_DETACH)
		}
	}
	m.Cleanup(release)
	return statfs, release
}

func TestAC_AGENT_30_OnARealMachine(t *testing.T) {
	m := onARealMachine(t)
	m.separateHome()
	t.Cleanup(func() {
		_, _ = m.install("0.0.2", "sh", "--uninstall", "--purge")
	})

	if code, out := m.install("0.0.1", "dash", "--uninstall", "--purge"); code != 0 || !strings.Contains(out, "was not installed") {
		t.Fatalf("uninstall on a clean machine: exit %d %s", code, out)
	}
	write(t, "/usr/local/bin/hw", []byte("#!/bin/sh\necho some other tool\n"), 0o755)
	if code, out := m.install("0.0.1", "dash", "--token", "hwe_TESTSECRET"); code != 1 || !strings.Contains(out, "is another program") {
		t.Errorf("another hw: exit %d %s", code, out)
	}
	m.command("rm", "/usr/local/bin/hw")
	if code, out := m.install("0.0.1", "dash", "--token", "hwe_TESTREFUSED"); code != 5 || !strings.Contains(out, "Token not recognised") {
		t.Fatalf("refused token: exit %d %s", code, out)
	}
	m.mustInstall("0.0.1", "dash", "--token", "hwe_TESTSECRET", "--name", "real-a")

	for property, want := range map[string]string{"User": agentService, "NoNewPrivileges": "yes", "ProtectHome": "read-only", "TimeoutStopUSec": "10s", "ActiveState": "active"} {
		if got := m.property(property); got != want {
			t.Errorf("%s = %q, want %q", property, got, want)
		}
	}
	pid := m.property("MainPID")
	if user := m.command("ps", "-o", "user:32=", "-p", pid); strings.TrimSpace(user) != agentService {
		t.Errorf("agent runs as %q", user)
	}
	if shell := m.command("getent", "passwd", agentService); !strings.Contains(shell, ":/nonexistent:/usr/sbin/nologin") {
		t.Errorf("user %q", shell)
	}
	for path, mode := range map[string]string{"/var/lib/hostwatch-agent": "700", "/var/lib/hostwatch-agent/credentials.json": "600", "/var/lib/hostwatch-agent/state.json": "600"} {
		if got := m.command("stat", "-c", "%a %U", path); got != mode+" "+agentService+"\n" {
			t.Errorf("%s: %q", path, got)
		}
	}
	if listening := m.command("ss", "-ltnp"); strings.Contains(listening, `"hw"`) {
		t.Errorf("the agent listens: %s", listening)
	}
	for where, text := range map[string]string{
		"journal":     m.command("journalctl", "--no-pager", "-u", agentService),
		"unit":        m.command("systemctl", "cat", agentService),
		"environment": m.command("cat", "/proc/"+pid+"/environ"),
		"arguments":   m.command("cat", "/proc/"+pid+"/cmdline"),
	} {
		if strings.Contains(text, "hwe_") || strings.Contains(text, "hwa_TESTTEST") {
			t.Errorf("secret in the %s: %s", where, text)
		}
	}
	t.Log(m.command("systemd-analyze", "security", "--no-pager", agentService))

	if disks := m.nextDisks(m.pushCount()); !slices.Contains(disks, "/home") || !slices.Contains(disks, "/") {
		t.Errorf("AC-AGENT-42: disks %q, want / and /home", disks)
	}
	dropin := "/etc/systemd/system/hostwatch-agent.service.d/probe.conf"
	restartWith := func(body string) {
		if body == "" {
			m.command("rm", "-f", dropin)
		} else {
			m.command("mkdir", "-p", filepath.Dir(dropin))
			write(t, dropin, []byte("[Service]\n"+body+"\n"), 0o644)
		}
		m.command("systemctl", "daemon-reload")
		m.command("systemctl", "restart", agentService)
	}
	restartWith("ProtectHome=true")
	if disks := m.nextDisks(m.pushCount()); slices.Contains(disks, "/home") {
		t.Errorf("with ProtectHome=true /home is still reported, the check above proves nothing: %q", disks)
	}
	restartWith("")

	creds := m.command("cat", "/var/lib/hostwatch-agent/credentials.json")
	pid = m.property("MainPID")
	m.mustInstall("0.0.2", "busybox sh")
	enrolls, _ := m.hub.seen()
	if len(enrolls) != 1 || m.command("cat", "/var/lib/hostwatch-agent/credentials.json") != creds || m.property("MainPID") == pid {
		t.Errorf("update: enrolls %d, pid %s", len(enrolls), m.property("MainPID"))
	}
	if version := m.command("/usr/local/bin/hw", "agent", "version"); !strings.HasPrefix(version, "hw agent 0.0.2 ") {
		t.Errorf("version %q", version)
	}

	pid = m.property("MainPID")
	good := m.hub.files["/dl/0.0.1/checksums.txt"]
	m.hub.files["/dl/0.0.1/checksums.txt"] = content([]byte(strings.Repeat("0", 64) + "  " + archiveName("0.0.1") + "\n"))
	if code, _ := m.install("0.0.1", "bash --posix"); code != 4 || m.property("MainPID") != pid {
		t.Errorf("bad checksum: exit %d, pid %s want %s", code, m.property("MainPID"), pid)
	}
	m.hub.files["/dl/0.0.1/checksums.txt"] = good

	m.bases["0.0.3"] = m.hub.release(t, "0.0.3", []byte("\x7fELF not really"))
	m.hub.files["/0.0.3/install.sh"] = content([]byte(InstallScript(m.hub.URL, "0.0.3")))
	if code, out := m.install("0.0.3", "dash"); code != 4 || !strings.Contains(out, "does not run on this host") || m.property("MainPID") != pid {
		t.Errorf("binary that cannot run: exit %d %s", code, out)
	}
	if version := m.command("/usr/local/bin/hw", "agent", "version"); !strings.HasPrefix(version, "hw agent 0.0.2 ") {
		t.Errorf("version after a binary that cannot run: %q", version)
	}

	m.hub.mu.Lock()
	m.hub.down = true
	m.hub.mu.Unlock()
	if code, out := m.install("0.0.2", "bash --posix"); code != 7 || !strings.Contains(out, "keeps trying") || m.property("ActiveState") != "active" {
		t.Errorf("hub down: exit %d %s", code, out)
	}
	m.hub.mu.Lock()
	m.hub.down, m.hub.revoked = false, true
	m.hub.mu.Unlock()
	if code, out := m.install("0.0.2", "dash"); code != 7 || !strings.Contains(out, "refuses the credentials") {
		t.Errorf("revoked: exit %d %s", code, out)
	}
	m.hub.mu.Lock()
	m.hub.revoked = false
	m.hub.mu.Unlock()

	write(t, dropin, []byte("[Service]\nExecStart=\nExecStart=/bin/false\n"), 0o644)
	if code, out := m.install("0.0.2", "dash"); code != 6 {
		t.Errorf("broken service: exit %d %s", code, out)
	}
	restartWith("")
	m.mustInstall("0.0.2", "dash")

	asked, release := m.hungFuse()
	select {
	case <-asked:
	case <-time.After(40 * time.Second):
		t.Fatalf("the agent never called statfs on the fuseblk mount: %s", m.command("journalctl", "--no-pager", "-n", "20", "-u", agentService))
	}
	started := time.Now()
	m.command("systemctl", "stop", agentService)
	took := time.Since(started)
	t.Logf("systemctl stop with a hung fuseblk mount took %s\n%s", took, m.command("journalctl", "--no-pager", "-n", "12", "-u", agentService))
	if took > 50*time.Second {
		t.Errorf("stop took %s, want about 4 times TimeoutStopSec=10", took)
	}
	m.command("systemctl", "start", agentService)
	time.Sleep(2 * time.Second)
	if state := m.property("ActiveState"); state != "active" {
		t.Errorf("start while the old process is stuck: %s", state)
	}
	release()

	started = time.Now()
	m.command("systemctl", "stop", agentService)
	if took := time.Since(started); took > 8*time.Second {
		t.Errorf("normal stop took %s", took)
	}

	const hubUnit = "/etc/systemd/system/hostwatch-hub.service"
	write(t, hubUnit, []byte("[Service]\nExecStart=/usr/local/bin/hw hub\n"), 0o644)
	t.Cleanup(func() { m.command("rm", "-f", hubUnit) })
	inode := m.command("stat", "-c", "%i", "/usr/local/bin/hw")
	if code, out := m.install("0.0.1", "dash"); code != 0 || !strings.Contains(out, "the agent uses its /usr/local/bin/hw, version 0.0.2") {
		t.Errorf("on the hub machine: exit %d %s", code, out)
	}
	if code, out := m.install("0.0.2", "busybox sh", "--version", "0.0.1"); code != 2 || !strings.Contains(out, "version 0.0.2") {
		t.Errorf("another version on the hub machine: exit %d %s", code, out)
	}
	if got := m.command("stat", "-c", "%i", "/usr/local/bin/hw"); got != inode {
		t.Errorf("the hub's binary was replaced")
	}
	m.command("rm", hubUnit)

	if code, out := m.install("0.0.2", "busybox sh", "--uninstall"); code != 0 || !strings.Contains(out, "keeps the credentials") {
		t.Errorf("uninstall: exit %d %s", code, out)
	}
	for _, path := range []string{"/usr/local/bin/hw", "/etc/systemd/system/hostwatch-agent.service", "/etc/systemd/system/multi-user.target.wants/hostwatch-agent.service"} {
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s left after uninstall: %v", path, err)
		}
	}
	if _, err := os.Stat("/var/lib/hostwatch-agent/credentials.json"); err != nil {
		t.Errorf("uninstall removed the credentials: %v", err)
	}
	if code, out := m.install("0.0.2", "dash", "--uninstall", "--purge"); code != 0 {
		t.Errorf("purge: exit %d %s", code, out)
	}
	if _, err := os.Lstat("/var/lib/hostwatch-agent"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("state left after purge: %v", err)
	}
	for _, database := range []string{"passwd", "group"} {
		if out, err := exec.Command("getent", database, agentService).CombinedOutput(); err == nil {
			t.Errorf("%s entry left after purge: %s", database, out)
		}
	}
}

func TestFR_AGENT_11_DockerImageAndCompose(t *testing.T) {
	m := realMachine(t)
	m.separateHome()
	image, version := m.image("agent", "hostwatch-agent")
	for _, path := range []string{"../dist/probe", "../web/tools/node_modules/probe"} {
		m.command("mkdir", "-p", filepath.Dir(path))
		write(t, path, []byte("x"), 0o644)
		t.Cleanup(func() { m.command("rm", "-f", path) })
	}
	probe := exec.Command("docker", "build", "--no-cache", "-f", "-", "..")
	probe.Stdin = strings.NewReader("FROM debian:stable-slim\nCOPY . /context\n" +
		"RUN for p in .git dist web/tools/node_modules; do test ! -e /context/$p || { echo $p is in the build context; exit 1; }; done\n")
	if out, err := probe.CombinedOutput(); err != nil {
		t.Errorf("build context: %v\n%s", err, out)
	}
	dir := t.TempDir()
	container := strings.TrimSpace(m.command("docker", "create", image))
	m.command("docker", "cp", container+":/etc/ssl/certs/ca-certificates.crt", dir+"/image-ca.crt")
	m.command("docker", "rm", container)
	if info, err := os.Stat(dir + "/image-ca.crt"); err != nil || info.Size() < 10_000 {
		t.Errorf("no CA bundle in the image: %v", err)
	}

	compose := AgentCompose(m.hub.URL, version, "hwe_TESTSECRET")
	write(t, dir+"/compose.yaml", []byte(compose), 0o600)
	write(t, dir+"/test-ca.yaml", []byte("services:\n  hostwatch-agent:\n    volumes:\n      - /etc/ssl/certs/ca-certificates.crt:/etc/ssl/certs/ca-certificates.crt:ro\n"), 0o600)
	up := []string{"compose", "-p", "hwtest", "-f", dir + "/compose.yaml", "-f", dir + "/test-ca.yaml"}
	do := func(args ...string) string { return m.command("docker", append(slices.Clone(up), args...)...) }
	t.Cleanup(func() { do("down", "-v") })
	do("up", "-d")

	disks := m.nextDisks(0)
	if !slices.Contains(disks, "/") || !slices.Contains(disks, "/home") || slices.ContainsFunc(disks, func(d string) bool { return strings.HasPrefix(d, "/host") }) {
		t.Errorf("disks %q\n%s", disks, do("logs"))
	}
	enrolls, pushes := m.hub.seen()
	if len(enrolls) != 1 || enrolls[0].Host.Hostname == "" || len(pushes) == 0 {
		t.Errorf("enrolls %+v", enrolls)
	}
	m.healthy(strings.TrimSpace(do("ps", "-q")))
	do("restart")
	m.nextDisks(m.pushCount())
	if enrolls, _ := m.hub.seen(); len(enrolls) != 1 {
		t.Errorf("enrolled again after a restart: %d", len(enrolls))
	}
	id := strings.TrimSpace(do("ps", "-q"))
	listing := m.command("sh", "-c", `docker cp "$0":/var/lib/hostwatch-agent - | tar -tvf - --numeric-owner`, id)
	if !strings.Contains(listing, "drwx------ 65532/65532") || !strings.Contains(listing, "-rw------- 65532/65532") {
		t.Errorf("volume:\n%s", listing)
	}
	if logs := do("logs"); strings.Contains(logs, "hwe_") {
		t.Errorf("token in the logs: %s", logs)
	}

	hostile := AgentCompose(m.hub.URL, "0.0.1\n    privileged: true", "x")
	write(t, dir+"/hostile.yaml", []byte(hostile), 0o600)
	if parsed := m.command("docker", "compose", "-f", dir+"/hostile.yaml", "config", "--format", "json"); strings.Contains(parsed, `"privileged": true`) {
		t.Errorf("the version added a key: %s", parsed)
	}

	script := dir + "/install.sh"
	write(t, script, []byte(InstallScript(m.hub.URL, "0.0.1")), 0o644)
	out, err := exec.Command("docker", "run", "--rm", "-v", script+":/install.sh:ro", "debian:stable-slim", "sh", "/install.sh", "--token", "x").CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 3 || !strings.Contains(string(out), "Docker") {
		t.Errorf("without systemd: %v %s", err, out)
	}
}
