package archtest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestNFR_12_R0_03_EveryDependencyShipsItsLicense(t *testing.T) {
	script, err := filepath.Abs("../../scripts/release-notices")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, body := range map[string]string{
		"go.mod":                        "module example.test/app\n\ngo 1.27\n\nrequire example.test/dep v0.0.0\n\nreplace example.test/dep => ./dep\n",
		"main.go":                       "package main\n\nimport \"example.test/dep\"\n\nfunc main() { dep.F() }\n",
		"dep/go.mod":                    "module example.test/dep\n\ngo 1.27\n",
		"dep/dep.go":                    "package dep\n\nfunc F() {}\n",
		"dep/LICENSE":                   "the license of dep\n",
		"dep/NOTICE":                    "the notice of dep\n",
		"web/static/fonts/Face-OFL.txt": "the license of a font\n",
		"web/static/Lucide-LICENSE.txt": "the license of the icons\n",
	} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run := func(name string, args ...string) (string, error) {
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=", "GOTOOLCHAIN=local")
		out, err := cmd.Output()
		return string(out), err
	}
	if out, err := run("go", "build", "-o", "app", "."); err != nil {
		t.Fatal(out, err)
	}
	out, err := run(script, "app")
	for _, want := range []string{"the license of dep", "the notice of dep", "the license of a font", "the license of the icons", "example.test/dep v0.0.0", "The Go Authors"} {
		if err != nil || !strings.Contains(out, want) {
			t.Errorf("notices lack %q: %v\n%s", want, err, out)
		}
	}
	if _, err := run(script, "no-such-binary"); err == nil {
		t.Error("a binary that cannot be read gives notices")
	}
	if err := os.Remove(filepath.Join(dir, "dep/LICENSE")); err != nil {
		t.Fatal(err)
	}
	if out, err := run(script, "app"); err == nil {
		t.Errorf("a dependency without a license does not stop the build:\n%s", out)
	}
}

func TestNFR_20_R0_Q7_TheIconNoticeCoversLucideAndItsFeatherIcons(t *testing.T) {
	notice := repoFile(t, "web/static/Lucide-LICENSE.txt")
	for _, want := range []string{"ISC License", "Lucide Icons and Contributors", "corner-down-right", "corner-up-left", "The MIT License (MIT)", "Cole Bemis"} {
		if !strings.Contains(notice, want) {
			t.Errorf("the notice lacks %q", want)
		}
	}
}
