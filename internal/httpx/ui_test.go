package httpx

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

var uiFS = fstest.MapFS{
	"index.html":        {Data: []byte("<!doctype html><title>hostwatch</title>")},
	"css/app.css":       {Data: []byte("body{}")},
	"fonts/Geist.woff2": {Data: []byte("wOF2....")},
	"js/theme-boot.js":  {Data: []byte("boot()")},
}

func appJS() []byte { return []byte("app()") }

func TestFR_HUB_11_H1_13_AssetsHeadersAndRevalidation(t *testing.T) {
	ui := UI(uiFS, appJS)
	for path, c := range map[string]struct{ body, contentType, cache string }{
		"/":                  {"<!doctype html><title>hostwatch</title>", "text/html; charset=utf-8", "no-cache"},
		"/index.html":        {"<!doctype html><title>hostwatch</title>", "text/html; charset=utf-8", "no-cache"},
		"/css/app.css":       {"body{}", "text/css; charset=utf-8", "no-cache"},
		"/js/app.js":         {"app()", "text/javascript; charset=utf-8", "no-cache"},
		"/js/theme-boot.js":  {"boot()", "text/javascript; charset=utf-8", "no-cache"},
		"/fonts/Geist.woff2": {"wOF2....", "font/woff2", "public, max-age=31536000, immutable"},
	} {
		w := serve(ui, httptest.NewRequest("GET", path, nil))
		etag := w.Header().Get("ETag")
		if w.Code != 200 || w.Body.String() != c.body || w.Header().Get("Content-Type") != c.contentType || w.Header().Get("Cache-Control") != c.cache || len(etag) < 10 {
			t.Errorf("%s: %d %v %q", path, w.Code, w.Header(), w.Body)
			continue
		}
		for inm, want := range map[string]int{etag: 304, `"other", ` + etag: 304, `"other"`: 200} {
			r := httptest.NewRequest("GET", path, nil)
			r.Header.Set("If-None-Match", inm)
			if got := serve(ui, r); got.Code != want || (want == 304 && got.Body.Len() != 0) {
				t.Errorf("%s If-None-Match %s: %d", path, inm, got.Code)
			}
		}
		head := serve(ui, httptest.NewRequest("HEAD", path, nil))
		if head.Code != 200 || head.Header().Get("ETag") != etag {
			t.Errorf("%s HEAD: %d %v", path, head.Code, head.Header())
		}
	}
}

func TestFR_HUB_11_H1_13_UnknownPathsAndTraversal(t *testing.T) {
	ui := UI(uiFS, appJS)
	for path, want := range map[string]int{
		"/invite": 200, "/some/client/route": 200, "/js": 200, "/..": 200, "/../../etc/passwd": 200,
		"/missing.js": 404, "/install.sh": 404, "/../../../etc/hostwatch/master.key": 404, "/%2e%2e/%2e%2e/go.mod": 404, "/..\\..\\go.mod": 404,
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.URL.Path = strings.ReplaceAll(path, "%2e", ".")
		w := serve(ui, r)
		if w.Code != want || (want == 200 && !strings.HasPrefix(w.Body.String(), "<!doctype html>")) {
			t.Errorf("%s: %d %q", path, w.Code, w.Body)
		}
	}
	w := serve(ui, httptest.NewRequest("POST", "/", nil))
	if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "GET, HEAD" {
		t.Errorf("POST /: %d %v", w.Code, w.Header())
	}
	var none fs.FS
	if w := serve(UI(none, nil), httptest.NewRequest("GET", "/", nil)); w.Code != 404 {
		t.Errorf("hub without a UI: %d", w.Code)
	}
}

type countingFS struct {
	fstest.MapFS
	opens *int
}

func (c countingFS) Open(name string) (fs.File, error) {
	*c.opens++
	return c.MapFS.Open(name)
}

func (c countingFS) ReadFile(name string) ([]byte, error) {
	*c.opens++
	return c.MapFS.ReadFile(name)
}

func TestFR_HUB_11_H1_13_AssetsAreReadAndHashedOnce(t *testing.T) {
	opens, joins := 0, 0
	ui := UI(countingFS{uiFS, &opens}, func() []byte { joins++; return appJS() })
	before := opens
	for range 3 {
		for _, path := range []string{"/", "/js/app.js", "/css/app.css", "/invite", "/missing.js"} {
			serve(ui, httptest.NewRequest("GET", path, nil))
		}
	}
	if opens != before || joins != 1 {
		t.Fatalf("%d reads while serving, app.js joined %d times", opens-before, joins)
	}
}
