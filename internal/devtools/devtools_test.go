//go:build dev

package devtools

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	neturl "net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/agent/client"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/config"
	"github.com/18cygnus/hostwatch/internal/hub"
	"github.com/18cygnus/hostwatch/internal/proto"
	"github.com/18cygnus/hostwatch/internal/version"
	"github.com/18cygnus/hostwatch/web"
)

const (
	devEmail    = "dev@example.test"
	devPassword = "TESTTESTTEST-not-a-secret"
)

type setupCodes struct {
	slog.Handler
	code  chan string
	ready chan struct{}
}

func (s setupCodes) Enabled(context.Context, slog.Level) bool { return true }

func (s setupCodes) Handle(_ context.Context, r slog.Record) error {
	if r.Message == "ready" {
		close(s.ready)
	}
	r.Attrs(func(a slog.Attr) bool {
		if a.Key == "setup_code" {
			s.code <- a.Value.String()
		}
		return true
	})
	return nil
}

func startHub(t *testing.T) (url, setupCode string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	address, done := make(chan string, 1), make(chan error, 1)
	log := setupCodes{slog.DiscardHandler, make(chan string, 1), make(chan struct{})}
	options := hub.Options{
		Config: config.Hub{Listen: "127.0.0.1:0", DataDir: t.TempDir(), ConfigDir: t.TempDir(), DBReaders: 2},
		Log:    slog.New(log), UI: web.FS, AppJS: web.AppJS,
		Listening: func(l net.Listener) { address <- l.Addr().String() },
	}
	go func() { done <- hub.Run(ctx, options) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	select {
	case <-log.ready:
	case err := <-done:
		t.Fatal(err)
	}
	return "http://" + <-address, <-log.code
}

func invoke(t *testing.T, ctx context.Context, args ...string) (int, map[string]any, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := command(ctx, args, &stdout, &stderr)
	summary := map[string]any{}
	if out := stdout.String(); out != "" {
		if strings.Count(out, "\n") != 1 || json.Unmarshal([]byte(out), &summary) != nil {
			t.Fatalf("stdout is not one line of JSON: %q", out)
		}
	}
	return code, summary, stderr.String()
}

func seed(t *testing.T, url string, more ...string) (map[string]any, string) {
	t.Helper()
	code, summary, stderr := invoke(t, t.Context(), append([]string{"seed", "--hub", url, "--email", devEmail, "--password", devPassword}, more...)...)
	if code != 0 {
		t.Fatalf("seed exited %d: %s", code, stderr)
	}
	return summary, stderr
}

type hostView struct {
	ID       string
	Name     string
	Role     *string
	Status   string
	Group    struct{ Name string }
	Presence struct {
		State       string
		ClockSkewed bool `json:"clock_skewed"`
		Interval    int  `json:"reported_interval_seconds"`
	}
	Latest *struct {
		DiskUsedPct float64 `json:"disk_used_pct"`
	}
}

func signIn(t *testing.T, url string) *session {
	t.Helper()
	s, err := newSession(url)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.signIn(t.Context(), devEmail, devPassword, ""); err != nil {
		t.Fatal(err)
	}
	return s
}

func hostsByName(t *testing.T, s *session) map[string]hostView {
	t.Helper()
	hosts, err := list[hostView](t.Context(), s, "/api/v1/hosts")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]hostView{}
	for _, h := range hosts {
		out[h.Name] = h
	}
	return out
}

func TestX1_4_SeedTwiceAddsNothingAndKeepsUserData(t *testing.T) {
	url, setupCode := startHub(t)
	first, stderr := seed(t, url, "--setup-code", setupCode)
	if first["hosts_created"] != float64(len(fixtures)) || first["groups_created"] != 3.0 {
		t.Fatalf("first seed: %v", first)
	}
	if !strings.Contains(stderr, "skipped checks, alert_rules, incidents, channels") || strings.Count(stderr, "\n") != 1 {
		t.Fatalf("X1-6 wants one skip line, got %q", stderr)
	}

	s := signIn(t, url)
	hosts := hostsByName(t, s)
	db := hosts["db-primary"]
	if len(hosts) != len(fixtures) || db.Status != "ok" || db.Group.Name != "Production" || db.Role == nil || *db.Role != "PostgreSQL 16" || db.Latest == nil || math.Round(db.Latest.DiskUsedPct) != 91 {
		t.Fatalf("db-primary after the seed: %+v of %d hosts", db, len(hosts))
	}
	if db.Presence.Interval != 60 || hosts["edge-sg-02"].Presence.Interval != 10 {
		t.Fatalf("intervals: %+v, %+v", db.Presence, hosts["edge-sg-02"].Presence)
	}
	tokens, err := list[struct{ Status string }](t.Context(), s, "/api/v1/enrollment-tokens")
	if err != nil || len(tokens) != 1 || tokens[0].Status != "revoked" {
		t.Fatalf("enrollment tokens after the seed: %+v, %v", tokens, err)
	}
	if err := s.call(t.Context(), "PATCH", "/api/v1/hosts/"+db.ID, map[string]any{"role": "mine"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.call(t.Context(), "DELETE", "/api/v1/hosts/"+hosts["staging"].ID, nil, nil); err != nil {
		t.Fatal(err)
	}

	again, _ := seed(t, url)
	if again["hosts_created"] != 1.0 || again["hosts_skipped"] != float64(len(fixtures)-1) || again["groups_created"] != 0.0 {
		t.Fatalf("second seed: %v", again)
	}
	if after := hostsByName(t, s); len(after) != len(fixtures) || *after["db-primary"].Role != "mine" || after["db-primary"].ID != db.ID {
		t.Fatalf("the user's host changed: %+v", after["db-primary"])
	}
}

func devToken(t *testing.T, url, setupCode string) (*session, string) {
	t.Helper()
	s, err := newSession(url)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.signIn(t.Context(), devEmail, devPassword, setupCode); err != nil {
		t.Fatal(err)
	}
	_, secret, err := s.enrollmentToken(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return s, secret
}

func codes(summary map[string]any, request string) map[string]any {
	requests, _ := summary["requests"].(map[string]any)
	one, _ := requests[request].(map[string]any)
	status, _ := one["status"].(map[string]any)
	return status
}

func TestX1_3_CPURisesTo98(t *testing.T) {
	var up time.Duration
	h := newFakeHost("sim", rising, 15*time.Second)
	h.up = func() time.Duration { return up }
	for _, want := range []float64{30, 40, 50} {
		if got := *h.Collect(t.Context()).CPUPct; math.Round(got) != want {
			t.Errorf("after %v: %v, want %v", up, got, want)
		}
		up += h.interval
	}
	up = time.Hour
	if got := *h.Collect(t.Context()).CPUPct; got != 98 {
		t.Errorf("after an hour: %v", got)
	}
}

func TestFR_HOST_05_SimulatedProfiles(t *testing.T) {
	temporary := t.TempDir()
	t.Setenv("TMPDIR", temporary)
	url, setupCode := startHub(t)
	s, token := devToken(t, url, setupCode)
	ctx, interrupt := context.WithCancel(t.Context())
	defer interrupt()
	var code int
	var summary map[string]any
	var stderr string
	done := make(chan struct{})
	go func() {
		defer close(done)
		code, summary, stderr = invoke(t, ctx, "sim-agents", "--hub", url, "--token", token, "--n", "5", "--interval", "10s", "--profile", "healthy,cpu,flap,skew,disk")
	}()

	var hosts map[string]hostView
	for elapsed := clock.Stopwatch(); ; {
		hosts = hostsByName(t, s)
		online := 0
		for _, h := range hosts {
			if h.Presence.State == "online" && h.Latest != nil {
				online++
			}
		}
		if online == 5 {
			break
		}
		if elapsed() > 8*time.Second {
			t.Fatalf("%d of 5 hosts online: %+v", online, hosts)
		}
		<-clock.After(100 * time.Millisecond)
	}
	for name, h := range hosts {
		if h.Status != "ok" || h.Presence.ClockSkewed != (name == "sim-04-skew") || (h.Latest.DiskUsedPct > 95) != (name == "sim-05-disk") {
			t.Errorf("%s: %+v latest %+v", name, h, h.Latest)
		}
	}

	interrupt()
	<-done
	if left, err := os.ReadDir(temporary); err != nil || len(left) != 0 {
		t.Errorf("credentials stay on disk: %v, %v", left, err)
	}
	if code != 0 || summary["hosts"] != 5.0 || codes(summary, "enroll")["201"] != 5.0 || codes(summary, "push")["429"] != nil || codes(summary, "push")["200"] == nil {
		t.Fatalf("exit %d, summary %v, stderr %s", code, summary, stderr)
	}
}

func TestX1_AClosedTerminalLeavesNoCredentials(t *testing.T) {
	temporary := t.TempDir()
	t.Setenv("TMPDIR", temporary)
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if err := syscall.Kill(os.Getpid(), syscall.SIGHUP); err != nil {
			t.Error(err)
		}
		io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	}))
	defer server.Close()
	if code := Command([]string{"sim-agents", "--hub", server.URL, "--token", "hwe_TESTTESTTEST", "--n", "1"}, io.Discard, io.Discard); code != 0 {
		t.Errorf("exit %d", code)
	}
	if left, err := os.ReadDir(temporary); err != nil || len(left) != 0 {
		t.Errorf("left on disk: %v, %v", left, err)
	}
}

func TestAC_SEC_11_Flood(t *testing.T) {
	url, setupCode := startHub(t)
	_, token := devToken(t, url, setupCode)
	code, summary, stderr := invoke(t, t.Context(), "sim-agents", "--hub", url, "--token", token, "--n", "0", "--flood", "--duration", "10s")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	host, random, health := codes(summary, "flood_host_push"), codes(summary, "flood_random_push"), codes(summary, "healthz")
	if host["200"] == nil || host["429"] == nil || random["401"] == nil || random["429"] == nil || random["200"] != nil || health["200"] == nil || len(health) != 1 {
		t.Fatalf("flood summary: %v", summary)
	}
}

func TestAC_SEC_11_FloodRates(t *testing.T) {
	for _, flood := range []struct{ perSecond, atLeast int }{{floodHostPerSecond, 15}, {floodRandomPerSecond, 500}} {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		var fired atomic.Int64
		pace(ctx, flood.perSecond, func(context.Context) { fired.Add(1) })
		if got := fired.Load(); got < int64(flood.atLeast) {
			t.Errorf("%d in a second, want at least %d", got, flood.atLeast)
		}
	}
}

func TestX1_SimWaitsOutTheEnrollLimit(t *testing.T) {
	var enrolls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/agent/v1/enroll" {
			return
		}
		if enrolls.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		json.MarshalWrite(w, proto.EnrollResponse{HostID: "hst_TEST", AgentSecret: "hwa_TESTTESTTEST"})
	}))
	defer server.Close()
	code, summary, stderr := invoke(t, t.Context(), "sim-agents", "--hub", server.URL, "--token", "hwe_TESTTESTTEST", "--n", "1", "--duration", "5s")
	if status := codes(summary, "enroll"); code != 0 || status["429"] != 1.0 || status["200"] != 1.0 {
		t.Errorf("exit %d, enroll %v, stderr %s", code, status, stderr)
	}
}

func TestAC_SEC_11_EveryRandomBearerIsNew(t *testing.T) {
	var mu sync.Mutex
	pushes, bearers := 0, map[string]bool{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/agent/v1/enroll" {
			json.MarshalWrite(w, proto.EnrollResponse{HostID: "hst_TEST", AgentSecret: "hwa_TESTTESTTEST"})
			return
		}
		if bearer := r.Header.Get("Authorization"); bearer != "" && bearer != "Bearer hwa_TESTTESTTEST" {
			mu.Lock()
			defer mu.Unlock()
			pushes++
			bearers[bearer] = true
		}
	}))
	defer server.Close()
	code, _, stderr := invoke(t, t.Context(), "sim-agents", "--hub", server.URL, "--token", "hwe_TESTTESTTEST", "--n", "0", "--flood", "--duration", "3s")
	mu.Lock()
	defer mu.Unlock()
	if code != 0 || pushes < 2 || len(bearers) != pushes {
		t.Errorf("exit %d, %d bearers in %d pushes, stderr %s", code, len(bearers), pushes, stderr)
	}
}

func TestAC_SEC_11_HealthzIsAskedFromAnotherAddressThanTheFlood(t *testing.T) {
	var mu sync.Mutex
	from := map[string]string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		address, _, _ := net.SplitHostPort(r.RemoteAddr)
		mu.Lock()
		defer mu.Unlock()
		from[r.URL.Path] = address
		if r.URL.Path == "/agent/v1/enroll" {
			json.MarshalWrite(w, proto.EnrollResponse{HostID: "hst_TEST", AgentSecret: "hwa_TESTTESTTEST"})
		}
	}))
	defer server.Close()
	code, _, stderr := invoke(t, t.Context(), "sim-agents", "--hub", server.URL, "--token", "hwe_TESTTESTTEST", "--n", "0", "--flood", "--duration", "3s")
	mu.Lock()
	defer mu.Unlock()
	if health, push := from["/healthz"], from["/agent/v1/push"]; code != 0 || health == "" || push == "" || health == push {
		t.Errorf("exit %d, healthz from %q, pushes from %q, stderr %s", code, health, push, stderr)
	}
}

func TestX1_SimStopsOnARefusedToken(t *testing.T) {
	url, setupCode := startHub(t)
	devToken(t, url, setupCode)
	code, summary, stderr := invoke(t, t.Context(), "sim-agents", "--hub", url, "--token", "hwe_TESTTESTTEST", "--n", "3")
	if code != 1 || !strings.Contains(stderr, "invalid_credentials") || codes(summary, "enroll")["401"] == nil {
		t.Fatalf("exit %d, summary %v, stderr %s", code, summary, stderr)
	}
}

type hung struct{}

func (hung) RoundTrip(r *http.Request) (*http.Response, error) {
	<-r.Context().Done()
	return nil, r.Context().Err()
}

func TestX1_ATimeoutIsCountedAndTheEndOfTheRunIsNot(t *testing.T) {
	s := &sim{hub: "http://127.0.0.1:1", tally: tally{requests: map[string]*outcomes{}}}
	c, err := s.client("")
	if err != nil {
		t.Fatal(err)
	}
	c.HTTP.Timeout, c.HTTP.Transport = 10*time.Millisecond, counted{hung{}, &s.tally, ""}
	c.Push(t.Context(), "hwa_TESTTESTTEST", "hst_TEST", proto.PushRequest{})
	if got := s.tally.finish()["push"]; got == nil || got.Status["error"] != 1 {
		t.Errorf("a request that timed out was not counted: %+v", got)
	}

	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	}))
	defer server.Close()
	code, summary, stderr := invoke(t, t.Context(), "sim-agents", "--hub", server.URL, "--token", "hwe_TESTTESTTEST", "--n", "1", "--duration", "200ms")
	if requests, ok := summary["requests"].(map[string]any); code != 0 || !ok || len(requests) != 0 {
		t.Errorf("exit %d, summary %v, stderr %s", code, summary, stderr)
	}
}

func TestX1_SeedSendsThePasswordOnlyToTheHub(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("the redirect target got %s %s", r.Method, r.URL.Path)
	}))
	defer other.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	if code, _, stderr := invoke(t, t.Context(), "seed", "--hub", server.URL, "--email", devEmail, "--password", devPassword); code != 1 || !strings.Contains(stderr, "307") {
		t.Errorf("exit %d: %s", code, stderr)
	}
}

func TestX1_SeedRefusesWhatIsNotAHub(t *testing.T) {
	for _, page := range []string{"<!doctype html><title>Another app</title>", "{}", `{"status":"ok"}`} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" {
				t.Errorf("%q got %s %s", page, r.Method, r.URL.Path)
			}
			io.WriteString(w, page)
		}))
		code, _, stderr := invoke(t, t.Context(), "seed", "--hub", server.URL, "--email", devEmail, "--password", devPassword)
		server.Close()
		if code != 1 || !strings.Contains(stderr, "no hostwatch hub at") {
			t.Errorf("%q: exit %d: %s", page, code, stderr)
		}
	}
}

func TestX1_SeedHistoryIsTheSameOnEveryHub(t *testing.T) {
	first, second := fixtures[0].history(), fixtures[0].history()
	for i := range first {
		if *first[i].CPUPct != *second[i].CPUPct || *first[i].NetRxBps != *second[i].NetRxBps {
			t.Fatalf("sample %d differs", i)
		}
	}
	if *first[0].CPUPct == *first[1].CPUPct {
		t.Fatal("the history is flat")
	}
}

func TestX1_4_SeedRefusesAHubWithOtherHostsUnlessForced(t *testing.T) {
	url, setupCode := startHub(t)
	s, token := devToken(t, url, setupCode)
	agent, err := client.New(url, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"web-1", "db-primary"} {
		if _, err := enroll(t.Context(), agent, token, proto.EnrollRequest{ProtocolVersion: version.ProtocolVersion,
			AgentVersion: version.Version, Name: &name, Host: newFakeHost(name, healthy, time.Second).Host(proto.Sample{})}); err != nil {
			t.Fatal(err)
		}
	}
	mine := hostsByName(t, s)["db-primary"]
	code, summary, stderr := invoke(t, t.Context(), "seed", "--hub", url, "--email", devEmail, "--password", devPassword)
	if code != 1 || len(summary) != 0 || !strings.Contains(stderr, "did not create (2, such as db-primary, web-1): pass --force") {
		t.Fatalf("exit %d, summary %v: %s", code, summary, stderr)
	}
	groups, err := list[named](t.Context(), s, "/api/v1/groups")
	if err != nil || slices.ContainsFunc(groups, func(g named) bool { return g.Name == "Production" }) || len(hostsByName(t, s)) != 2 {
		t.Fatalf("a refused seed changed the hub: %v, %v", groups, err)
	}

	forced, _ := seed(t, url, "--force")
	if forced["hosts_created"] != float64(len(fixtures)-1) || forced["hosts_skipped"] != 1.0 {
		t.Fatalf("forced seed: %v", forced)
	}
	if after := hostsByName(t, s)["db-primary"]; after.ID != mine.ID || after.Role != nil {
		t.Fatalf("the user's host changed: %+v", after)
	}
}

func TestX1_4_SeedLeavesNoHalfMadeHostWhenInterrupted(t *testing.T) {
	url, setupCode := startHub(t)
	target, err := neturl.Parse(url)
	if err != nil {
		t.Fatal(err)
	}
	ctx, interrupt := context.WithCancel(t.Context())
	defer interrupt()
	proxy := httputil.NewSingleHostReverseProxy(target)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/agent/v1/push" {
			proxy.ServeHTTP(w, r)
			return
		}
		io.Copy(io.Discard, r.Body)
		interrupt()
		<-r.Context().Done()
	}))
	defer server.Close()
	code, _, stderr := invoke(t, ctx, "seed", "--hub", server.URL, "--email", devEmail, "--password", devPassword, "--setup-code", setupCode)
	if code != 1 || !strings.Contains(stderr, "host api-prod-01: push:") {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	s := signIn(t, url)
	tokens, err := list[struct{ Status string }](t.Context(), s, "/api/v1/enrollment-tokens")
	if err != nil || len(tokens) != 1 || tokens[0].Status != "revoked" || len(hostsByName(t, s)) != 0 {
		t.Fatalf("left behind: tokens %+v, hosts %+v, %v", tokens, hostsByName(t, s), err)
	}
}

func TestX1_SecretsComeFromTheEnvironment(t *testing.T) {
	t.Setenv("HW_DEV_PASSWORD", devPassword)
	t.Setenv("HW_TOKEN", "hwe_TESTTESTTEST")
	var mu sync.Mutex
	got := map[string]string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/api/v1/setup/status":
			io.WriteString(w, `{"needs_setup":false}`)
			return
		case "/api/v1/auth/login":
			var body struct{ Password string }
			json.UnmarshalRead(r.Body, &body, json.MatchCaseInsensitiveNames(true))
			got["password"] = body.Password
		case "/agent/v1/enroll":
			got["token"] = r.Header.Get("Authorization")
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	invoke(t, t.Context(), "seed", "--hub", server.URL, "--email", devEmail)
	invoke(t, t.Context(), "sim-agents", "--hub", server.URL, "--n", "1")
	mu.Lock()
	defer mu.Unlock()
	if got["password"] != devPassword || got["token"] != "Bearer hwe_TESTTESTTEST" {
		t.Errorf("the hub got %v", got)
	}
}

func TestX1_Usage(t *testing.T) {
	t.Setenv("HW_DEV_PASSWORD", "")
	t.Setenv("HW_TOKEN", "")
	for _, args := range []string{
		"", "nope", "seed", "seed --hub http://127.0.0.1:1 --email a@example.test",
		"sim-agents --hub http://127.0.0.1:1", "sim-agents --hub http://127.0.0.1:1 --token t --interval 1s",
		"sim-agents --hub http://127.0.0.1:1 --token t --profile zombie", "sim-agents --hub http://127.0.0.1:1 --token t --n 0",
		"sim-agents --hub ftp://x --token t", "sim-agents --hub http://127.0.0.1:1 --token t extra",
	} {
		if code, _, stderr := invoke(t, t.Context(), strings.Fields(args)...); code != 2 || !strings.Contains(stderr, "usage:") {
			t.Errorf("%q: exit %d, %s", args, code, stderr)
		}
	}
}
