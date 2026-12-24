package deploy

import (
	"os"
	"regexp"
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
