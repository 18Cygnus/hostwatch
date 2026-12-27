package hub

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func storing(t *testing.T, method, url string, header map[string]string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode, res.Header.Get("Cache-Control")
}

func TestNFR_15_R2A_6_NoAPIAnswerMayBeStored(t *testing.T) {
	o, logs := options(t)
	release := make(chan struct{})
	h := boot(t, o, func(ctx context.Context, db *sqlitex.DB, o Options) (http.Handler, error) {
		<-release
		return wireHTTP(ctx, db, o)
	})
	if status, cache := storing(t, "GET", h.url+"/api/v1/hosts", nil); status != 503 || cache != "no-store" {
		t.Errorf("while starting: %d %q", status, cache)
	}
	close(release)
	await(t, h.url+"/healthz", http.StatusOK)
	admin := setUp(t, h, logs, h.url).header()

	answered := map[int]bool{}
	for _, route := range servedRoutes(t) {
		as := []map[string]string{nil}
		if route.method == "GET" {
			as = append(as, admin)
		}
		for _, header := range as {
			status, cache := storing(t, route.method, h.url+pathParam.ReplaceAllString(route.path, "x"), header)
			answered[status] = true
			if cache != "no-store" {
				t.Errorf("%s %s answered %d with Cache-Control %q", route.method, route.path, status, cache)
			}
		}
	}
	for _, status := range []int{200, 401, 403, 404} {
		if !answered[status] {
			t.Errorf("no %d among the answers: %v", status, answered)
		}
	}
	if status, cache := storing(t, "GET", h.url+"/", nil); status != 200 || cache != "no-cache" {
		t.Errorf("the UI: %d %q", status, cache)
	}
}

func TestNFR_23_AC_SEC_19_R2A_7_TheHubLimitsConnectionsExceptFromATrustedProxy(t *testing.T) {
	for name, c := range map[string]struct {
		trusted     []netip.Prefix
		least, most int
	}{
		"direct":        {nil, 250, 256},
		"trusted proxy": {[]netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}, 300, 300},
	} {
		t.Run(name, func(t *testing.T) {
			o, _ := options(t)
			o.Config.TrustedProxies = c.trusted
			h := boot(t, o, wireHTTP)
			await(t, h.url+"/healthz", http.StatusOK)
			served := 0
			for range 300 {
				conn, err := net.Dial("tcp", h.listener.Addr().String())
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close()
				conn.SetDeadline(time.Now().Add(5 * time.Second))
				io.WriteString(conn, "GET /api/v1/setup/status HTTP/1.1\r\nHost: hub\r\n\r\n")
				res, err := http.ReadResponse(bufio.NewReader(conn), nil)
				if err == nil {
					io.Copy(io.Discard, res.Body)
					served++
				} else if strings.Contains(err.Error(), "i/o timeout") {
					t.Fatal("a refused connection is left open")
				}
			}
			if served < c.least || served > c.most {
				t.Fatalf("%d of 300 connections served", served)
			}
		})
	}
}
