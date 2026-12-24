package netguard_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/netguard"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

func TestFR_CHECK_12_OneGuardServesEveryConsumer(t *testing.T) {
	var delivered string
	receiver := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/old":
			http.Redirect(w, r, "/health", http.StatusMovedPermanently)
		case "/health":
			io.WriteString(w, "status: ok")
		case "/hook":
			b, _ := io.ReadAll(r.Body)
			delivered = r.Header.Get("Authorization") + " " + string(b)
		default:
			w.WriteHeader(http.StatusBadGateway)
		}
	})
	plain, encrypted := httptest.NewServer(receiver), httptest.NewTLSServer(receiver)
	defer plain.Close()
	defer encrypted.Close()
	g := testkit.Guard()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	do := func(method, url, body string, o netguard.Options) (*http.Response, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, url, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer TESTTESTTEST")
		resp, err := g.Do(req, o)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		got, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp, string(got)
	}

	if err := g.CheckURL(ctx, plain.URL); err != nil {
		t.Fatal("save:", err)
	}
	if resp, got := do("GET", plain.URL+"/old", "", netguard.Options{MaxRedirects: 5}); resp.StatusCode != 200 || got != "status: ok" {
		t.Error("HTTP check:", resp.Status, got)
	}
	resp, _ := do("GET", encrypted.URL+"/health", "", netguard.Options{SkipTLSVerify: true})
	if resp.TLS == nil || resp.TLS.PeerCertificates[0].NotAfter.IsZero() {
		t.Error("the certificate expiry is not readable")
	}

	c, err := g.Dial(ctx, plain.Listener.Addr().String())
	if err != nil {
		t.Fatal("TCP check:", err)
	}
	c.Close()
	if addrs, err := g.Resolve(ctx, "127.0.0.1"); err != nil || len(addrs) != 1 {
		t.Error("ping target:", addrs, err)
	}

	resp, _ = do("POST", plain.URL+"/hook", `{"urgency":"wake"}`, netguard.Options{})
	if err := netguard.StatusError(resp.StatusCode); err != nil || delivered != `Bearer TESTTESTTEST {"urgency":"wake"}` {
		t.Error("webhook:", err, delivered)
	}
	resp, _ = do("PUT", plain.URL+"/bucket/object", "archive", netguard.Options{})
	var e *netguard.Error
	if !errors.As(netguard.StatusError(resp.StatusCode), &e) || e.Code != netguard.HTTP5xx || e.Status != 502 {
		t.Error("failed delivery:", e)
	}

	for _, url := range []string{"http://169.254.169.254/", "http://10.0.0.5/", "http://0.0.0.0/"} {
		if err := g.CheckURL(ctx, url); !errors.As(err, &e) || e.Code != netguard.BlockedTarget {
			t.Error("the test guard permits more than loopback:", url, err)
		}
	}
	if err := netguard.New(func() bool { return true }).CheckURL(ctx, plain.URL); err == nil {
		t.Error("the production guard permits loopback")
	}
}
