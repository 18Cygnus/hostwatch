package check

import (
	"crypto/tls"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

func answer(code int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(code)
		io.WriteString(w, body)
	}
}

func TestFR_CHECK_03_1_TheStatusDecides(t *testing.T) {
	for _, c := range []struct {
		code     int
		expected string
		reason   Code
	}{
		{200, "200-399", ""},
		{399, "200-399", ""},
		{400, "200-399", Status},
		{404, "200-399", Status},
		{500, "200-399", Status},
		{199 + 1, "201-299", Status},
		{201, "200,201,204", ""},
		{204, "200,201,204", ""},
		{202, "200,201,204", Status},
		{404, "404", ""},
		{503, "200-299, 503", ""},
		{200, "nonsense", Internal},
		{200, "", Internal},
		{200, "200-", Internal},
		{200, "-200", Internal},
		{200, "200,x", Internal},
	} {
		s := httpSpec(web(t, answer(c.code, "")))
		s.ExpectedStatus = c.expected
		t.Run(strconv.Itoa(c.code)+" "+c.expected, func(t *testing.T) { expect(t, probe(t, s), c.reason, c.code) })
	}
}

func TestFR_CHECK_03_2_TheKeywordIsSearchedInTheFirstMiBOnly(t *testing.T) {
	const word = "needle"
	filler := strings.Repeat("a", 1<<20-len(word))
	for name, c := range map[string]struct {
		body   string
		reason Code
	}{
		"present":                    {"a " + word + " in the hay", ""},
		"absent":                     {"only hay", Keyword},
		"empty body":                 {"", Keyword},
		"ends at 1 MiB":              {filler + word, ""},
		"ends one byte past 1 MiB":   {filler + "a" + word, Keyword},
		"starts far past 1 MiB":      {strings.Repeat("a", 3<<20) + word, Keyword},
		"long body without it":       {strings.Repeat("a", 3<<20), Keyword},
		"other case does not match ": {"NEEDLE", Keyword},
	} {
		t.Run(name, func(t *testing.T) {
			s := httpSpec(web(t, answer(200, c.body)))
			s.Keyword = word
			expect(t, probe(t, s), c.reason, 200)
		})
	}
}

func TestFR_CHECK_03_1_AWrongStatusWinsOverTheKeyword(t *testing.T) {
	s := httpSpec(web(t, answer(500, "needle")))
	s.Keyword = "needle"
	expect(t, probe(t, s), Status, 500)
}

func TestFR_CHECK_03_1_HEADIsSentAsHEAD(t *testing.T) {
	var method atomic.Value
	url := web(t, func(w http.ResponseWriter, r *http.Request) {
		method.Store(r.Method)
		w.Header().Set("Content-Length", "1000")
	})
	s := httpSpec(url)
	s.Method = "HEAD"
	expect(t, probe(t, s), "", 200)
	if method.Load() != "HEAD" {
		t.Error("sent", method.Load())
	}
	s.Keyword = "needle"
	expect(t, probe(t, s), Keyword, 200)
}

func TestFR_CHECK_03_TheTargetSeesWhoIsAsking(t *testing.T) {
	var seen sync.Map
	target := web(t, func(_ http.ResponseWriter, r *http.Request) { seen.Store("after the redirect", r.UserAgent()) })
	url := web(t, func(w http.ResponseWriter, r *http.Request) {
		seen.Store("first", r.UserAgent())
		http.Redirect(w, r, target, http.StatusFound)
	})
	expect(t, probe(t, httpSpec(url)), "", 200)
	for _, hop := range []string{"first", "after the redirect"} {
		if agent, _ := seen.Load(hop); agent != "hostwatch" {
			t.Error(hop, "User-Agent", agent)
		}
	}
}

func TestFR_CHECK_03_3_AtMostFiveRedirects(t *testing.T) {
	url := web(t, func(w http.ResponseWriter, r *http.Request) {
		if n, _ := strconv.Atoi(r.URL.Query().Get("n")); n > 0 {
			http.Redirect(w, r, "/?n="+strconv.Itoa(n-1), http.StatusFound)
		}
	})
	for _, c := range []struct {
		hops, limit, status int
		reason              Code
		expected            string
	}{
		{5, 5, 200, "", "200-399"},
		{6, 5, 302, Status, "200-399"},
		{3, 2, 302, Status, "200-399"},
		{2, 2, 200, "", "200-399"},
		{1, 0, 302, "", "200-399"},
		{1, 0, 302, Status, "200"},
	} {
		s := httpSpec(url + "/?n=" + strconv.Itoa(c.hops))
		s.MaxRedirects, s.ExpectedStatus = c.limit, c.expected
		t.Run(s.Target+" limit "+strconv.Itoa(c.limit), func(t *testing.T) { expect(t, probe(t, s), c.reason, c.status) })
	}
}

func TestFR_CHECK_03_TheTimeIncludesDNSAndTLS(t *testing.T) {
	const slow = 150 * time.Millisecond
	resolving(t, map[string][]string{"slow.test": {"127.0.0.1"}}, slow)
	cert := trusted.issue(t, time.Now().Add(time.Hour), "slow.test")
	url := secureWeb(t, cert, answer(200, ""))
	s := httpSpec(strings.Replace(url, "127.0.0.1", "slow.test", 1))
	got := probe(t, s)
	expect(t, got, "", 200)
	if got.LatencyMS != nil && *got.LatencyMS < int(slow.Milliseconds()) {
		t.Error("the lookup is missing from", *got.LatencyMS, "ms")
	}
}

func TestFR_CHECK_03_TheTimeIncludesTheBody(t *testing.T) {
	const slow = 100 * time.Millisecond
	url := web(t, func(w http.ResponseWriter, _ *http.Request) {
		w.(http.Flusher).Flush()
		time.Sleep(slow)
		io.WriteString(w, "late")
	})
	got := probe(t, httpSpec(url))
	expect(t, got, "", 200)
	if got.LatencyMS != nil && *got.LatencyMS < int(slow.Milliseconds()) {
		t.Error("the body is missing from", *got.LatencyMS, "ms")
	}
}

func TestFR_CHECK_06_4_SlowerThanTheThresholdIsSlow(t *testing.T) {
	url := web(t, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(60 * time.Millisecond)
		w.WriteHeader(map[bool]int{false: 200, true: 500}[r.URL.Path == "/fail"])
	})
	for name, c := range map[string]struct {
		path      string
		threshold time.Duration
		slow      bool
	}{
		"over":            {"/", 30 * time.Millisecond, true},
		"under":           {"/", 4 * time.Second, false},
		"no threshold":    {"/", 0, false},
		"a failure isn't": {"/fail", 30 * time.Millisecond, false},
	} {
		s := httpSpec(url + c.path)
		s.SlowAfter = c.threshold
		if got := probe(t, s); got.Slow != c.slow {
			t.Error(name, "slow =", got.Slow)
		}
	}
}

func TestFR_CHECK_11_1_DaysLeftAndTheReasonForEachCertificate(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	day := 24 * time.Hour
	for name, c := range map[string]struct {
		issuer authority
		left   time.Duration
		host   string
		skip   bool
		reason Code
		days   int
	}{
		"ten days":                  {trusted, 10 * day, "127.0.0.1", false, "", 10},
		"just under ten days":       {trusted, 10*day - time.Second, "127.0.0.1", false, "", 9},
		"expired":                   {trusted, -2 * day, "127.0.0.1", false, CertExpired, -2},
		"expired an hour ago":       {trusted, -time.Hour, "127.0.0.1", false, CertExpired, -1},
		"expired and self-signed":   {authority{}, -2 * day, "127.0.0.1", false, CertExpired, -2},
		"expired and wrong name":    {trusted, -2 * day, "other.test", false, CertExpired, -2},
		"wrong name":                {trusted, 10 * day, "other.test", false, TLS, 10},
		"self-signed":               {authority{}, 10 * day, "127.0.0.1", false, TLS, 10},
		"expired, not verified":     {trusted, -2 * day, "127.0.0.1", true, "", -2},
		"wrong name, not verified":  {trusted, 10 * day, "other.test", true, "", 10},
		"self-signed, not verified": {authority{}, 10 * day, "127.0.0.1", true, "", 10},
	} {
		t.Run(name, func(t *testing.T) {
			s := httpSpec(secureWeb(t, c.issuer.issue(t, now.Add(c.left), c.host), answer(200, "")))
			s.SkipTLSVerify = c.skip
			got := New(testkit.Guard(), clock.NewFake(now)).Probe(t.Context(), s)
			status := 0
			if c.reason == "" {
				status = 200
			}
			expect(t, got, c.reason, status)
			if got.TLSDaysLeft == nil || *got.TLSDaysLeft != c.days {
				t.Error("days left", deref(got.TLSDaysLeft), "want", c.days)
			}
			if want := now.Add(c.left).Unix(); got.TLSNotAfter == nil || *got.TLSNotAfter != want {
				t.Error("expiry date", got.TLSNotAfter, "want", want)
			}
		})
	}
}

func deref(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

func TestFR_CHECK_11_ACertificateThatIsNotYetValidIsNotExpired(t *testing.T) {
	cert := trusted.issueBetween(t, time.Now().Add(time.Hour), time.Now().Add(48*time.Hour), "127.0.0.1")
	expect(t, probe(t, httpSpec(secureWeb(t, cert, answer(200, "")))), TLS, 0)
}

func TestFR_CHECK_11_AHandshakeWithoutACertificateHasNoDays(t *testing.T) {
	server := httptest.NewUnstartedServer(answer(200, ""))
	server.TLS = &tls.Config{MaxVersion: tls.VersionTLS11}
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	defer server.Close()
	got := probe(t, httpSpec(server.URL))
	expect(t, got, TLS, 0)
	if got.TLSDaysLeft != nil || got.TLSNotAfter != nil {
		t.Error("days left", got.TLSDaysLeft, "expiry date", got.TLSNotAfter)
	}
}

func TestNFR_23_ABodyNobodySearchesIsNotKept(t *testing.T) {
	page := []byte(strings.Repeat("a", 1<<20))
	s := httpSpec(web(t, func(w http.ResponseWriter, _ *http.Request) { w.Write(page) }))
	p := prober()
	var before, after runtime.MemStats
	p.Probe(t.Context(), s)
	runtime.ReadMemStats(&before)
	for range 8 {
		expect(t, p.Probe(t.Context(), s), "", 200)
	}
	runtime.ReadMemStats(&after)
	if each := (after.TotalAlloc - before.TotalAlloc) / 8; each > 512<<10 {
		t.Error("each probe allocated", each, "bytes for a body of 1 MiB")
	}
}

func TestFR_CHECK_11_2_WithoutTLSThereAreNoDays(t *testing.T) {
	cert := trusted.issue(t, time.Now().Add(48*time.Hour), "127.0.0.1")
	secure := secureWeb(t, cert, answer(200, ""))
	plain := web(t, func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, secure, http.StatusFound) })
	for _, url := range []string{web(t, answer(200, "")), plain} {
		got := probe(t, httpSpec(url))
		expect(t, got, "", 200)
		if got.TLSDaysLeft != nil {
			t.Error(url, "has", *got.TLSDaysLeft, "days left")
		}
	}
}

func TestFR_CHECK_11_TheCertificateIsTheOneOfTheWrittenURL(t *testing.T) {
	day := 24 * time.Hour
	now := time.Now().Truncate(time.Second)
	for name, c := range map[string]struct {
		target time.Duration
		reason Code
	}{
		"good target":    {100 * day, ""},
		"expired target": {-day, CertExpired},
	} {
		t.Run(name, func(t *testing.T) {
			target := secureWeb(t, trusted.issue(t, now.Add(c.target), "127.0.0.1"), answer(200, ""))
			written := secureWeb(t, trusted.issue(t, now.Add(20*day), "127.0.0.1"), func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, target, http.StatusFound)
			})
			got := New(testkit.Guard(), clock.NewFake(now)).Probe(t.Context(), httpSpec(written))
			if got.Error != c.reason || got.TLSDaysLeft == nil || *got.TLSDaysLeft != 20 {
				t.Error("error", got.Error, "days left", deref(got.TLSDaysLeft))
			}
		})
	}
}
