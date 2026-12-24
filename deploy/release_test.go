package deploy

import (
	"os"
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
	return string(m[1])
}

func TestNFR_12_R0_01_DocsAndComposeNameTheNewestRelease(t *testing.T) {
	want := released(t)
	versions := regexp.MustCompile(`\b\d+\.\d+\.\d+-alpha\.\d+\b`)
	for _, file := range []string{"docker/compose.hub.yaml", "../README.md"} {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		found := versions.FindAllString(string(data), -1)
		if len(found) == 0 {
			t.Errorf("%s names no version", file)
		}
		for _, got := range found {
			if got != want {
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
	for _, from := range []string{"../README.md", "../docs/deploy/hub.md", "../docs/deploy/agent.md"} {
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
