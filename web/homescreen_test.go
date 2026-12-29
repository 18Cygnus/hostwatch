package web

import (
	"encoding/json"
	"image"
	"image/png"
	"math"
	"slices"
	"strings"
	"testing"
)

var homeIcons = map[string]int{"/apple-touch-icon.png": 180, "/icon-192.png": 192, "/icon-512.png": 512, "/icon-maskable-512.png": 512}

func TestFR_HUB_11_HomeScreenIconsAreSizedAndOpaque(t *testing.T) {
	for target, side := range homeIcons {
		got := get(target)
		if h := got.Header(); got.Code != 200 || h.Get("Content-Type") != "image/png" || h.Get("Cache-Control") != "no-cache" || h.Get("ETag") == "" {
			t.Errorf("%s: %d %v", target, got.Code, h)
			continue
		}
		icon, err := png.Decode(got.Body)
		if err != nil {
			t.Errorf("%s: %v", target, err)
			continue
		}
		if icon.Bounds() != image.Rect(0, 0, side, side) {
			t.Errorf("%s is %v, want %d px square", target, icon.Bounds(), side)
		}
		if !icon.(interface{ Opaque() bool }).Opaque() {
			t.Errorf("%s has transparent pixels, which a phone fills with a colour of its own", target)
		}
	}
}

func TestFR_HUB_11_MaskableIconKeepsTheMarkInTheSafeZone(t *testing.T) {
	reach := func(target string) float64 {
		icon, err := png.Decode(get(target).Body)
		if err != nil {
			t.Fatalf("%s: %v", target, err)
		}
		side, far := icon.Bounds().Dx(), 0.0
		for y := range side {
			for x := range side {
				if r, g, _, _ := icon.At(x, y).RGBA(); int(g)-int(r) > 0x4000 {
					far = max(far, math.Hypot(float64(2*x+1-side), float64(2*y+1-side))/float64(2*side))
				}
			}
		}
		return far
	}
	if any, maskable := reach("/icon-512.png"), reach("/icon-maskable-512.png"); maskable == 0 || maskable > 0.4 || any <= 0.4 {
		t.Errorf("the mark reaches %.3f of the side in the maskable icon, want at most 0.4, and %.3f in the plain one, want more", maskable, any)
	}
}

func TestFR_HUB_11_ManifestNamesTheAppAndItsIcons(t *testing.T) {
	got := get("/manifest.json")
	if h := got.Header(); got.Code != 200 || h.Get("Content-Type") != "application/json" || h.Get("Cache-Control") != "no-cache" || h.Get("ETag") == "" {
		t.Fatalf("%d %v", got.Code, h)
	}
	type icon struct{ Src, Sizes, Type, Purpose string }
	var manifest struct {
		ID, Name, Display string
		ShortName         string `json:"short_name"`
		StartURL          string `json:"start_url"`
		Icons             []icon
	}
	if err := json.Unmarshal(got.Body.Bytes(), &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.ID != "/" || manifest.StartURL != "/" || manifest.Name != "hostwatch" || manifest.ShortName != "hostwatch" {
		t.Errorf("%+v", manifest)
	}
	if manifest.Display != "minimal-ui" {
		t.Errorf("display %q: a Home Screen app of an iPhone cannot leave a downloaded file, so it must not ask for standalone", manifest.Display)
	}
	want := []icon{
		{"/icon-192.png", "192x192", "image/png", "any"},
		{"/icon-512.png", "512x512", "image/png", "any"},
		{"/icon-maskable-512.png", "512x512", "image/png", "maskable"},
	}
	if !slices.Equal(manifest.Icons, want) {
		t.Errorf("icons %+v", manifest.Icons)
	}
}

func TestFR_HUB_11_PageOffersTheHomeScreenFiles(t *testing.T) {
	page := get("/invite").Body.String()
	for _, tag := range []string{
		`<link rel="apple-touch-icon" sizes="180x180" href="/apple-touch-icon.png">`,
		`<link rel="manifest" href="/manifest.json">`,
		`<meta name="apple-mobile-web-app-title" content="hostwatch">`,
	} {
		if !strings.Contains(page, tag) {
			t.Errorf("index.html lacks %s", tag)
		}
	}
	if strings.Contains(page, "web-app-capable") {
		t.Error("index.html asks for standalone with a meta tag, past the manifest")
	}
}
