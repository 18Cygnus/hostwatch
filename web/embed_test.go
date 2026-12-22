package web

import (
	"bytes"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

const csp = "default-src 'none'; script-src 'self'; style-src 'self'; style-src-attr 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'; object-src 'none'"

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
	if unused := slices.DeleteFunc(slices.Clone(got), func(name string) bool { return !strings.HasPrefix(name, "assets/") }); len(unused) > 0 {
		t.Errorf("assets the prototype does not use are embedded: %q", unused)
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

func handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/", http.FileServerFS(FS))
	mux.HandleFunc("GET /js/app.js", func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "app.js", time.Time{}, bytes.NewReader(AppJS()))
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", csp)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		mux.ServeHTTP(w, r)
	})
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
	got := httptest.NewRecorder()
	handler().ServeHTTP(got, httptest.NewRequest(http.MethodGet, "/js/app.js", nil))
	if kind := got.Header().Get("Content-Type"); !strings.HasPrefix(kind, "text/javascript") {
		t.Errorf("Content-Type %q", kind)
	}
	if got.Body.String() != want {
		t.Fatalf("js/app.js has %d bytes, the prototype script %d", got.Body.Len(), len(want))
	}
}

func TestServeEmbeddedUI(t *testing.T) {
	addr := os.Getenv("HOSTWATCH_UI_ADDR")
	if addr == "" {
		t.Skip("set HOSTWATCH_UI_ADDR to serve the embedded UI to Playwright")
	}
	t.Fatal(http.ListenAndServe(addr, handler()))
}
