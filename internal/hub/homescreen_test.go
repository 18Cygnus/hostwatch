package hub

import (
	"io/fs"
	"strings"
	"testing"

	"github.com/18cygnus/hostwatch/web"
)

func TestFR_HUB_11_NFR_15_HomeScreenFilesNeedNoSession(t *testing.T) {
	o, logs := options(t)
	o.UI, o.AppJS = web.FS, web.AppJS
	r := serveHub(t, o)
	check := func(when string) {
		t.Helper()
		for name, kind := range map[string]string{
			"apple-touch-icon.png": "image/png", "icon-192.png": "image/png", "icon-512.png": "image/png",
			"icon-maskable-512.png": "image/png", "manifest.json": "application/json",
		} {
			file, err := fs.ReadFile(web.FS, name)
			if err != nil {
				t.Fatal(err)
			}
			got := send(t, r, "GET", "/"+name, "", nil)
			h := got.header
			if got.status != 200 || got.raw != string(file) || h.Get("Content-Type") != kind || h.Get("Cache-Control") != "no-cache" || h.Get("Set-Cookie") != "" {
				t.Errorf("%s, %s: %d %v", when, name, got.status, h)
			}
			if !strings.Contains(h.Get("Content-Security-Policy"), "; manifest-src 'self';") {
				t.Errorf("%s, %s: a browser may not load the manifest under %q", when, name, h.Get("Content-Security-Policy"))
			}
		}
	}
	check("before setup")
	codes := setupCodes(logs)
	if len(codes) != 1 {
		t.Fatal(logs.String())
	}
	if got := send(t, r, "POST", "/api/v1/setup/bootstrap", adminBody(codes[0], r.url), nil); got.status != 201 && got.status != 200 {
		t.Fatal(got.status, got.raw)
	}
	check("set up, signed out")
}
