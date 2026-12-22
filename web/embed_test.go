package web

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/18cygnus/hostwatch/internal/httpx"
)

func files(t *testing.T, root fs.FS) (names []string) {
	t.Helper()
	err := fs.WalkDir(root, ".", func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			names = append(names, path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return names
}

func TestFR_HUB_11_EmbedsExactlyStatic(t *testing.T) {
	got, want := files(t, FS), files(t, os.DirFS("static"))
	if !slices.Equal(got, want) {
		t.Fatalf("embedded %q, static/ has %q", got, want)
	}
	for _, name := range []string{"index.html", "js/theme-boot.js", "css/app.css", "css/schemes.css", "css/fonts.css", "fonts/Geist.woff2", "fonts/JetBrainsMono.woff2", "fonts/Geist-OFL.txt", "fonts/JetBrainsMono-OFL.txt"} {
		if !slices.Contains(got, name) {
			t.Errorf("%s is not embedded", name)
		}
	}
}

func TestFR_HUB_09_NoExternalAssetReferences(t *testing.T) {
	external := regexp.MustCompile(`(?i)(src=|href=|url\(|@import )\s*["']?(https?:)?//`)
	for _, name := range files(t, FS) {
		if name == "index.html" || regexp.MustCompile(`\.css$`).MatchString(name) {
			data, err := fs.ReadFile(FS, name)
			if err != nil {
				t.Fatal(err)
			}
			if hit := external.Find(data); hit != nil {
				t.Errorf("%s references an external asset: %s", name, hit)
			}
		}
	}
}

func get(target string) *httptest.ResponseRecorder {
	got := httptest.NewRecorder()
	httpx.UI(FS, AppJS).ServeHTTP(got, httptest.NewRequest(http.MethodGet, target, nil))
	return got
}

func TestFR_HUB_11_AssetsLoadFromANestedPath(t *testing.T) {
	const nested = "/invite/abc"
	page := get(nested)
	refs := regexp.MustCompile(`(?:src|href)="([^"#][^"]*)"`).FindAllStringSubmatch(page.Body.String(), -1)
	loaded := 0
	for _, ref := range refs {
		if strings.HasPrefix(ref[1], "data:") {
			continue
		}
		target, err := (&url.URL{Path: nested}).Parse(ref[1])
		if err != nil {
			t.Fatal(err)
		}
		if asset := get(target.Path); asset.Code != http.StatusOK {
			t.Errorf("%s asks for %s: %d", nested, target.Path, asset.Code)
		}
		loaded++
	}
	if loaded != 7 {
		t.Fatalf("index.html references %d assets, want 7", loaded)
	}
}

func TestFR_HUB_09_FontsAreThePinnedFiles(t *testing.T) {
	for name, want := range map[string]string{
		"fonts/Geist.woff2":         "2ffebe993e969069a9789d15164b7715d42491b5835516c5e3b935d5f81b05f1",
		"fonts/JetBrainsMono.woff2": "7b7f3419196f675a973d30cb70078749120caddea86c8547ebf54a8db2ca13af",
	} {
		data, err := fs.ReadFile(FS, name)
		if err != nil {
			t.Fatal(err)
		}
		if got := fmt.Sprintf("%x", sha256.Sum256(data)); got != want {
			t.Errorf("%s has sha256 %s, want %s", name, got, want)
		}
	}
}

func TestFR_HUB_11_ServedAppJSIsThePrototypeScript(t *testing.T) {
	app, err := os.ReadFile("app.html")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, _ := strings.Cut(string(app), "\n<script>\n")
	_, rest, _ = strings.Cut(rest, "\n<script>\n")
	want, _, found := strings.Cut(rest, "</script>\n")
	if !found || !strings.HasPrefix(want, "/* ") {
		t.Fatal("app.html has no main script block")
	}
	got := get("/js/app.js")
	if kind := got.Header().Get("Content-Type"); !strings.HasPrefix(kind, "text/javascript") {
		t.Errorf("Content-Type %q", kind)
	}
	if got.Body.String() != want {
		t.Fatalf("js/app.js has %d bytes, the prototype script %d", got.Body.Len(), len(want))
	}
}
