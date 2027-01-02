package api

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/httpx"
	"github.com/18cygnus/hostwatch/internal/secrets"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

var testRoutes = []Route{
	{"GET", "/healthz", "health", "public", false, "none", "health"},
	{"GET", "/api/v1/open", "open", "public", false, "none", "default"},
	{"POST", "/api/v1/open", "openWrite", "public", false, "none", "setup"},
	{"POST", "/api/v1/login", "login", "public", false, "none", "auth"},
	{"GET", "/api/v1/hosts/{host_id}", "host", "viewer", false, "read", "default"},
	{"DELETE", "/api/v1/hosts/{host_id}", "deleteHost", "admin", false, "write", "default"},
	{"GET", "/api/v1/stream", "stream", "public", false, "none", "stream"},
	{"POST", "/agent/v1/push", "push", "agent", false, "none", "agent_push"},
}

var okHandler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "ok") })

func allHandlers(routes []Route, h http.Handler) map[string]http.Handler {
	out := map[string]http.Handler{}
	for _, r := range routes {
		out[r.OperationID] = h
	}
	return out
}

func onlyPublic(_ http.ResponseWriter, r *http.Request, rt Route) (*http.Request, string, *httpx.Problem) {
	if rt.MinRole == "public" {
		return r, "", nil
	}
	return r, "", &httpx.Problem{Status: http.StatusUnauthorized, Code: "unauthenticated"}
}

func app(t *testing.T, c Config, handlers map[string]http.Handler) *httptest.Server {
	t.Helper()
	if c.Clock == nil {
		c.Clock = testkit.NewClock()
	}
	if c.Authorize == nil {
		c.Authorize = onlyPublic
	}
	if c.Fallback == nil {
		c.Fallback = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "ui") })
	}
	h := httpx.Wrap(mux(c, testRoutes, nil, handlers), httpx.Options{
		Log: slog.New(slog.DiscardHandler), Clock: testkit.NewClock(), PublicURL: func() string { return "" },
		TrustedProxies: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")},
	})
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s
}

type reply struct {
	status int
	header http.Header
	body   string
}

func call(t *testing.T, s *httptest.Server, method, path, contentType string, body io.Reader) reply {
	t.Helper()
	req, err := http.NewRequest(method, s.URL+path, body)
	if err != nil {
		t.Fatal(err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	res, err := s.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return reply{res.StatusCode, res.Header, string(data)}
}

func (r reply) wantProblem(t *testing.T, status int, code string) {
	t.Helper()
	if r.status != status || r.header.Get("Content-Type") != "application/problem+json" ||
		!strings.Contains(r.body, `"code":"`+code+`"`) || !strings.Contains(r.body, `"request_id":"`+r.header.Get("X-Request-Id")+`"`) {
		t.Fatalf("got %d %s %s, want %d %s", r.status, r.header.Get("Content-Type"), r.body, status, code)
	}
}

func panics(f func()) (msg string) {
	defer func() {
		if p := recover(); p != nil {
			msg = p.(string)
		}
	}()
	f()
	return ""
}

func TestFR_AUTH_08_H1_10_MuxPanicsWhenHandlersDifferFromTable(t *testing.T) {
	routes := testRoutes[:3]
	full := allHandlers(routes, okHandler)
	without := func(id string) map[string]http.Handler {
		m := maps.Clone(full)
		delete(m, id)
		return m
	}
	for name, c := range map[string]struct {
		pending  []string
		handlers []map[string]http.Handler
		want     string
	}{
		"complete":                  {nil, []map[string]http.Handler{full}, ""},
		"split over packages":       {nil, []map[string]http.Handler{without("open"), {"open": okHandler}}, ""},
		"one still pending":         {[]string{"open"}, []map[string]http.Handler{without("open")}, ""},
		"missing":                   {nil, []map[string]http.Handler{without("open")}, "open has no handler"},
		"extra":                     {nil, []map[string]http.Handler{full, {"nope": okHandler}}, "nope is not in the route table"},
		"handler for a pending one": {[]string{"open"}, []map[string]http.Handler{full}, "open has a handler but is still pending"},
		"pending unknown":           {[]string{"nope"}, []map[string]http.Handler{full}, "nope is not in the route table"},
		"duplicate":                 {nil, []map[string]http.Handler{full, {"open": okHandler}}, "open has two handlers"},
		"nil handler":               {nil, []map[string]http.Handler{without("open"), {"open": nil}}, "open has no handler"},
	} {
		got := panics(func() { mux(Config{Clock: testkit.NewClock()}, routes, c.pending, c.handlers...) })
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: panic %q, want %q", name, got, c.want)
		}
	}
	bad := []Route{{"GET", "/x", "x", "public", false, "none", "no-such-class"}}
	if got := panics(func() { mux(Config{}, bad, nil, allHandlers(bad, okHandler)) }); !strings.Contains(got, "no-such-class") {
		t.Errorf("unknown rate class: %q", got)
	}
}

func TestFR_AUTH_08_H1_10_GeneratedTableRegistersWithoutConflict(t *testing.T) {
	mux(Config{Clock: testkit.NewClock()}, routes, nil, allHandlers(routes, okHandler))
	Mux(Config{Clock: testkit.NewClock()}, AccountHandlers(nil, nil, nil), SetupHandlers(nil, nil, nil, secrets.Key{}, ""), InventoryHandlers(nil, nil, nil, nil, nil),
		HubHandlers(nil, nil, secrets.Key{}, nil, nil, nil, testkit.NewClock(), nil), RuleHandlers(nil, nil, nil, nil, nil), CheckHandlers(nil, nil, nil, nil, nil, testkit.NewClock(), nil), IncidentHandlers(nil, nil, nil, nil),
		SilenceHandlers(nil, nil, nil, nil),
		ChannelHandlers(nil, secrets.Key{}, nil, nil, nil, testkit.NewClock(), nil), BackupHandlers(nil, nil, secrets.Key{}, nil, "", nil, nil, testkit.NewClock(), nil),
		map[string]http.Handler{"getHealth": okHandler, "getStream": okHandler, "agentEnroll": okHandler, "agentPush": okHandler, "getInstallScript": okHandler})
	if !slices.IsSorted(pending) {
		t.Error("keep pending sorted so parallel packages do not collide")
	}
}

func TestFR_AUTH_08_AuthorizeDecidesBeforeTheHandler(t *testing.T) {
	var seen []string
	allow := app(t, Config{Authorize: func(_ http.ResponseWriter, r *http.Request, rt Route) (*http.Request, string, *httpx.Problem) {
		seen = append(seen, rt.OperationID+" "+r.PathValue("host_id"))
		if rt.MinRole == "admin" {
			return r, "usr_viewer", &httpx.Problem{Status: 403, Code: "forbidden"}
		}
		return r, "usr_viewer", nil
	}}, allHandlers(testRoutes, okHandler))
	if got := call(t, allow, "GET", "/api/v1/hosts/h1", "", nil); got.status != 200 || got.header.Get("RateLimit-Limit") != "200" {
		t.Fatalf("authorized %+v", got)
	}
	call(t, allow, "DELETE", "/api/v1/hosts/h2", "", nil).wantProblem(t, 403, "forbidden")
	call(t, allow, "GET", "/api/v1/open", "", nil)
	if !slices.Equal(seen, []string{"host h1", "deleteHost h2", "open "}) {
		t.Fatalf("authorize saw %q", seen)
	}
}

func TestH1_09_ProblemShapes(t *testing.T) {
	handlers := allHandlers(testRoutes, okHandler)
	handlers["open"] = http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("secret detail") })
	s := app(t, Config{}, handlers)

	call(t, s, "GET", "/api/v1/nope", "", nil).wantProblem(t, 404, "not_found")
	call(t, s, "GET", "/api/v1/open/", "", nil).wantProblem(t, 404, "not_found")
	call(t, s, "GET", "/agent/v1/nope", "", nil).wantProblem(t, 404, "not_found")
	notAllowed := call(t, s, "PUT", "/api/v1/open", "", nil)
	notAllowed.wantProblem(t, 405, "method_not_allowed")
	if allow := notAllowed.header.Get("Allow"); allow != "GET, HEAD, POST" {
		t.Fatalf("Allow %q", allow)
	}
	call(t, s, "POST", "/healthz", "", nil).wantProblem(t, 405, "method_not_allowed")

	big := strings.Repeat("a", 256<<10+1)
	call(t, s, "POST", "/api/v1/open", "application/json", strings.NewReader(big)).wantProblem(t, 413, "payload_too_large")
	call(t, s, "POST", "/api/v1/open", "application/json", io.MultiReader(strings.NewReader(big))).wantProblem(t, 413, "payload_too_large")
	for _, contentType := range []string{"", "text/plain", "application/x-www-form-urlencoded", "application/jsonx"} {
		call(t, s, "POST", "/api/v1/open", contentType, strings.NewReader("{}")).wantProblem(t, 415, "unsupported_media_type")
	}
	crashed := call(t, s, "GET", "/api/v1/open", "", nil)
	crashed.wantProblem(t, 500, "internal")
	if strings.Contains(crashed.body, "secret") {
		t.Fatal(crashed.body)
	}
	for path, want := range map[string]string{"/": "ui", "/invite": "ui", "/apiary": "ui"} {
		if got := call(t, s, "GET", path, "", nil); got.body != want {
			t.Errorf("%s: %+v", path, got)
		}
	}
}

func TestH1_09_BodyReachesTheHandler(t *testing.T) {
	handlers := allHandlers(testRoutes, okHandler)
	handlers["openWrite"] = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.Copy(w, r.Body) })
	s := app(t, Config{}, handlers)
	exact := strings.Repeat("a", 16<<10)
	if got := call(t, s, "POST", "/api/v1/open", "application/json; charset=utf-8", strings.NewReader(exact)); got.status != 200 || got.body != exact {
		t.Fatalf("status %d, %d bytes", got.status, len(got.body))
	}
	if got := call(t, s, "POST", "/api/v1/open", "", nil); got.status != 200 {
		t.Fatalf("POST without a body: %+v", got)
	}
}

func TestNFR_23_R2A_13_ABodyWithoutASignInIsAtMost16KiB(t *testing.T) {
	echo := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.Copy(w, r.Body) })
	anyone := func(_ http.ResponseWriter, r *http.Request, _ Route) (*http.Request, string, *httpx.Problem) {
		return r, "", nil
	}
	var public []string
	for _, rt := range routes {
		if rt.Method == http.MethodGet || strings.HasPrefix(rt.Path, "/agent/") {
			continue
		}
		limit := 256 << 10
		if rt.MinRole == "public" {
			limit, public = 16<<10, append(public, rt.OperationID)
		}
		h := mux(Config{Clock: testkit.NewClock(), Authorize: anyone}, []Route{rt}, nil, map[string]http.Handler{rt.OperationID: echo})
		for _, size := range []int{limit, limit + 1} {
			for _, declared := range []bool{true, false} {
				r := httptest.NewRequest(rt.Method, regexp.MustCompile(`\{\w+\}`).ReplaceAllString(rt.Path, "x"), strings.NewReader(strings.Repeat("a", size)))
				r.Header.Set("Content-Type", "application/json")
				if !declared {
					r.ContentLength = -1
				}
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				refused := w.Code == 413 && strings.Contains(w.Body.String(), `"code":"payload_too_large"`)
				if size > limit && declared && w.Header().Get("RateLimit-Limit") != "" {
					t.Errorf("%s: a body declared too long is refused only after the rate limit and the sign-in", rt.OperationID)
				}
				if taken := w.Code == 200 && w.Body.Len() == size; taken != (size == limit) || refused != (size > limit) {
					t.Errorf("%s with %d bytes, length declared %t: %d, %d bytes back", rt.OperationID, size, declared, w.Code, w.Body.Len())
				}
			}
		}
	}
	slices.Sort(public)
	if want := []string{"acceptInvite", "bootstrapHub", "getRecoveryKey", "login", "previewInvite"}; !slices.Equal(public, want) {
		t.Errorf("routes with a body and no sign-in: %v, want %v", public, want)
	}
}

func TestFR_HUB_01_H1_07_RateLimitPerClass(t *testing.T) {
	for _, c := range []struct {
		class, method, path string
		limit               int
		retry               int
	}{
		{"health", "GET", "/healthz", 120, 1},
		{"default", "GET", "/api/v1/open", 60, 1},
		{"setup", "POST", "/api/v1/open", 10, 6},
		{"stream", "GET", "/api/v1/stream", 20, 3},
		{"default on unknown paths", "GET", "/api/v1/nope", 60, 1},
	} {
		t.Run(c.class, func(t *testing.T) {
			fake := testkit.NewClock()
			s := app(t, Config{Clock: fake}, allHandlers(testRoutes, okHandler))
			for n := c.limit - 1; n >= 0; n-- {
				got := call(t, s, c.method, c.path, "", nil)
				if got.status == 429 || got.header.Get("RateLimit-Limit") != strconv.Itoa(c.limit) || got.header.Get("RateLimit-Remaining") != strconv.Itoa(n) || got.header.Get("RateLimit-Reset") == "" {
					t.Fatalf("request %d: %d %v", c.limit-n, got.status, got.header)
				}
			}
			blocked := call(t, s, c.method, c.path, "", nil)
			blocked.wantProblem(t, 429, "rate_limited")
			if blocked.header.Get("Retry-After") != strconv.Itoa(c.retry) || !strings.Contains(blocked.body, `"retry_after_seconds":`+strconv.Itoa(c.retry)) {
				t.Fatalf("Retry-After %v %s", blocked.header, blocked.body)
			}
			fake.Advance(time.Duration(c.retry) * time.Second)
			if got := call(t, s, c.method, c.path, "", nil); got.status == 429 {
				t.Fatal("still limited after Retry-After")
			}
		})
	}
}

func TestFR_HUB_01_H1_07_RateLimitKeys(t *testing.T) {
	for class, want := range map[string]struct {
		interval time.Duration
		burst    int
	}{
		"health": {500 * time.Millisecond, 120}, "default": {time.Second, 60}, "default_user": {100 * time.Millisecond, 200}, "read_user": {20 * time.Millisecond, 200},
		"setup": {6 * time.Second, 10}, "sensitive": {6 * time.Minute, 10}, "test": {6 * time.Second, 10}, "expensive": {10 * time.Second, 6},
		"download": {12 * time.Minute, 5}, "stream": {3 * time.Second, 20}, "agent_enroll": {6 * time.Second, 10}, "agent_push": {2 * time.Second, 5}, "auth": {time.Second, 60},
	} {
		if got := classes[class]; got.interval != want.interval || got.burst != want.burst {
			t.Errorf("%s: %v burst %d", class, got.interval, got.burst)
		}
	}
	principal := ""
	s := app(t, Config{Authorize: func(_ http.ResponseWriter, r *http.Request, _ Route) (*http.Request, string, *httpx.Problem) {
		return r, principal, nil
	}}, allHandlers(testRoutes, okHandler))
	for range 20 {
		call(t, s, "GET", "/api/v1/stream", "", nil)
	}
	call(t, s, "GET", "/api/v1/stream", "", nil).wantProblem(t, 429, "rate_limited")
	principal = "usr_a"
	if got := call(t, s, "GET", "/api/v1/stream", "", nil); got.status != 200 {
		t.Fatalf("a principal has its own bucket: %d", got.status)
	}
	for i := range 60 {
		principal = fmt.Sprintf("usr_%d", i)
		if got := call(t, s, "POST", "/api/v1/login", "", nil); got.status != 200 || got.header.Get("RateLimit-Limit") != "60" {
			t.Fatalf("login %d: %+v", i, got)
		}
	}
	call(t, s, "POST", "/api/v1/login", "", nil).wantProblem(t, 429, "rate_limited")
}

func TestARY126_FR_HUB_01_SignedInReadsRefillFasterThanWrites(t *testing.T) {
	fake := testkit.NewClock()
	s := app(t, Config{Clock: fake, Authorize: func(_ http.ResponseWriter, r *http.Request, _ Route) (*http.Request, string, *httpx.Problem) {
		return r, "usr_a", nil
	}}, allHandlers(testRoutes, okHandler))
	served := func(method string) (n int) {
		for call(t, s, method, "/api/v1/hosts/hst_1", "", nil).status == 200 {
			n++
		}
		return n
	}
	for _, c := range []struct {
		method    string
		perSecond int
	}{{"GET", 50}, {"DELETE", 10}} {
		if got := served(c.method); got != 200 {
			t.Fatalf("%s burst: %d", c.method, got)
		}
		fake.Advance(time.Second)
		if got := served(c.method); got != c.perSecond {
			t.Fatalf("%s after a second: %d", c.method, got)
		}
	}
}

func TestNFR_23_H1_04_SlowBodyIsCutStreamEndsOnShutdown(t *testing.T) {
	closing, shutdown := context.WithCancel(t.Context())
	handlers := allHandlers(testRoutes, okHandler)
	handlers["stream"] = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
			io.WriteString(w, "bye")
		case <-time.After(20 * time.Second):
		}
	})
	s := httptest.NewUnstartedServer(httpx.Wrap(mux(Config{Clock: clock.Real{}, Closing: closing, Authorize: onlyPublic}, testRoutes, nil, handlers),
		httpx.Options{Log: slog.New(slog.DiscardHandler), Clock: clock.Real{}, PublicURL: func() string { return "" }}))
	s.Config.ReadTimeout = time.Second
	s.Start()
	t.Cleanup(s.Close)

	conn, err := net.Dial("tcp", s.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	begin := time.Now()
	io.WriteString(conn, "POST /api/v1/open HTTP/1.1\r\nHost: hub\r\nContent-Type: application/json\r\nContent-Length: 100\r\n\r\n{")
	answer, err := io.ReadAll(conn)
	if d := time.Since(begin); err != nil || d > 5*time.Second || !strings.HasPrefix(string(answer), "HTTP/1.1 400") {
		t.Fatalf("slow body: %v after %v: %s", err, d, answer)
	}

	res, err := s.Client().Get(s.URL + "/api/v1/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	time.Sleep(2 * time.Second)
	shutdown()
	body, err := io.ReadAll(res.Body)
	if err != nil || string(body) != "bye" {
		t.Fatalf("stream outlived the read limit and ends on shutdown: %q %v", body, err)
	}
}

func TestFR_HUB_02_H1_02_Health(t *testing.T) {
	var failing error
	s := app(t, Config{}, map[string]http.Handler{
		"health": Health(slog.New(slog.DiscardHandler), func(context.Context) error { return failing }),
		"open":   okHandler, "openWrite": okHandler, "login": okHandler, "host": okHandler, "deleteHost": okHandler, "stream": okHandler, "push": okHandler,
	})
	if got := call(t, s, "GET", "/healthz", "", nil); got.status != 200 || got.body != `{"status":"ok"}` || got.header.Get("Content-Type") != "application/json" {
		t.Fatalf("healthy %+v", got)
	}
	failing = errors.New("writer of metrics.db on host secret-box is stuck")
	got := call(t, s, "GET", "/healthz", "", nil)
	got.wantProblem(t, 503, "unavailable")
	for _, leak := range []string{"secret-box", "metrics", "writer", "version"} {
		if strings.Contains(got.body, leak) {
			t.Errorf("503 body holds %q: %s", leak, got.body)
		}
	}
	if got.header.Get("Retry-After") == "" {
		t.Error("503 without Retry-After")
	}
}

func TestNFR_23_H1_04_OnlyStreamAndDownloadOutliveTheWriteLimit(t *testing.T) {
	routes := []Route{
		{"GET", "/api/v1/plain", "plain", "public", false, "none", "default"},
		{"GET", "/api/v1/stream", "stream", "public", false, "none", "stream"},
		{"GET", "/api/v1/download", "download", "public", false, "none", "download"},
	}
	late := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(1500 * time.Millisecond)
		io.WriteString(w, "late")
	})
	s := httptest.NewUnstartedServer(mux(Config{Clock: clock.Real{}, Authorize: onlyPublic}, routes, nil, allHandlers(routes, late)))
	s.Config.WriteTimeout = time.Second
	s.Start()
	t.Cleanup(s.Close)
	for _, r := range routes {
		body := ""
		res, err := s.Client().Get(s.URL + r.Path)
		if err == nil {
			data, _ := io.ReadAll(res.Body)
			res.Body.Close()
			body = string(data)
		}
		if exempt := r.OperationID != "plain"; exempt != (body == "late") {
			t.Errorf("%s: body %q, error %v", r.OperationID, body, err)
		}
	}
}

type identity struct{}

func TestFR_AUTH_08_AuthorizeHandsIdentityAndHeadersToTheRequest(t *testing.T) {
	handlers := allHandlers(testRoutes, okHandler)
	handlers["host"] = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, r.Context().Value(identity{}).(string)+" "+r.PathValue("host_id"))
	})
	locked := false
	s := app(t, Config{Authorize: func(w http.ResponseWriter, r *http.Request, _ Route) (*http.Request, string, *httpx.Problem) {
		if locked {
			w.Header().Set("Retry-After", "30")
			return r, "", &httpx.Problem{Status: 429, Code: "rate_limited"}
		}
		return r.WithContext(context.WithValue(r.Context(), identity{}, "hst_a")), "hst_a", nil
	}}, handlers)
	if got := call(t, s, "GET", "/api/v1/hosts/h9", "", nil); got.body != "hst_a h9" {
		t.Fatalf("handler saw %+v", got)
	}
	locked = true
	got := call(t, s, "GET", "/api/v1/hosts/h9", "", nil)
	got.wantProblem(t, 429, "rate_limited")
	if got.header.Get("Retry-After") != "30" || !strings.Contains(got.body, `"retry_after_seconds":30`) {
		t.Fatalf("Retry-After from Authorize lost: %v %s", got.header, got.body)
	}
}

func TestNFR_16_H1_07_OneIPv6Subscriber64SharesOneBucket(t *testing.T) {
	s := app(t, Config{}, allHandlers(testRoutes, okHandler))
	from := func(ip string) int {
		req, err := http.NewRequest("POST", s.URL+"/api/v1/open", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Forwarded-For", ip)
		res, err := s.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	for n := range 10 {
		if got := from(fmt.Sprintf("2001:db8:1:2::%x", n+1)); got != 200 {
			t.Fatalf("request %d: %d", n, got)
		}
	}
	for ip, want := range map[string]int{"2001:db8:1:2:ffff::1": 429, "2001:db8:1:3::1": 200, "203.0.113.1": 200, "203.0.113.2": 200} {
		if got := from(ip); got != want {
			t.Errorf("%s: %d, want %d", ip, got, want)
		}
	}
}

func TestAC_SEC_19_H1_07_RefusedRequestsAreRateLimited(t *testing.T) {
	s := app(t, Config{}, allHandlers(testRoutes, okHandler))
	for range 60 {
		call(t, s, "GET", "/api/v1/hosts/h1", "", nil).wantProblem(t, 401, "unauthenticated")
	}
	call(t, s, "GET", "/api/v1/hosts/h1", "", nil).wantProblem(t, 429, "rate_limited")
}

func TestAC_SEC_19_FR_AUTH_08_RefusalDoesNotWaitForTheBody(t *testing.T) {
	s := app(t, Config{}, allHandlers(testRoutes, okHandler))
	conn, err := net.Dial("tcp", s.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	io.WriteString(conn, "DELETE /api/v1/hosts/h1 HTTP/1.1\r\nHost: hub\r\nConnection: close\r\nContent-Type: application/json\r\nContent-Length: 1000\r\n\r\n{")
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "HTTP/1.1 401") {
		t.Fatalf("unauthenticated request with an unfinished body: %q %v", line, err)
	}
}

func TestAC_AGENT_16_H1_09_AgentBodiesReachTheHandlerUntouched(t *testing.T) {
	handlers := allHandlers(testRoutes, okHandler)
	handlers["push"] = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.Copy(w, r.Body) })
	s := app(t, Config{Authorize: func(_ http.ResponseWriter, r *http.Request, _ Route) (*http.Request, string, *httpx.Problem) {
		return r, "hst_a", nil
	}}, handlers)
	sent := strings.Repeat("\x1f", 300<<10)
	if got := call(t, s, "POST", "/agent/v1/push", "", strings.NewReader(sent)); got.status != 200 || got.body != sent {
		t.Fatalf("status %d, %d of %d bytes", got.status, len(got.body), len(sent))
	}
}

func TestFR_AUTH_08_ALockoutFromAuthorizeKeepsItsRetryAfterWhenTheClassIsUsedUp(t *testing.T) {
	s := app(t, Config{Authorize: func(w http.ResponseWriter, r *http.Request, _ Route) (*http.Request, string, *httpx.Problem) {
		w.Header().Set("Retry-After", "900")
		return r, "", &httpx.Problem{Status: 429, Code: "rate_limited"}
	}}, allHandlers(testRoutes, okHandler))
	for n := range 7 {
		got := call(t, s, "POST", "/agent/v1/push", "", nil)
		got.wantProblem(t, 429, "rate_limited")
		if got.header.Get("Retry-After") != "900" || !strings.Contains(got.body, `"retry_after_seconds":900`) {
			t.Fatalf("request %d: Retry-After %q %s", n+1, got.header.Get("Retry-After"), got.body)
		}
	}
}
