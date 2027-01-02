package web

import (
	"crypto/sha256"
	"embed"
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
	if loaded != 9 {
		t.Fatalf("index.html references %d assets, want 9", loaded)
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

var demoMarks = []string{"103.28.14.21", "tokokita.id/health'", "Caddy edge proxy", "Dimas P.", "Jakarta · Biznet Gio", "13 * 3600 + 55 * 60 + 2", "+1.2% a day", "Deploy v2.31.0", "hwe_DEMO"}

func TestFR_UI_01_ReleaseBuildCarriesNoDemoData(t *testing.T) {
	if devScripts != (embed.FS{}) {
		t.Skip("this is a dev build")
	}
	got := get("/js/app.js")
	if kind := got.Header().Get("Content-Type"); !strings.HasPrefix(kind, "text/javascript") {
		t.Errorf("Content-Type %q", kind)
	}
	for _, mark := range demoMarks {
		if strings.Contains(got.Body.String(), mark) {
			t.Errorf("app.js of a release build contains %q", mark)
		}
	}
}

func TestARY126_TheSharedWorkerIsNamedByWhatItRuns(t *testing.T) {
	sum := sha256.Sum256([]byte(get("/js/api/stream.js").Body.String() + get("/js/stream-worker.js").Body.String()))
	url := fmt.Sprintf("/js/stream-worker.js?%x", sum[:8])
	if want := "const STREAM_WORKER = '" + url + "';"; !strings.HasPrefix(get("/js/app.js").Body.String(), want) {
		t.Errorf("app.js does not start with %q", want)
	}
	if got := get(url).Code; got != http.StatusOK {
		t.Errorf("%s: %d", url, got)
	}
}
