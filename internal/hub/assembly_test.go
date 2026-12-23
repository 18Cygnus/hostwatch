package hub

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/secrets"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type slowWriter time.Duration

func (s slowWriter) Do(context.Context, func(*sqlitex.Tx) error) error {
	time.Sleep(time.Duration(s))
	return nil
}

func TestFR_HUB_02_H6_07_HealthAnswersWithinTwoSecondsAndNamesTheSlowFile(t *testing.T) {
	begin := time.Now()
	err := answering(map[string]writer{"hostwatch.db": slowWriter(0), "metrics.db": slowWriter(5 * time.Second)})
	if took := time.Since(begin); took >= 2*time.Second || err == nil {
		t.Fatalf("answered after %v with %v", took, err)
	}
	if !strings.Contains(err.Error(), "metrics.db") || strings.Contains(err.Error(), "hostwatch.db") {
		t.Fatalf("the slow file is not named: %v", err)
	}
	err = answering(map[string]writer{"hostwatch.db": slowWriter(5 * time.Second), "metrics.db": slowWriter(5 * time.Second)})
	if err == nil || !strings.Contains(err.Error(), "hostwatch.db") || !strings.Contains(err.Error(), "metrics.db") {
		t.Fatalf("both files are slow: %v", err)
	}
	if err := answering(map[string]writer{"hostwatch.db": slowWriter(300 * time.Millisecond), "metrics.db": slowWriter(0)}); err != nil {
		t.Fatalf("a slow but answering disk is ready: %v", err)
	}
}

func TestFR_HUB_12_H6_02_AHubWithAHungRequestAndWriteStopsUnderFifteenSeconds(t *testing.T) {
	t.Parallel()
	o, _ := options(t)
	stuck, never := make(chan struct{}), make(chan struct{})
	defer close(never)
	h := boot(t, o, func(_ context.Context, db *sqlitex.DB, _ Options) (http.Handler, error) {
		return http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			db.Hostwatch.Writer.Do(context.Background(), func(*sqlitex.Tx) error {
				close(stuck)
				<-never
				return nil
			})
		}), nil
	})
	go func() {
		for {
			res, err := http.Get(h.url)
			if err != nil || res.StatusCode != 503 {
				return
			}
			res.Body.Close()
			time.Sleep(20 * time.Millisecond)
		}
	}()
	<-stuck
	begin := time.Now()
	h.stop()
	if err := h.wait(t); err == nil || time.Since(begin) >= 15*time.Second-500*time.Millisecond {
		t.Fatalf("stopped after %v with %v", time.Since(begin), err)
	}
}

func TestFR_HUB_01_4_H6_07_AForwardedHeaderFromAnUntrustedPeerIsWarnedAboutOnce(t *testing.T) {
	o, logs := options(t)
	o.Config.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}
	h := boot(t, o, wireHTTP)
	await(t, h.url+"/healthz", 200)
	for range 5 {
		req, err := http.NewRequest("GET", h.url+"/", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Forwarded-For", "203.0.113.9")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
	}
	h.stop()
	if err := h.wait(t); err != nil {
		t.Fatal(err)
	}
	warned := 0
	for line := range strings.Lines(logs.String()) {
		if strings.Contains(line, "level=WARN") && strings.Contains(line, "trusted_proxies") {
			warned++
			if !strings.Contains(line, "peer=127.0.0.1") {
				t.Errorf("the peer is not named: %s", line)
			}
		}
	}
	if warned != 1 || strings.Contains(logs.String(), "203.0.113.9") {
		t.Fatalf("%d warnings:\n%s", warned, logs)
	}
}

func TestNFR_23_H6_07_AHeldBodyDelaysNoReadOnAnyPath(t *testing.T) {
	o, _ := options(t)
	release := make(chan struct{})
	h := boot(t, o, func(ctx context.Context, db *sqlitex.DB, o Options) (http.Handler, error) {
		<-release
		return wireHTTP(ctx, db, o)
	})
	held := func(method, path string) {
		t.Helper()
		conn, err := net.Dial("tcp", h.listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(3 * time.Second))
		io.WriteString(conn, method+" "+path+" HTTP/1.1\r\nHost: hub\r\nContent-Length: 100\r\n\r\nx")
		line := make([]byte, 12)
		if _, err := io.ReadFull(conn, line); err != nil {
			t.Errorf("%s %s waited for its body: %v", method, path, err)
		}
	}
	held("GET", "/")
	close(release)
	await(t, h.url+"/healthz", 200)
	for _, path := range []string{"/", "/js/app.js", "/missing.png", "/healthz", "/api/v1/nope", "/agent/v1/push", "/agent/v1/nope", "/install.sh"} {
		held("GET", path)
		held("HEAD", path)
	}
	h.stop()
	if err := h.wait(t); err != nil {
		t.Fatal(err)
	}
}

func TestFR_SETUP_01_F3_03_H6_07_TheWiredHubReadsTheKeyFromTheEnvironment(t *testing.T) {
	key, err := secrets.Create(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOSTWATCH_MASTER_KEY", key.Recovery())
	o, logs := options(t)
	h := boot(t, o, wireHTTP)
	await(t, h.url+"/healthz", 200)
	h.stop()
	if err := h.wait(t); err != nil {
		t.Fatal(err, logs)
	}
	if _, err := os.Lstat(filepath.Join(o.Config.ConfigDir, "master.key")); !os.IsNotExist(err) {
		t.Fatalf("a key file was made although the environment has the key: %v", err)
	}
}

func TestFR_AUTH_09_H6_07_LoginFailuresAreAuditedOncePerAddressThroughTheHub(t *testing.T) {
	o, _ := options(t)
	o.Config.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}
	var db *sqlitex.DB
	r := boot(t, o, func(ctx context.Context, opened *sqlitex.DB, o Options) (http.Handler, error) {
		db = opened
		return wireHTTP(ctx, opened, o)
	})
	await(t, r.url+"/healthz", http.StatusOK)
	for i := range 4 {
		from(t, r, "203.0.113.5", "/api/v1/auth/login", `{"email":"ada`+string(rune('0'+i))+`@example.test","password":"wrong password here"}`)
	}
	if got := audited(t, db, "user.login_failed"); got != 1 {
		t.Fatalf("%d rows for four failures from one address", got)
	}
	from(t, r, "203.0.113.6", "/api/v1/auth/login", `{"email":"ada@example.test","password":"wrong password here"}`)
	if got := audited(t, db, "user.login_failed"); got != 2 {
		t.Fatalf("%d rows after a second address", got)
	}
}

func TestFR_AUTH_09_H6_07_EnrollmentFailuresAreAuditedOncePerIPv6Prefix(t *testing.T) {
	o, _ := options(t)
	o.Config.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}
	var db *sqlitex.DB
	r := boot(t, o, func(ctx context.Context, opened *sqlitex.DB, o Options) (http.Handler, error) {
		db = opened
		return wireHTTP(ctx, opened, o)
	})
	await(t, r.url+"/healthz", http.StatusOK)
	for _, ip := range []string{"2001:db8:1:2::1", "2001:db8:1:2::2", "2001:db8:1:2:ffff::3"} {
		from(t, r, ip, "/agent/v1/enroll", "{}")
	}
	if got := audited(t, db, "host.enroll_failed"); got != 1 {
		t.Fatalf("%d rows for one /64", got)
	}
	from(t, r, "2001:db8:1:3::1", "/agent/v1/enroll", "{}")
	if got := audited(t, db, "host.enroll_failed"); got != 2 {
		t.Fatalf("%d rows after a second /64", got)
	}
}

func from(t *testing.T, r running, ip, path, body string) {
	t.Helper()
	req, err := http.NewRequest("POST", r.url+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", r.url)
	req.Header.Set("X-Forwarded-For", ip)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatal(path, res.StatusCode)
	}
}

func audited(t *testing.T, db *sqlitex.DB, action string) (n int) {
	t.Helper()
	if err := db.Hostwatch.Reader.Do(t.Context(), func(tx *sqlitex.Tx) error {
		return tx.QueryRow("SELECT count(*) FROM audit_events WHERE action = ?", action).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}
