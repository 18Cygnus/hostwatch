package client

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/proto"
)

const (
	secret = "hwa_TESTTESTTESTTESTTESTTESTTESTTESTTESTTESTTES"
	hostID = "hst_01TESTTESTTESTTESTTESTTEST"
)

func request(n int) proto.PushRequest {
	ram := int64(1 << 30)
	req := proto.PushRequest{
		ProtocolVersion: 1, AgentVersion: "0.1.0", IntervalSeconds: 15,
		SentAt:  time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
		Host:    proto.HostInfo{Hostname: "app", Cores: 1, RAMTotalBytes: &ram},
		Samples: []proto.Sample{},
	}
	for i := range n {
		req.Samples = append(req.Samples, sample(i+1))
	}
	return req
}

func ok(accepted int) string {
	return `{"server_time":"2027-01-01T00:00:00Z","host_id":"` + hostID + `","accepted":` + strconv.Itoa(accepted) +
		`,"duplicate":0,"too_old":0,"clock_skew_ms":0,"ts_replaced":false,"hints":{"interval_seconds":15},"surprise":true}`
}

func connect(t *testing.T, url string) *Client {
	t.Helper()
	c, err := New(url, true)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func push(t *testing.T, handler http.HandlerFunc, ctx context.Context) Outcome {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return connect(t, server.URL+"/").Push(ctx, secret, hostID, request(1))
}

func TestFR_AGENT_05_PushSendsGzippedProtocolBody(t *testing.T) {
	out := push(t, func(w http.ResponseWriter, r *http.Request) {
		var got proto.PushRequest
		err := proto.Decode(r.Body, r.Header.Get("Content-Encoding"), &got)
		if err == nil {
			err = got.Validate()
		}
		if err != nil || r.Method != http.MethodPost || r.URL.Path != "/agent/v1/push" || r.Header.Get("Content-Encoding") != "gzip" ||
			r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Authorization") != "Bearer "+secret ||
			!strings.HasPrefix(r.Header.Get("User-Agent"), "hostwatch-agent/") || r.URL.RawQuery != "" {
			t.Errorf("request %s %s %v: %v", r.Method, r.URL, r.Header, err)
		}
		io.WriteString(w, ok(1))
	}, t.Context())
	if out.Kind != Acked || out.Response.Accepted != 1 {
		t.Fatalf("%+v", out)
	}
}

func TestFR_AGENT_05_OnlyAValidReplyAcknowledges(t *testing.T) {
	bodies := map[string]string{
		"empty":          "",
		"html":           "<html>login</html>",
		"empty object":   "{}",
		"truncated":      ok(1)[:40],
		"trailing data":  ok(1) + "x",
		"another host":   strings.Replace(ok(1), hostID, "hst_OTHER", 1),
		"no server time": strings.Replace(ok(1), `"server_time":"2027-01-01T00:00:00Z",`, "", 1),
		"huge":           ok(1) + strings.Repeat(" ", 100<<20),
	}
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			out := push(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) }, t.Context())
			if out.Kind != Retry || out.Status != 200 || out.Detail == "" {
				t.Fatalf("%+v", out)
			}
		})
	}
}

func TestFR_AGENT_09_CountsTheAgentDoesNotKnowStillAcknowledge(t *testing.T) {
	for _, accepted := range []int{0, 2} {
		body := strings.Replace(ok(accepted), `"surprise":true`, `"quarantined":1`, 1)
		if out := push(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) }, t.Context()); out.Kind != Acked {
			t.Fatalf("accepted %d: %+v", accepted, out)
		}
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type counting struct{ read int }

func (c *counting) Read(p []byte) (int, error) {
	if c.read >= 100<<20 {
		return 0, io.EOF
	}
	for i := range p {
		p[i] = ' '
	}
	c.read += len(p)
	return len(p), nil
}

func TestFR_AGENT_06_AHugeReplyIsNotReadIntoMemory(t *testing.T) {
	for _, status := range []int{200, 500} {
		body := &counting{}
		c := connect(t, "https://hub.example.net")
		c.HTTP.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(body)}, nil
		})
		if out := c.Push(t.Context(), secret, hostID, request(1)); out.Kind != Retry || body.read > 128<<10 {
			t.Fatalf("%d: read %d bytes, %+v", status, body.read, out)
		}
	}
}

func TestFR_AGENT_06_HugeResponseHeadersStayOutOfTheDetail(t *testing.T) {
	out := push(t, func(w http.ResponseWriter, r *http.Request) {
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		buf.WriteString("HTTP/1.1 " + strings.Repeat("9", 9<<20) + "\r\n\r\n")
		buf.Flush()
	}, t.Context())
	if out.Kind != Retry || len(out.Detail) == 0 || len(out.Detail) > 1000 {
		t.Fatalf("detail of %d bytes", len(out.Detail))
	}
}

func TestFR_AGENT_06_ErrorTextFromTheHubIsBoundedAndPrintable(t *testing.T) {
	c := connect(t, "https://hub.example.net")
	c.HTTP.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("certificate is valid for \x1b]52;c;x\a" + strings.Repeat("\u00e9", 9000))
	})
	out := c.Push(t.Context(), secret, hostID, request(1))
	if len(out.Detail) > 1000 || !strings.Contains(out.Detail, "certificate is valid for ?]52;c;x??") {
		t.Fatalf("%d bytes: %.200q", len(out.Detail), out.Detail)
	}
}

func TestFR_AGENT_06_CodeAndRequestIDFromTheHubAreBounded(t *testing.T) {
	for given, want := range map[string]string{
		"invalid_timestamp":      "invalid_timestamp",
		strings.Repeat("a", 64):  strings.Repeat("a", 64),
		strings.Repeat("a", 65):  "invalid",
		strings.Repeat("a", 3e4): "invalid",
		`\u001b]52;c;x\u0007`:    "invalid",
		`line\nbreak`:            "invalid",
		"caf\u00e9":              "invalid",
		"":                       "",
	} {
		out := classify(422, http.Header{}, []byte(`{"code":"`+given+`","request_id":"`+given+`"}`))
		if out.Code != want || out.RequestID != want {
			t.Errorf("%.20q: code %.80q request_id %.80q", given, out.Code, out.RequestID)
		}
	}
}

func TestFR_AGENT_06_ADateRetryAfterIsMeasuredFromTheHubDate(t *testing.T) {
	at := time.Date(2030, 5, 1, 10, 0, 0, 0, time.UTC)
	header := http.Header{}
	header.Set("Retry-After", at.Format(http.TimeFormat))
	if got := classify(503, header, nil).RetryAfter; got != 0 {
		t.Fatalf("without a Date header: %v", got)
	}
	header.Set("Date", at.Add(-time.Minute).Format(http.TimeFormat))
	if got := classify(503, header, nil).RetryAfter; got != time.Minute {
		t.Fatalf("with a Date header: %v", got)
	}
}

func TestFR_AGENT_08_TransportKeepsTLS12AndItsLimits(t *testing.T) {
	transport := connect(t, "https://hub.example.net").HTTP.Transport.(*http.Transport)
	if transport.IdleConnTimeout <= 0 || transport.TLSClientConfig.InsecureSkipVerify {
		t.Fatalf("%+v", transport)
	}
	for version, reached := range map[uint16]bool{tls.VersionTLS10: false, tls.VersionTLS11: false, tls.VersionTLS12: true} {
		server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, ok(1)) }))
		server.TLS = &tls.Config{MinVersion: version, MaxVersion: version}
		server.Config.ErrorLog = log.New(io.Discard, "", 0)
		server.StartTLS()
		t.Cleanup(server.Close)
		c := connect(t, server.URL)
		roots := x509.NewCertPool()
		roots.AddCert(server.Certificate())
		c.HTTP.Transport.(*http.Transport).TLSClientConfig.RootCAs = roots
		if out := c.Push(t.Context(), secret, hostID, request(1)); (out.Kind == Acked) != reached {
			t.Errorf("%s: %+v", tls.VersionName(version), out)
		}
	}
}

func TestFR_AGENT_06_ABrokenReplyNeverHangsOrAcknowledges(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"never finishes": func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, `{"server_time":`)
			w.(http.Flusher).Flush()
			io.Copy(io.Discard, r.Body)
			<-r.Context().Done()
		},
		"cut after headers": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", "500")
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		},
		"cut before headers": func(w http.ResponseWriter, r *http.Request) { panic(http.ErrAbortHandler) },
		"switches protocols": func(w http.ResponseWriter, r *http.Request) {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.Close()
			io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: x\r\n\r\n")
			conn.SetReadDeadline(time.Now().Add(2 * time.Second))
			io.Copy(io.Discard, conn)
		},
	}
	for name, handler := range handlers {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
			defer cancel()
			start := time.Now()
			if out := push(t, handler, ctx); out.Kind != Retry || out.Detail == "" || time.Since(start) > time.Second {
				t.Fatalf("%+v after %v", out, time.Since(start))
			}
		})
	}
}

func TestFR_AGENT_06_StatusDecidesWhatHappens(t *testing.T) {
	date := time.Date(2030, 5, 1, 10, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		status     int
		retryAfter string
		kind       Kind
		wait       time.Duration
		detail     string
	}{
		{status: 401, kind: Unauthorized},
		{status: 426, kind: Incompatible},
		{status: 413, kind: TooLarge},
		{status: 400, kind: Rejected},
		{status: 422, kind: Rejected},
		{status: 429, kind: Retry, wait: 30 * time.Second},
		{status: 429, retryAfter: "7", kind: Retry, wait: 7 * time.Second},
		{status: 503, retryAfter: date.Add(90 * time.Second).Format(http.TimeFormat), kind: Retry, wait: 90 * time.Second},
		{status: 503, retryAfter: date.Add(-time.Hour).Format(http.TimeFormat), kind: Retry},
		{status: 503, retryAfter: "-5", kind: Retry},
		{status: 503, retryAfter: "31536000", kind: Retry, wait: 5 * time.Minute},
		{status: 503, retryAfter: "99999999999999999999", kind: Retry, wait: 5 * time.Minute},
		{status: 500, retryAfter: "soon", kind: Retry},
		{status: 502, kind: Retry},
		{status: 301, kind: Retry, detail: "final URL"},
		{status: 307, kind: Retry, detail: "final URL"},
		{status: 403, kind: Retry, detail: "block /agent/v1"},
		{status: 404, kind: Retry, detail: "block /agent/v1"},
	} {
		out := push(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Date", date.Format(http.TimeFormat))
			w.Header().Set("Retry-After", c.retryAfter)
			w.WriteHeader(c.status)
			io.WriteString(w, `{"code":"some_code","request_id":"req_TEST"}`)
		}, t.Context())
		if out.Kind != c.kind || out.RetryAfter != c.wait || out.Status != c.status || !strings.Contains(out.Detail, c.detail) ||
			out.Code != "some_code" || out.RequestID != "req_TEST" {
			t.Fatalf("%d %q: %+v", c.status, c.retryAfter, out)
		}
	}
}

func TestAC_AGENT_22_RedirectIsNotFollowed(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("redirect followed with Authorization %q", r.Header.Get("Authorization"))
	}))
	t.Cleanup(other.Close)
	for _, status := range []int{301, 302, 303, 307, 308} {
		out := push(t, func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL, status) }, t.Context())
		if out.Kind != Retry || out.Status != status {
			t.Fatalf("%d: %+v", status, out)
		}
	}
}

func TestAC_AGENT_23_AC_SEC_18_PlainHTTPNeedsTheFlag(t *testing.T) {
	for url, want := range map[string]bool{
		"https://hub.example.net":        true,
		"https://hub.example.net/watch/": true,
		"http://hub.example.net":         false,
		"ftp://hub.example.net":          false,
		"hub.example.net":                false,
		"https://":                       false,
		"https://user:pw@hub.example":    false,
		"https://hub.example.net?a=b":    false,
		"https://hub.example.net#a":      false,
		"":                               false,
	} {
		if _, err := New(url, false); (err == nil) != want {
			t.Errorf("%q: %v", url, err)
		}
	}
	if _, err := New("http://hub.example.net", true); err != nil {
		t.Fatal(err)
	}
}

func TestAC_AGENT_24_BadCertificateFailsAndRetries(t *testing.T) {
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("request reached a hub with an untrusted certificate")
	}))
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	t.Cleanup(server.Close)
	out := connect(t, server.URL).Push(t.Context(), secret, hostID, request(1))
	if out.Kind != Retry || out.Status != 0 || !strings.Contains(out.Detail, "certificate") || strings.Contains(out.Detail, secret) {
		t.Fatalf("%+v", out)
	}
}

func TestFR_AGENT_02_EnrollAcceptsOnlyAUsableCredential(t *testing.T) {
	good := `{"host_id":"` + hostID + `","agent_secret":"` + secret + `","name":"app","group":{"name":"Ungrouped"}}`
	for body, kind := range map[string]Kind{
		good:                                   Acked,
		strings.Replace(good, "hwa_", "x_", 1): Retry,
		strings.Replace(good, "hst_", "x_", 1): Retry,
		"{}":                                   Retry,
		strings.Replace(good, "hwa_TEST", "hwa_a b", 1):         Retry,
		strings.Replace(good, "hwa_TEST", `hwa_\u001b[2J`, 1):   Retry,
		strings.Replace(good, "hst_01", `hst_\u001b]52;c;x`, 1): Retry,
		strings.Replace(good, secret, "hwa_", 1):                Retry,
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/agent/v1/enroll" || r.Header.Get("Authorization") != "Bearer hwe_TEST" {
				t.Errorf("request %s %v", r.URL, r.Header)
			}
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, body)
		}))
		t.Cleanup(server.Close)
		resp, out := connect(t, server.URL).Enroll(t.Context(), "hwe_TEST", proto.EnrollRequest{})
		if out.Kind != kind || out.Status != 201 || (kind == Acked) != (resp.AgentSecret == secret) {
			t.Fatalf("%s: %+v %+v", body, out, resp)
		}
	}
}
