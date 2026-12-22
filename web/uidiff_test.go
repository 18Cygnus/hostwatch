package web

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func repoCopy(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, tree := range []struct{ src, dst string }{
		{"static", "web/static"},
		{"../scripts", "scripts"},
	} {
		if err := os.CopyFS(filepath.Join(dir, tree.dst), os.DirFS(tree.src)); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"app.html", "PROTOTYPE.md", "CHANGES.md"} {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(dir, "web", name), string(data))
	}
	return dir
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func edit(t *testing.T, path, old, new string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), old) {
		t.Fatalf("%s lacks %q", path, old)
	}
	write(t, path, strings.Replace(string(data), old, new, 1))
}

func script(dir, name string, args ...string) (string, error) {
	cmd := exec.Command(filepath.Join(dir, "scripts", name), args...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestFR_HUB_11_UIDiffAcceptsRecordedHunksOnly(t *testing.T) {
	if out, err := script(repoCopy(t), "ui-diff"); err != nil {
		t.Fatalf("ui-diff on the checked-in tree: %v\n%s", err, out)
	}
	for name, change := range map[string]struct{ file, old, new string }{
		"script":        {"web/static/js/01-data.js", "const HOSTS", "var HOSTS"},
		"style":         {"web/static/css/app.css", ".brand{", ".brand {"},
		"binary script": {"web/static/js/01-data.js", "const HOSTS", "const\x00HOSTS"},
		"shell":         {"web/static/index.html", `<div class="app">`, `<div class="app" >`},
		"boot":          {"web/static/js/theme-boot.js", "window.TOKEN_KEYS", "window.TOKEN_KEYZ"},
		"script tag":    {"web/static/index.html", "js/app.js", "js/02-helpers.js"},
		"stale record":  {"web/CHANGES.md", "-  var css = '';", "-  var csx = '';"},
		"source":        {"web/app.html", "<title>hostwatch</title>", "<title>hostwatch </title>"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := repoCopy(t)
			edit(t, filepath.Join(dir, change.file), change.old, change.new)
			if out, err := script(dir, "ui-diff"); err == nil {
				t.Fatalf("ui-diff accepted an unrecorded change:\n%s", out)
			}
		})
	}
}

func TestNFR_15_GenSchemesReproducesSchemesCSS(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("scripts/gen-schemes needs node")
	}
	dir := repoCopy(t)
	if out, err := script(dir, "gen-schemes"); err != nil {
		t.Fatalf("gen-schemes: %v\n%s", err, out)
	}
	got, err := os.ReadFile(filepath.Join(dir, "web/static/css/schemes.css"))
	if err != nil {
		t.Fatal(err)
	}
	if want, err := os.ReadFile("static/css/schemes.css"); err != nil || string(got) != string(want) {
		t.Fatalf("static/css/schemes.css is not the output of scripts/gen-schemes: %v", err)
	}
}

func TestFR_HUB_11_ReimportIsOneCommand(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("scripts/gen-schemes needs node")
	}
	dir := repoCopy(t)
	if out, err := script(dir, "ui-import", filepath.Join(dir, "web/app.html")); err != nil {
		t.Fatalf("ui-import of the checked-in copy: %v\n%s", err, out)
	}
	bare := filepath.Join(t.TempDir(), "app.html")
	write(t, bare, "<!doctype html>\n")
	if out, err := script(dir, "ui-import", bare); err == nil {
		t.Fatalf("ui-import accepted a file without the prototype's blocks:\n%s", out)
	}
	if out, err := script(dir, "ui-diff"); err != nil {
		t.Fatalf("a failed ui-import changed web/: %v\n%s", err, out)
	}
	next := t.TempDir()
	app, err := os.ReadFile("app.html")
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(next, "app.html")
	write(t, source, string(app))
	edit(t, source, "<style>\n", "<style>\n.reimport{display:none}\n")
	edit(t, source, "/* ───────── Sidebar ───────── */", "/* ───────── Zebra crossing ───────── */\nconst ZEBRA = 1;\n\n/* ───────── Sidebar ───────── */")
	edit(t, source, "'#f6f6f7'", "'#f6f6f8'")
	if out, err := script(dir, "ui-import", source); err != nil {
		t.Fatalf("ui-import: %v\n%s", err, out)
	}
	if out, err := script(dir, "ui-diff"); err != nil {
		t.Fatalf("ui-diff after reimport: %v\n%s", err, out)
	}
	css, err := os.ReadFile(filepath.Join(dir, "web/static/css/schemes.css"))
	if err != nil || !strings.Contains(string(css), "--bg:#f6f6f8") {
		t.Fatalf("schemes.css was not regenerated: %v", err)
	}
}
