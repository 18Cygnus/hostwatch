package cli

import (
	"bytes"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func hw(args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	code := Run(args, &out, &errb)
	return code, out.String(), errb.String()
}

func healthServer(t *testing.T, status int, delay time.Duration) string {
	t.Helper()
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" || r.Method != http.MethodGet {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		select {
		case <-time.After(delay):
		case <-release:
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) })
	return server.URL
}

func TestFR_HUB_02_R0_06_HealthcheckExitCodeFollowsTheHub(t *testing.T) {
	gone := healthServer(t, http.StatusOK, 0)
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	for name, c := range map[string]struct {
		url  string
		code int
		says string
	}{
		"healthy":     {gone + "/healthz", 0, ""},
		"unhealthy":   {healthServer(t, http.StatusServiceUnavailable, 0) + "/healthz", 1, "503"},
		"not found":   {gone + "/nothing", 1, "404"},
		"down":        {closed.URL + "/healthz", 1, "connection refused"},
		"not a URL":   {"::", 1, "hw healthcheck:"},
		"other state": {healthServer(t, http.StatusNoContent, 0) + "/healthz", 1, "204"},
	} {
		code, out, errb := hw("healthcheck", "--url", c.url)
		if code != c.code || out != "" || !strings.Contains(errb, c.says) || (c.code == 0 && errb != "") {
			t.Errorf("%s: exit %d, stdout %q, stderr %q", name, code, out, errb)
		}
	}
}

func TestFR_HUB_02_R0_06_HealthcheckFollowsNoRedirect(t *testing.T) {
	var asked atomic.Int32
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked.Add(1) }))
	t.Cleanup(elsewhere.Close)
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+"/healthz", http.StatusFound)
	}))
	t.Cleanup(hub.Close)
	code, _, errb := hw("healthcheck", "--url", hub.URL+"/healthz")
	if code != 1 || !strings.Contains(errb, "302") || asked.Load() != 0 {
		t.Errorf("exit %d, %d requests to the other host: %s", code, asked.Load(), errb)
	}
}

func TestFR_HUB_02_R0_06_HealthcheckGivesUpOnASlowHubBeforeDockerDoes(t *testing.T) {
	url := healthServer(t, http.StatusOK, time.Minute) + "/healthz"
	start := time.Now()
	code, _, errb := hw("healthcheck", "--url", url)
	if took := time.Since(start); code != 1 || took < 2*time.Second || took > 4500*time.Millisecond {
		t.Fatalf("exit %d after %s: %s", code, took, errb)
	}
}

func TestFR_HUB_02_R0_06_HealthcheckFindsThePortOfTheListenAddress(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	server.Listener.Close()
	server.Listener = listener
	server.Start()
	t.Cleanup(server.Close)
	_, port, _ := net.SplitHostPort(listener.Addr().String())

	dir := t.TempDir()
	t.Setenv("HOSTWATCH_CONFIG_DIR", dir)
	if err := os.WriteFile(filepath.Join(dir, "hub.toml"), []byte("listen = \"0.0.0.0:"+port+"\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, errb := hw("healthcheck"); code != 0 {
		t.Errorf("from hub.toml: exit %d %s", code, errb)
	}
	t.Setenv("HOSTWATCH_LISTEN", "0.0.0.0:1")
	if code, _, errb := hw("healthcheck"); code != 1 || !strings.Contains(errb, "127.0.0.1:1/healthz") {
		t.Errorf("env wins over hub.toml: exit %d %s", code, errb)
	}
}

func TestFR_HUB_02_R0_06_HealthcheckWithoutAReadableConfigNamesTheFlag(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOSTWATCH_CONFIG_DIR", dir)
	if err := os.WriteFile(filepath.Join(dir, "hub.toml"), []byte("listen = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, errb := hw("healthcheck"); code != 1 || !strings.Contains(errb, "--url") {
		t.Errorf("exit %d %s", code, errb)
	}
	if code, _, _ := hw("healthcheck", "--url", healthServer(t, http.StatusOK, 0)+"/healthz"); code != 0 {
		t.Errorf("--url still reads hub.toml: exit %d", code)
	}
}

func TestFR_HUB_02_R0_06_HealthcheckUsage(t *testing.T) {
	if code, out, errb := hw("healthcheck", "--help"); code != 0 || errb != "" || !strings.Contains(out, "--url") {
		t.Errorf("help: exit %d %q %q", code, out, errb)
	}
	for _, args := range [][]string{{"--nope"}, {"extra"}, {"--url"}} {
		if code, out, errb := hw(append([]string{"healthcheck"}, args...)...); code != 2 || out != "" || !strings.Contains(errb, "usage: hw healthcheck") {
			t.Errorf("%q: exit %d %q %q", args, code, out, errb)
		}
	}
}
