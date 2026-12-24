package deploy

import (
	"crypto/tls"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

var setupCode = regexp.MustCompile(`setup_code\W+([0-9A-Z]{4}-[0-9A-Z]{4}-[0-9A-Z]{4})`)

func (m *machineTest) stdout(name string, args ...string) string {
	m.Helper()
	out, err := exec.Command(name, args...).Output()
	if err != nil || len(out) == 0 {
		m.Fatalf("%s %q: %d bytes on stdout: %v", name, args, len(out), err)
	}
	return string(out)
}

func (m *machineTest) eventually(within time.Duration, what string, ok func() error) {
	m.Helper()
	var err error
	for deadline := time.Now().Add(within); time.Now().Before(deadline); time.Sleep(500 * time.Millisecond) {
		if err = ok(); err == nil {
			return
		}
	}
	m.Fatalf("%s after %s: %v", what, within, err)
}

func TestFR_HUB_12_R0_07_HubUnitOnARealMachine(t *testing.T) {
	m := realMachine(t)
	const unit, service = "/etc/systemd/system/hostwatch-hub.service", "hostwatch-hub"
	for _, path := range []string{unit, "/etc/hostwatch", "/var/lib/hostwatch"} {
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("%s exists, this test only runs on a machine without a hub", path)
		}
	}
	m.Cleanup(func() {
		m.command("sh", "-c", "systemctl disable --now hostwatch-hub; rm -rf /etc/hostwatch /var/lib/hostwatch "+unit+
			" /usr/local/bin/hw; userdel hostwatch; systemctl daemon-reload")
	})
	unitSource := "systemd/hostwatch-hub.service"
	if dir := os.Getenv("HW_RELEASE_DIR"); dir != "" {
		unpacked := t.TempDir()
		m.command("tar", "-xzf", filepath.Join(dir, archiveName(os.Getenv("HW_IMAGE_VERSION"))), "-C", unpacked)
		unitSource = unpacked + "/hostwatch-hub.service"
		m.command("cmp", unitSource, "systemd/hostwatch-hub.service")
		m.command("install", "-m", "0755", unpacked+"/hw", "/usr/local/bin/hw")
	} else {
		write(t, "/usr/local/bin/hw", m.build("0.0.2"), 0o755)
	}
	m.command("useradd", "--system", "--home-dir", "/var/lib/hostwatch", "--shell", "/usr/sbin/nologin", "hostwatch")
	m.command("install", "-d", "-o", "hostwatch", "-g", "hostwatch", "-m", "0700", "/etc/hostwatch", "/var/lib/hostwatch")
	m.command("install", "-m", "0644", unitSource, unit)
	m.command("systemctl", "daemon-reload")
	m.command("systemctl", "enable", "--now", service)
	healthy := func() {
		m.eventually(20*time.Second, "not healthy", func() error {
			return runs("sudo", "-u", "hostwatch", "/usr/local/bin/hw", "healthcheck")
		})
	}
	healthy()

	show := func(property string) string {
		return strings.TrimSpace(m.command("systemctl", "show", "--value", "-p", property, service))
	}
	for property, want := range map[string]string{"User": "hostwatch", "UnitFileState": "enabled", "ActiveState": "active", "NoNewPrivileges": "yes", "ProtectSystem": "strict"} {
		if got := show(property); got != want {
			t.Errorf("%s = %q, want %q", property, got, want)
		}
	}
	if wanted := m.command("systemctl", "show", "--value", "-p", "WantedBy", service); !strings.Contains(wanted, "multi-user.target") {
		t.Errorf("a reboot would not start it: %q", wanted)
	}
	if open := m.command("find", "/etc/hostwatch", "/var/lib/hostwatch", "-type", "f", "!", "-perm", "0600"); open != "" {
		t.Errorf("readable by others: %s", open)
	}
	if got := m.command("stat", "-c", "%a %U %s", "/etc/hostwatch/master.key"); got != "600 hostwatch 32\n" {
		t.Errorf("master.key %q", got)
	}
	journal := func() string { return m.command("journalctl", "--no-pager", "-o", "cat", "-u", service) }
	if !setupCode.MatchString(journal()) {
		t.Errorf("no setup code in the journal:\n%s", journal())
	}
	t.Log(m.command("systemd-analyze", "security", "--no-pager", service))

	recoveryKey := func() string {
		return m.stdout("sudo", "-u", "hostwatch", "/usr/local/bin/hw", "master-key", "show")
	}
	key := recoveryKey()
	pid := show("MainPID")
	m.command("systemctl", "kill", "-s", "KILL", service)
	m.eventually(30*time.Second, "not restarted", func() error {
		if now := show("MainPID"); now == pid || now == "0" {
			return errors.New("main pid " + now)
		}
		return nil
	})
	healthy()
	m.command("systemctl", "stop", service)
	if result := show("Result"); result != "success" {
		t.Errorf("stop: %s\n%s", result, journal())
	}
	m.command("systemctl", "start", service)
	healthy()
	if recoveryKey() != key {
		t.Error("the master key changed across restarts")
	}
}

func TestFR_HUB_02_R0_05_HubDockerImageAndCompose(t *testing.T) {
	m := realMachine(t)
	image, version := m.image("hub", "hostwatch")
	dir := t.TempDir()
	rewritten := func(path string, oldNew ...string) []byte {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < len(oldNew); i += 2 {
			if strings.Count(string(data), oldNew[i]) != 1 {
				t.Fatalf("%s does not name %s once", path, oldNew[i])
			}
		}
		return []byte(strings.NewReplacer(oldNew...).Replace(string(data)))
	}
	write(t, filepath.Join(dir, "compose.yaml"), rewritten("docker/compose.hub.yaml", "ghcr.io/18cygnus/hostwatch:"+released(t), image,
		`"80:80"`, `"127.0.0.1:80:80"`, `"443:443"`, `"127.0.0.1:443:443"`), 0o644)
	write(t, filepath.Join(dir, "Caddyfile"), rewritten("docker/Caddyfile", "hub.example.net", "localhost"), 0o644)
	do := func(args ...string) string {
		return m.command("docker", append([]string{"compose", "-p", "hwhub", "-f", dir + "/compose.yaml"}, args...)...)
	}
	m.Cleanup(func() { do("down", "-v") })
	const origin = "https://localhost"
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	call := func(method, path, body string) (int, map[string]any, error) {
		req, err := http.NewRequest(method, origin+path, strings.NewReader(body))
		if err != nil {
			return 0, nil, err
		}
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			return 0, nil, err
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			return 0, nil, err
		}
		var out map[string]any
		return resp.StatusCode, out, json.Unmarshal(data, &out)
	}
	up := func() (hub string) {
		do("up", "-d")
		hub = strings.TrimSpace(do("ps", "-q", "hub"))
		m.healthy(hub)
		m.eventually(time.Minute, "caddy does not serve the hub", func() error {
			status, _, err := call("GET", "/healthz", "")
			if err == nil && status != http.StatusOK {
				err = errors.New(http.StatusText(status))
			}
			return err
		})
		return hub
	}
	setup := func() map[string]any {
		status, got, err := call("GET", "/api/v1/setup/status", "")
		if err != nil || status != http.StatusOK {
			t.Fatal(status, got, err)
		}
		return got
	}
	hub := up()
	if published := strings.TrimSpace(m.command("docker", "inspect", "-f", "{{len .HostConfig.PortBindings}}", hub)); published != "0" {
		t.Errorf("the hub publishes %s ports of its own", published)
	}
	if got := setup(); got["needs_setup"] != true || got["https"] != true || got["version"] != version {
		t.Fatalf("a new hub behind Caddy, which the hub must trust for HTTPS: %v", got)
	}
	code := setupCode.FindStringSubmatch(do("logs", "hub"))
	if code == nil {
		t.Fatal("no setup code:\n" + do("logs", "hub"))
	}
	body, err := json.Marshal(map[string]any{"setup_code": code[1], "recovery_key_saved": true, "email": "admin@example.test",
		"display_name": "Admin", "password": "not-a-real-password", "public_url": origin, "timezone": "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	if status, got, err := call("POST", "/api/v1/setup/bootstrap", string(body)); err != nil || status >= 300 {
		t.Fatalf("setup: %d %v %v", status, got, err)
	}
	recoveryKey := func() string {
		return m.stdout("docker", "compose", "-p", "hwhub", "-f", dir+"/compose.yaml", "exec", "-T", "hub", "/hw", "master-key", "show")
	}
	key := recoveryKey()
	for _, volume := range []string{"/var/lib/hostwatch", "/etc/hostwatch"} {
		listing := m.command("sh", "-c", `docker cp "$0":"$1" - | tar -tvf - --numeric-owner`, hub, volume)
		if !strings.Contains(listing, "drwx------ 65532/65532") || !strings.Contains(listing, "-rw------- 65532/65532") {
			t.Errorf("volume %s:\n%s", volume, listing)
		}
	}

	do("down")
	up()
	if got := setup(); got["needs_setup"] != false {
		t.Errorf("the hub forgot its admin after down and up: %v", got)
	}
	if recoveryKey() != key {
		t.Error("the master key changed across down and up")
	}
	if strings.Contains(do("logs", "hub"), "level=ERROR") {
		t.Error(do("logs"))
	}
}

func TestFR_AGENT_11_R0_03_ReleaseArchiveInstallsOnARealMachine(t *testing.T) {
	dir, version := os.Getenv("HW_RELEASE_DIR"), os.Getenv("HW_IMAGE_VERSION")
	if dir == "" {
		t.Skip("set HW_RELEASE_DIR and HW_IMAGE_VERSION to try the archives of a release build")
	}
	m := realMachine(t)
	for _, name := range []string{archiveName(version), "checksums.txt"} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		m.hub.files["/dl/"+name] = content(data)
	}
	m.hub.files["/"+version+"/install.sh"] = content([]byte(InstallScript(m.hub.URL, version)))
	m.bases[version] = m.hub.URL + "/dl"
	m.Cleanup(func() { _, _ = m.install(version, "sh", "--uninstall", "--purge") })
	m.mustInstall(version, "sh", "--token", "hwe_TESTSECRET")
	if got := m.command("/usr/local/bin/hw", "--version"); got != "hw "+version+" protocol_version=1\n" {
		t.Errorf("installed %q", got)
	}
	if enrolls, _ := m.hub.seen(); len(enrolls) != 1 || enrolls[0].AgentVersion != version {
		t.Errorf("enrolls %+v", enrolls)
	}
}

func runs(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, out)
	}
	return nil
}
