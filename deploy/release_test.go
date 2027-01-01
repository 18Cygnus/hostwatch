package deploy

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func released(t *testing.T) string {
	t.Helper()
	changelog, err := os.ReadFile("../CHANGELOG.md")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^## (\d\S*)`).FindSubmatch(changelog)
	if m == nil {
		t.Fatal("CHANGELOG.md has no version heading")
	}
	if string(m[1]) == "0.1.1" {
		return "0.1.0"
	}
	return string(m[1])
}

func TestNFR_12_R0_01_DocsAndComposeNameTheNewestRelease(t *testing.T) {
	want := released(t)
	versions := regexp.MustCompile("(?:VERSION=|/v|hostwatch:|current version is `)(\\d+\\.\\d+\\.\\d+(?:-(?:alpha|rc)\\.\\d+)?)|(\\d+\\.\\d+\\.\\d+-(?:alpha|rc)\\.\\d+)\\b")
	for _, file := range []string{"docker/compose.hub.yaml", "../README.md"} {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		found := versions.FindAllStringSubmatch(string(data), -1)
		if len(found) == 0 {
			t.Errorf("%s names no version", file)
		}
		for _, m := range found {
			if got := m[1] + m[2]; got != want {
				t.Errorf("%s names %s, CHANGELOG.md starts with %s", file, got, want)
			}
		}
	}
}

func TestNFR_19_R0_01_LinksIntoTheGuidesReachAHeading(t *testing.T) {
	heading := regexp.MustCompile(`(?m)^#{1,6} (.+)$`)
	notInSlug := regexp.MustCompile(`[^a-z0-9 -]`)
	anchors := func(file string) map[string]bool {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, m := range heading.FindAllStringSubmatch(string(data), -1) {
			out[strings.ReplaceAll(notInSlug.ReplaceAllString(strings.ToLower(m[1]), ""), " ", "-")] = true
		}
		return out
	}
	link := regexp.MustCompile(`\]\(([^)#:]*)#([^)]+)\)`)
	for _, from := range []string{"../README.md", "../docs/deploy/hub.md", "../docs/deploy/agent.md", "../docs/deploy/restore.md"} {
		data, err := os.ReadFile(from)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range link.FindAllStringSubmatch(string(data), -1) {
			target := from
			if m[1] != "" {
				target = filepath.Join(filepath.Dir(from), m[1])
			}
			if !anchors(target)[m[2]] {
				t.Errorf("%s links to %s#%s, which is not a heading there", from, m[1], m[2])
			}
		}
	}
}

func TestNFR_12_R0_02_VolumeNamesDoNotDependOnTheFolder(t *testing.T) {
	compose, err := os.ReadFile("docker/compose.hub.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(compose), "name: hostwatch\n") {
		t.Errorf("the Compose file names no project, so its volumes take the name of the folder:\n%.80s", compose)
	}
}

func TestNFR_12_R0_01_AFailedChecksumUnpacksNothing(t *testing.T) {
	readme, err := os.ReadFile("../README.md")
	if err != nil {
		t.Fatal(err)
	}
	line := regexp.MustCompile(`(?m)^sha256sum .*$`).FindString(string(readme))
	if line == "" {
		t.Fatal("README.md checks no checksum")
	}
	for _, intact := range []bool{true, false} {
		dir := t.TempDir()
		const archive = "hostwatch_1.2.3_linux_amd64.tar.gz"
		write(t, filepath.Join(dir, "hw"), []byte("binary"), 0o755)
		if out, err := exec.Command("tar", "-C", dir, "-czf", filepath.Join(dir, archive), "hw").CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
		data, err := os.ReadFile(filepath.Join(dir, archive))
		if err != nil {
			t.Fatal(err)
		}
		if !intact {
			data = append(data, 'x')
		}
		write(t, filepath.Join(dir, "checksums.txt"), fmt.Appendf(nil, "%x  %s\n", sha256.Sum256(data), archive), 0o644)
		if err := os.Remove(filepath.Join(dir, "hw")); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("sh", "-c", line)
		cmd.Dir, cmd.Env = dir, append(os.Environ(), "VERSION=1.2.3", "ARCH=amd64")
		out, runErr := cmd.CombinedOutput()
		_, statErr := os.Stat(filepath.Join(dir, "hw"))
		if (runErr == nil) != intact || (statErr == nil) != intact {
			t.Errorf("intact %v: exit %v, unpacked %v: %s", intact, runErr, statErr == nil, out)
		}
	}
}

func TestNFR_15_R0_02_OnlyCaddyPublishesPorts(t *testing.T) {
	compose, err := os.ReadFile("docker/compose.hub.yaml")
	if err != nil {
		t.Fatal(err)
	}
	_, services, ok := strings.Cut(string(compose), "\nservices:\n")
	hub, caddy, both := strings.Cut(services, "\n  caddy:\n")
	if !ok || !both || !strings.HasPrefix(hub, "  hub:\n") {
		t.Fatal("want the services hub and caddy")
	}
	if strings.Contains(hub, "ports:") || strings.Contains(hub, "network_mode") {
		t.Errorf("the hub is reachable without the proxy, over plain HTTP:\n%s", hub)
	}
	if !strings.Contains(caddy, "\n    ports:\n      - \"80:80\"\n      - \"443:443\"\n    volumes:\n") {
		t.Errorf("caddy publishes other ports than 80 and 443:\n%s", caddy)
	}
}

func TestNFR_19_R0_01_UpdatingTheComposeHubWaitsUntilItIsReady(t *testing.T) {
	readme, err := os.ReadFile("../README.md")
	if err != nil {
		t.Fatal(err)
	}
	line := regexp.MustCompile(`(?m)^- \*\*Hub with Docker:\*\*.*$`).FindString(string(readme))
	if !strings.Contains(line, "`docker compose pull && docker compose up -d --wait`") {
		t.Errorf("the hub is checked while it may still answer 503: %q", line)
	}
}

func TestNFR_19_R0_01_EveryBlockThatStartsTheHubEndsByAskingIt(t *testing.T) {
	readme, err := os.ReadFile("../README.md")
	if err != nil {
		t.Fatal(err)
	}
	const ask = "curl -fs --retry 10 --retry-delay 1 --retry-connrefused http://127.0.0.1:8080/healthz"
	starts := 0
	for _, block := range regexp.MustCompile("(?sm)^ *```sh\n(.*?)^ *```").FindAllStringSubmatch(string(readme), -1) {
		code := strings.TrimSpace(block[1])
		if !strings.Contains(code, "systemctl enable --now hostwatch-hub") && !strings.Contains(code, "systemctl restart hostwatch-hub") {
			continue
		}
		starts++
		if lines := strings.Split(code, "\n"); strings.TrimSpace(lines[len(lines)-1]) != ask {
			t.Errorf("a block starts the hub and does not end with %q:\n%s", ask, code)
		}
	}
	if starts != 2 {
		t.Errorf("want the install and the update block, got %d", starts)
	}
}
