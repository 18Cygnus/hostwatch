package httpx

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/testkit"
)

const wantCSP = "default-src 'none'; script-src 'self'; style-src 'self'; style-src-attr 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; manifest-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'; object-src 'none'"

type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func wrap(next http.Handler, publicURL string, trusted ...string) (http.Handler, *logBuffer) {
	logs := &logBuffer{}
	o := Options{
		Log:       slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Clock:     testkit.NewClock(),
		PublicURL: func() string { return publicURL },
	}
	for _, p := range trusted {
		o.TrustedProxies = append(o.TrustedProxies, netip.MustParsePrefix(p))
	}
	return Wrap(next, o), logs
}

func serve(h http.Handler, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func problemOf(t *testing.T, res *http.Response) (out struct {
	Type      string `json:"type"`
	Title     string `json:"title"`
	Status    int    `json:"status"`
	Code      string `json:"code"`
	Detail    string `json:"detail"`
	RequestID string `json:"request_id"`
}) {
	t.Helper()
	if got := res.Header.Get("Content-Type"); got != "application/problem+json" {
		t.Fatalf("Content-Type %q", got)
	}
	data, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("%s: %v", data, err)
	}
	if out.Type != "about:blank" || out.Title == "" || out.Status != res.StatusCode || out.RequestID == "" || out.RequestID != res.Header.Get("X-Request-Id") {
		t.Fatalf("problem %s with status %d", data, res.StatusCode)
	}
	return out
}

var ok = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "ok") })

func TestAC_SEC_18_NFR_15_H1_06_SecurityHeaders(t *testing.T) {
	for publicURL, hsts := range map[string]string{
		"https://hub.example.test": "max-age=31536000",
		"HTTPS://hub.example.test": "max-age=31536000",
		"http://127.0.0.1:8080":    "",
		"http://hub.example.test":  "",
		"":                         "",
	} {
		h, _ := wrap(ok, publicURL)
		got := serve(h, httptest.NewRequest("GET", "/", nil)).Header()
		opener := ""
		if hsts != "" {
			opener = "same-origin"
		}
		if got.Get("Content-Security-Policy") != wantCSP || got.Get("X-Content-Type-Options") != "nosniff" || got.Get("Strict-Transport-Security") != hsts || got.Get("Cross-Origin-Opener-Policy") != opener {
			t.Errorf("public_url %q: headers %v", publicURL, got)
		}
	}
}

func TestAC_SEC_18_NFR_15_R2A_8_EveryAnswerIsKeptToThisOriginAndNotStored(t *testing.T) {
	for name, next := range map[string]http.HandlerFunc{
		"answer": ok,
		"problem": func(w http.ResponseWriter, r *http.Request) {
			WriteProblem(w, r, Problem{Status: 401, Code: "unauthenticated"})
		},
		"panic":        func(http.ResponseWriter, *http.Request) { panic("boom") },
		"not modified": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotModified) },
	} {
		h, _ := wrap(next, "")
		got := serve(h, httptest.NewRequest("GET", "/api/v1/me", nil)).Result().Header
		for header, want := range map[string]string{
			"Cache-Control":                "no-store",
			"Referrer-Policy":              "same-origin",
			"Cross-Origin-Resource-Policy": "same-origin",
		} {
			if got.Get(header) != want {
				t.Errorf("%s: %s is %q, want %q", name, header, got.Get(header), want)
			}
		}
	}
}

func TestFR_HUB_01_H1_05_ClientIP(t *testing.T) {
	trusted := []string{"100.96.0.0/16", "10.0.0.0/8", "fd00::/8"}
	for name, c := range map[string]struct {
		peer string
		xff  []string
		want string
	}{
		"smol ingress":             {"100.96.0.1:4000", []string{"203.0.113.9"}, "203.0.113.9"},
		"untrusted peer":           {"198.51.100.7:4000", []string{"203.0.113.9"}, "198.51.100.7"},
		"no header":                {"10.0.0.1:4000", nil, "10.0.0.1"},
		"forged value in front":    {"10.0.0.1:4000", []string{"127.0.0.1, 203.0.113.9"}, "203.0.113.9"},
		"several trusted hops":     {"10.0.0.1:4000", []string{"203.0.113.9, 10.0.0.3, 10.0.0.2"}, "203.0.113.9"},
		"repeated headers":         {"10.0.0.1:4000", []string{"6.6.6.6", "203.0.113.9", "10.0.0.2"}, "203.0.113.9"},
		"all hops trusted":         {"10.0.0.1:4000", []string{"10.0.0.3, 10.0.0.2"}, "10.0.0.3"},
		"garbage stops the walk":   {"10.0.0.1:4000", []string{"203.0.113.9, unknown, 10.0.0.2"}, "10.0.0.2"},
		"garbage first from right": {"10.0.0.1:4000", []string{"203.0.113.9, "}, "10.0.0.1"},
		"hop with port":            {"10.0.0.1:4000", []string{"203.0.113.9:5555"}, "203.0.113.9"},
		"ipv6":                     {"[fd00::1]:4000", []string{"2001:db8::9"}, "2001:db8::9"},
		"bracketed ipv6 with port": {"[fd00::1]:4000", []string{"[2001:db8::9]:80"}, "2001:db8::9"},
		"mapped ipv4 peer":         {"[::ffff:10.0.0.1]:4000", []string{"203.0.113.9"}, "203.0.113.9"},
		"zone is dropped":          {"[fe80::1%eth0]:4000", nil, "fe80::1"},
	} {
		var got string
		h, logs := wrap(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = ClientIP(r.Context()).String() }), "", trusted...)
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = c.peer
		r.Header["X-Forwarded-For"] = c.xff
		serve(h, r)
		if got != c.want || !strings.Contains(logs.String(), "client_ip="+c.want) {
			t.Errorf("%s: client %q, want %q, log %s", name, got, c.want, logs)
		}
	}
}

func TestFR_HUB_10_H1_08_LogsCarryNoSecrets(t *testing.T) {
	mux := http.NewServeMux()
	mux.Handle("GET /invites/{token}", ok)
	h, logs := wrap(mux, "")
	for _, target := range []string{"/invites/hwi_PATHSECRET?token=hwt_QUERYSECRET", "/nowhere/hwe_PATHSECRET?x=QUERYSECRET"} {
		r := httptest.NewRequest("GET", target, nil)
		r.Header.Set("Authorization", "Bearer hwa_HEADERSECRET")
		r.Header.Set("Cookie", "hw_session=COOKIESECRET")
		serve(h, r)
	}
	got := logs.String()
	if strings.Contains(got, "SECRET") {
		t.Fatalf("log holds a secret:\n%s", got)
	}
	for _, want := range []string{"method=GET", `route="GET /invites/{token}"`, "status=200", "status=404", "duration=", "request_id=req_"} {
		if !strings.Contains(got, want) {
			t.Errorf("log misses %s:\n%s", want, got)
		}
	}
}

func TestFR_HUB_10_H1_08_PanicGives500AndServerSurvives(t *testing.T) {
	h, logs := wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fine" {
			return
		}
		if r.URL.Path == "/late" {
			io.WriteString(w, "partial")
			w.(http.Flusher).Flush()
		}
		panic("boom at " + r.URL.String() + " " + r.Header.Get("Authorization") + " " + r.Header.Get("Cookie") + " hwe_PANICSECRET")
	}), "")
	s := httptest.NewServer(h)
	defer s.Close()
	req, _ := http.NewRequest("GET", s.URL+"/crash?token=QUERYSECRET", nil)
	req.Header.Set("Authorization", "Bearer HEADERSECRET")
	req.Header.Set("Cookie", "hw_session=COOKIESECRET")
	res, err := s.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	p := problemOf(t, res)
	res.Body.Close()
	if res.StatusCode != 500 || p.Code != "internal" || p.Detail != "" {
		t.Fatalf("problem %+v", p)
	}
	late, err := s.Client().Get(s.URL + "/late")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(late.Body)
	late.Body.Close()
	if late.StatusCode != 200 || err == nil || strings.Contains(string(body), "internal") {
		t.Fatalf("a panic after the response started must cut it: status %d body %q err %v", late.StatusCode, body, err)
	}
	after, err := s.Client().Get(s.URL + "/fine")
	if err != nil || after.StatusCode != 200 {
		t.Fatalf("server after a panic: %v %v", after, err)
	}
	after.Body.Close()
	got := logs.String()
	if strings.Contains(got, "SECRET") || !strings.Contains(got, "boom at") || !strings.Contains(got, p.RequestID) {
		t.Fatalf("log:\n%s", got)
	}
}

func TestNFR_16_H1_07_ClientKeyGroupsIPv6ByPrefix64(t *testing.T) {
	for peer, want := range map[string]string{
		"203.0.113.9:1":               "203.0.113.9",
		"[::ffff:203.0.113.9]:1":      "203.0.113.9",
		"[2001:db8:1:2::9]:1":         "2001:db8:1:2::/64",
		"[2001:db8:1:2:ffff:1:2:3]:1": "2001:db8:1:2::/64",
		"[2001:db8:1:3::9]:1":         "2001:db8:1:3::/64",
	} {
		var key, full string
		h, logs := wrap(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			key, full = ClientKey(r.Context()), ClientIP(r.Context()).String()
		}), "")
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = peer
		serve(h, r)
		if key != want || !strings.Contains(logs.String(), "client_ip="+full+" ") {
			t.Errorf("%s: key %q, want %q, log %s", peer, key, want, logs)
		}
	}
}

func TestNFR_23_H1_04_FlushReportsAGoneClient(t *testing.T) {
	failed := make(chan error, 1)
	h, _ := wrap(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rc := http.NewResponseController(w)
		var err error
		for range 500 {
			io.WriteString(w, "data: x\n\n")
			if err = rc.Flush(); err != nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		failed <- err
	}), "")
	s := httptest.NewServer(h)
	defer s.Close()
	res, err := s.Client().Get(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if err := <-failed; err == nil {
		t.Fatal("Flush never failed although the client is gone")
	}
}

func TestFR_AUTH_06_SchemeAndProxyComeOnlyFromTrustedPeers(t *testing.T) {
	for name, c := range map[string]struct {
		peer, forwarded string
		tls             bool
		scheme          string
		proxied         bool
	}{
		"direct":                    {peer: "203.0.113.9:1", scheme: "http"},
		"direct TLS":                {peer: "203.0.113.9:1", tls: true, scheme: "https"},
		"untrusted header ignored":  {peer: "203.0.113.9:1", forwarded: "https", scheme: "http"},
		"trusted proxy":             {peer: "127.0.0.1:1", forwarded: "https", scheme: "https", proxied: true},
		"trusted proxy, last value": {peer: "127.0.0.1:1", forwarded: "https, http", scheme: "http", proxied: true},
		"trusted proxy, junk":       {peer: "127.0.0.1:1", forwarded: "gopher", scheme: "http", proxied: true},
		"trusted proxy, no header":  {peer: "127.0.0.1:1", scheme: "http", proxied: true},
	} {
		t.Run(name, func(t *testing.T) {
			var scheme string
			var proxied bool
			h, _ := wrap(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				scheme, proxied = Scheme(r.Context()), Proxied(r.Context())
			}), "", "127.0.0.0/8")
			r := httptest.NewRequest("GET", "/", nil)
			r.RemoteAddr = c.peer
			if c.forwarded != "" {
				r.Header.Set("X-Forwarded-Proto", c.forwarded)
			}
			if c.tls {
				r.TLS = &tls.ConnectionState{}
			}
			serve(h, r)
			if scheme != c.scheme || proxied != c.proxied {
				t.Fatalf("got %q %v, want %q %v", scheme, proxied, c.scheme, c.proxied)
			}
		})
	}
}

func TestProblemListsFieldErrors(t *testing.T) {
	w := httptest.NewRecorder()
	WriteProblem(w, httptest.NewRequest("GET", "/", nil), Problem{Status: 422, Code: "validation_failed",
		Errors: []FieldError{{"name", "required", "Name is required."}}})
	if want := `"errors":[{"field":"name","code":"required","message":"Name is required."}]`; !strings.Contains(w.Body.String(), want) {
		t.Fatalf("got %s", w.Body)
	}
}

func TestAC_AGENT_16_RefusedAgentRequestsAreLoggedOnceAMinuteWithTheirCount(t *testing.T) {
	logs, c := &logBuffer{}, testkit.NewClock()
	h := Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/agent/v1/ok" {
			w.WriteHeader(http.StatusTooManyRequests)
		}
	}), Options{Log: slog.New(slog.NewTextHandler(logs, nil)), Clock: c, PublicURL: func() string { return "" }})
	hit := func(path string, times int) {
		for range times {
			serve(h, httptest.NewRequest("POST", path, nil))
		}
	}
	lines := func(part string) int { return strings.Count(logs.String(), part) }
	summary := func(count int) string {
		return fmt.Sprintf(`msg="agent requests refused" status=429 count=%d`+"\n", count)
	}

	hit("/agent/v1/push", 100)
	if lines("msg=request ") != 0 || lines("agent requests refused") != 1 || lines(summary(1)) != 1 {
		t.Fatalf("first burst: %s", logs.String())
	}
	c.Advance(59 * time.Second)
	hit("/agent/v1/enroll", 5)
	hit("/agent/v1/ok", 1)
	if lines("agent requests refused") != 1 || lines("msg=request ") != 1 {
		t.Fatalf("within the minute: %s", logs.String())
	}
	c.Advance(time.Second)
	hit("/agent/v1/ok", 2)
	if lines("agent requests refused") != 2 || lines(summary(104)) != 1 || lines("msg=request ") != 3 {
		t.Fatalf("after the minute: %s", logs.String())
	}
	hit("/api/v1/me", 3)
	if lines("msg=request ") != 6 || lines("status=429 duration") != 3 {
		t.Fatalf("other paths: %s", logs.String())
	}
}
