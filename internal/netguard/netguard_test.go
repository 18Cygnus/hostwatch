package netguard

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

var discard = log.New(io.Discard, "", 0)

const (
	publicHost  = "127.0.0.2"
	privateHost = "127.0.0.3"
	secret      = "s3cr3t-TESTTESTTEST"
)

func guard(allowPrivate func() bool) *Guard {
	g := New(allowPrivate)
	g.seenAs = func(a netip.Addr) netip.Addr {
		switch a.String() {
		case publicHost:
			return netip.MustParseAddr("93.184.216.34")
		case privateHost:
			return netip.MustParseAddr("10.0.0.5")
		}
		return a
	}
	return g
}

func off() bool { return false }

func on() bool { return true }

func deadline(t *testing.T, d time.Duration) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), d)
	t.Cleanup(cancel)
	return ctx
}

func request(t *testing.T, ctx context.Context, method, url string, body io.Reader) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		t.Fatal(err)
	}
	return req
}

func get(t *testing.T, g *Guard, url string, o Options) (*http.Response, error) {
	t.Helper()
	resp, err := g.Do(request(t, deadline(t, 5*time.Second), "GET", url, nil), o)
	if err == nil {
		t.Cleanup(func() { resp.Body.Close() })
	}
	return resp, err
}

func wantCode(t *testing.T, err error, code Code) *Error {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) || e.Code != code {
		t.Fatalf("got %v, want %s", err, code)
	}
	return e
}

type receiver struct {
	net.Listener
	hits atomic.Int32
}

func listen(t *testing.T, address string) *receiver {
	t.Helper()
	l, err := net.Listen("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	r := &receiver{Listener: l}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			r.hits.Add(1)
			c.Close()
		}
	}()
	return r
}

func (r *receiver) port() string {
	_, port, _ := net.SplitHostPort(r.Addr().String())
	return port
}

func unstarted(t *testing.T, address string, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	l, err := net.Listen("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewUnstartedServer(h)
	s.Listener.Close()
	s.Listener = l
	t.Cleanup(s.Close)
	return s
}

func serve(t *testing.T, host string, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	s := unstarted(t, host+":0", h)
	s.Start()
	return s
}

func fakeDNS(answer func(name string) []string) *net.Resolver {
	return &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		client, server := net.Pipe()
		go answerDNS(server, answer)
		return client, nil
	}}
}

func answerDNS(c net.Conn, answer func(string) []string) {
	defer c.Close()
	var size [2]byte
	if _, err := io.ReadFull(c, size[:]); err != nil {
		return
	}
	q := make([]byte, binary.BigEndian.Uint16(size[:]))
	if _, err := io.ReadFull(c, q); err != nil {
		return
	}
	var labels []string
	i := 12
	for q[i] != 0 {
		labels = append(labels, string(q[i+1:i+1+int(q[i])]))
		i += 1 + int(q[i])
	}
	qtype := binary.BigEndian.Uint16(q[i+1:])
	addrs := answer(strings.Join(labels, "."))
	var records []byte
	count := 0
	for _, s := range addrs {
		a := netip.MustParseAddr(s)
		if (a.Is4() && qtype == 1) || (a.Is6() && qtype == 28) {
			count++
			records = append(records, 0xc0, 0x0c)
			records = binary.BigEndian.AppendUint16(records, qtype)
			records = append(records, 0, 1, 0, 0, 0, 0)
			records = binary.BigEndian.AppendUint16(records, uint16(len(a.AsSlice())))
			records = append(records, a.AsSlice()...)
		}
	}
	flags := byte(0x80)
	if len(addrs) == 0 {
		flags = 0x83
	}
	out := append([]byte{0, 0}, q[0], q[1], 0x81, flags, 0, 1, 0, byte(count), 0, 0, 0, 0)
	out = append(out, q[12:i+5]...)
	out = append(out, records...)
	binary.BigEndian.PutUint16(out, uint16(len(out)-2))
	c.Write(out)
}

func names(table map[string][]string) *net.Resolver {
	return fakeDNS(func(name string) []string { return table[name] })
}

func TestAC_SEC_09_ForbiddenTargetsAreRefusedOnSaveAndOnConnect(t *testing.T) {
	v4, v6 := listen(t, "127.0.0.1:0"), listen(t, "[::1]:0")
	for _, allow := range []func() bool{off, on} {
		g := guard(allow)
		g.resolver = names(map[string][]string{"meta.test": {"169.254.169.254"}, "loop.test": {"127.0.0.1", "::1"}})
		for _, host := range []string{
			"127.0.0.1", "127.9.9.9", "[::1]", "0.0.0.0", "[::]", "0.1.2.3",
			"169.254.169.254", "192.0.0.192", "168.63.129.16", "100.100.100.200", "[fd00:ec2::254]", "[fe80::1]", "224.0.0.1", "[ff02::1]", "239.1.1.1", "255.255.255.255", "240.0.0.1",
			"[::ffff:127.0.0.1]", "[::ffff:169.254.169.254]",
			"2130706433", "0x7f.1", "0X7F000001", "127.1", "0177.0.0.1", "127.0.0.1.", "example.0x",
			"localhost", "meta.test", "loop.test",
		} {
			port := v4.port()
			if host == "[::1]" || host == "[::]" {
				port = v6.port()
			}
			t.Run(fmt.Sprint(host, "/private=", allow()), func(t *testing.T) {
				url := "http://" + host + ":" + port + "/hook?key=" + secret
				wantCode(t, g.CheckURL(deadline(t, 5*time.Second), url), BlockedTarget)
				_, err := get(t, g, url, Options{MaxRedirects: 5})
				wantCode(t, err, BlockedTarget)
				_, err = g.Dial(deadline(t, 5*time.Second), host+":"+port)
				wantCode(t, err, BlockedTarget)
				_, err = g.Resolve(deadline(t, 5*time.Second), strings.Trim(host, "[]"))
				wantCode(t, err, BlockedTarget)
			})
		}
	}
	if n := v4.hits.Load() + v6.hits.Load(); n != 0 {
		t.Fatalf("%d connections reached a forbidden target", n)
	}
}

func TestAC_SEC_09_SchemesCredentialsAndMalformedTargets(t *testing.T) {
	g := guard(on)
	ctx := deadline(t, time.Second)
	for url, want := range map[string]error{
		"file:///etc/passwd":               ErrInvalidTarget,
		"gopher://93.184.216.34/":          ErrInvalidTarget,
		"ftp://93.184.216.34/":             ErrInvalidTarget,
		"htps://93.184.216.34/":            ErrInvalidTarget,
		"//93.184.216.34/":                 ErrInvalidTarget,
		"93.184.216.34/health":             ErrInvalidTarget,
		"example.test:8080/health":         ErrInvalidTarget,
		"localhost:3000":                   ErrInvalidTarget,
		"":                                 ErrInvalidTarget,
		"http://93.184.216.34:0/":          ErrInvalidTarget,
		"http://93.184.216.34:65536/":      ErrInvalidTarget,
		"https://93.184.216.34:99999/":     ErrInvalidTarget,
		"http:///path":                     ErrInvalidTarget,
		"http://:80/":                      ErrInvalidTarget,
		"http://[::1":                      ErrInvalidTarget,
		"http://a b/":                      ErrInvalidTarget,
		"http://user:pw@93.184.216.34/":    ErrCredentials,
		"https://user@93.184.216.34/":      ErrCredentials,
		"http://" + secret + "@host.test/": ErrCredentials,
	} {
		err := g.CheckURL(ctx, url)
		e := wantCode(t, err, BlockedTarget)
		other := ErrCredentials
		if want == ErrCredentials {
			other = ErrInvalidTarget
		}
		if !errors.Is(err, want) || errors.Is(err, other) {
			t.Errorf("%q: got %v, want %v", url, errors.Unwrap(err), want)
		}
		if e.Error() != "blocked_target" {
			t.Errorf("%q: message %q", url, e.Error())
		}
	}
	for _, url := range []string{"http://93.184.216.34/", "http://93.184.216.34:1/", "https://93.184.216.34:65535/"} {
		if err := g.CheckURL(ctx, url); err != nil {
			t.Errorf("%q: %v", url, err)
		}
	}
	for _, url := range []string{"file:///etc/passwd", "gopher://93.184.216.34/", "http://user:pw@" + publicHost + "/", "http://" + publicHost + ":99999/"} {
		_, err := g.Do(request(t, ctx, "GET", url, nil), Options{})
		wantCode(t, err, BlockedTarget)
	}
	for _, address := range []string{":80", "no-port", "[::1]", publicHost + ":", publicHost + ":0", publicHost + ":65536", publicHost + ":abc", publicHost + ":http"} {
		_, err := g.Dial(ctx, address)
		wantCode(t, err, BlockedTarget)
		if !errors.Is(err, ErrInvalidTarget) {
			t.Errorf("Dial(%q) = %v", address, errors.Unwrap(err))
		}
	}
}

func TestFR_CHECK_12_NonASCIIHostsAreRefusedAtEveryDoor(t *testing.T) {
	g := guard(on)
	g.resolver = fakeDNS(func(string) []string { return []string{publicHost} })
	s := serve(t, publicHost, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://"+r.URL.Query().Get("to"), http.StatusFound)
	})
	ctx := deadline(t, 5*time.Second)
	for _, host := range []string{"münchen.test", "①②⑦.0.0.1", "ⓛⓞⓒⓐⓛⓗⓞⓢⓣ"} {
		_, resolved := g.Resolve(ctx, host)
		_, dialed := g.Dial(ctx, host+":80")
		_, done := g.Do(request(t, ctx, "GET", "http://"+host+"/", nil), Options{})
		_, redirected := g.Do(request(t, ctx, "GET", s.URL+"/?to="+host, nil), Options{MaxRedirects: 1})
		for door, err := range map[string]error{"save": g.CheckURL(ctx, "http://"+host+"/"), "resolve": resolved, "dial": dialed, "do": done, "redirect": redirected} {
			wantCode(t, err, BlockedTarget)
			if !errors.Is(err, ErrInvalidTarget) || !strings.Contains(errors.Unwrap(err).Error(), "xn--") {
				t.Errorf("%s %q: %v", door, host, errors.Unwrap(err))
			}
		}
	}
	for _, url := range []string{"http://m%C3%BCnchen.test/", "http://münchen.test:8080/path"} {
		if err := g.CheckURL(ctx, url); !errors.Is(err, ErrInvalidTarget) {
			t.Error(url, err)
		}
	}
	if err := g.CheckURL(ctx, "http://xn--mnchen-3ya.test/gr%C3%BC%C3%9Fe?q=ü"); err != nil {
		t.Error("the punycode form:", err)
	}
}

func TestFR_CHECK_12_ADNS64AnswerDoesNotBlockAPublicName(t *testing.T) {
	g := guard(off)
	g.resolver = names(map[string][]string{"dual.test": {"8.8.8.8", "64:ff9b::808:808"}, "inside.test": {"8.8.8.8", "64:ff9b::a00:5"}})
	if err := g.CheckURL(deadline(t, time.Second), "http://dual.test/"); err != nil {
		t.Fatal(err)
	}
	wantCode(t, g.CheckURL(deadline(t, time.Second), "http://inside.test/"), BlockedTarget)
}

func TestFR_CHECK_12_AddressPolicy(t *testing.T) {
	const (
		never = iota
		private
		public
	)
	table := map[string]int{
		"8.8.8.8": public, "93.184.216.34": public, "172.15.255.255": public, "172.32.0.1": public,
		"100.63.255.255": public, "100.128.0.0": public, "192.167.1.1": public, "11.0.0.1": public,
		"128.0.0.1": public, "126.255.255.255": public, "169.253.1.1": public, "223.255.255.255": public, "1.0.0.1": public,
		"2001:4860:4860::8888": public, "2606:4700::1111": public, "3fff::1": public,
		"10.0.0.5": private, "172.16.0.1": private, "172.31.255.255": private, "192.168.1.1": private,
		"100.64.0.0": private, "100.100.100.199": private, "100.100.100.201": private, "100.127.255.255": private,
		"100.100.100.200": never, "::ffff:100.100.100.200": never, "64:ff9b::6464:64c8": never, "2002:6464:64c8::1": never,
		"fc00::1": private, "fd00:ec2::253": private, "fd00:ec2::255": private, "fd00:ec2::254": never, "64:ff9b::808:808": public, "64:ff9b::a00:5": private,
		"64:ff9b::c0a8:101": private,
		"192.0.0.0":         never, "192.0.0.192": never, "192.0.0.255": never, "191.255.255.255": public, "192.0.1.0": public,
		"168.63.129.16": never, "168.63.129.15": public, "168.63.129.17": public,
		"::ffff:168.63.129.16": never, "64:ff9b::a83f:8110": never, "2002:c000:c0::": never,
		"::ffff:10.0.0.5": private, "2002:a00:5::1": private, "::ffff:100.100.1.1": private,
		"0.0.0.0": never, "0.255.255.255": never, "127.0.0.1": never, "127.255.255.255": never,
		"169.254.0.1": never, "169.254.169.254": never, "224.0.0.251": never, "240.0.0.1": never, "255.255.255.255": never,
		"::": never, "::1": never, "fe80::1": never, "ff02::1": never, "fec0::1": never, "100::1": never,
		"4000::1": never, "1fff::1": never, "::7f00:1": never, "::808:808": never, "::ffff:0:7f00:1": never,
		"64:ff9b:1::a00:5": never, "64:ff9b::7f00:1": never, "64:ff9b::a9fe:a9fe": never, "64:ff9b::": never,
		"2002:7f00:1::1": never, "2002:a9fe:a9fe::": never,
		"::ffff:127.0.0.1": never, "::ffff:169.254.169.254": never, "::ffff:0.0.0.0": never,
		"fe80::1%eth0": never, "fd00::1%eth0": never, "2001:4860:4860::8888%lo": never,
	}
	for s, class := range table {
		a := netip.MustParseAddr(s)
		for _, allow := range []bool{false, true} {
			want := class == public || class == private && allow
			if got := New(func() bool { return allow }).permits(a); got != want {
				t.Errorf("%s with allow_private_targets=%v: permitted %v", s, allow, got)
			}
		}
	}
	if New(off).permits(netip.Addr{}) {
		t.Error("the zero address is permitted")
	}
}

func TestFR_CHECK_05_ResolveGivesAnIPv4LiteralAsIPv4(t *testing.T) {
	addrs, err := guard(off).Resolve(deadline(t, time.Second), "8.8.8.8")
	if err != nil || len(addrs) != 1 || addrs[0] != netip.MustParseAddr("8.8.8.8") {
		t.Fatal(addrs, err)
	}
}

func TestFR_CHECK_12_ControlRefusesWhatItCannotParse(t *testing.T) {
	for _, address := range []string{"", "example.test:80", "93.184.216.34"} {
		wantCode(t, New(on).control("tcp4", address, nil), BlockedTarget)
	}
	if err := New(off).control("tcp4", "93.184.216.34:443", nil); err != nil {
		t.Fatal(err)
	}
}

func TestFR_CHECK_12_PrivateNameOnlyWhenAllowed(t *testing.T) {
	s := serve(t, privateHost, func(http.ResponseWriter, *http.Request) {})
	url := "http://nas.test:" + s.URL[strings.LastIndex(s.URL, ":")+1:]
	resolver := names(map[string][]string{"nas.test": {privateHost}})
	g := guard(off)
	g.resolver = resolver
	wantCode(t, g.CheckURL(deadline(t, time.Second), url), BlockedTarget)
	_, err := get(t, g, url, Options{})
	wantCode(t, err, BlockedTarget)
	g = guard(on)
	g.resolver = resolver
	if err := g.CheckURL(deadline(t, time.Second), url); err != nil {
		t.Fatal(err)
	}
	if _, err := get(t, g, url, Options{}); err != nil {
		t.Fatal(err)
	}
	addrs, err := g.Resolve(deadline(t, time.Second), "nas.test")
	if err != nil || len(addrs) != 1 || addrs[0] != netip.MustParseAddr(privateHost) {
		t.Fatal(addrs, err)
	}
}

func TestFR_CHECK_12_AC_SEC_09_RebindingBetweenSaveAndConnect(t *testing.T) {
	forbidden := listen(t, "127.0.0.1:0")
	var lookups atomic.Int32
	g := guard(off)
	g.resolver = fakeDNS(func(name string) []string {
		if name != "flip.test" {
			return nil
		}
		if lookups.Add(1) <= 2 {
			return []string{publicHost}
		}
		return []string{"127.0.0.1"}
	})
	url := "http://flip.test:" + forbidden.port()
	if err := g.CheckURL(deadline(t, time.Second), url); err != nil {
		t.Fatal(err)
	}
	_, err := get(t, g, url, Options{})
	wantCode(t, err, BlockedTarget)
	_, err = g.Dial(deadline(t, time.Second), "flip.test:"+forbidden.port())
	wantCode(t, err, BlockedTarget)
	if forbidden.hits.Load() != 0 {
		t.Fatal("the rebound address was reached")
	}
}

func TestFR_CHECK_12_MixedAnswerConnectsOnlyToTheCheckedAddress(t *testing.T) {
	var reached atomic.Int32
	forbidden := listen(t, "127.0.0.1:0")
	port := forbidden.port()
	unstarted(t, publicHost+":"+port, func(http.ResponseWriter, *http.Request) { reached.Add(1) }).Start()
	g := guard(off)
	g.resolver = names(map[string][]string{"mixed.test": {"127.0.0.1", publicHost}})
	wantCode(t, g.CheckURL(deadline(t, time.Second), "http://mixed.test:"+port), BlockedTarget)
	if _, err := get(t, g, "http://mixed.test:"+port, Options{}); err != nil {
		t.Fatal(err)
	}
	if reached.Load() != 1 || forbidden.hits.Load() != 0 {
		t.Fatal("reached", reached.Load(), "forbidden", forbidden.hits.Load())
	}
	g.resolver = names(map[string][]string{"mixed.test": {publicHost, "169.254.169.254"}})
	wantCode(t, g.CheckURL(deadline(t, time.Second), "http://mixed.test:"+port), BlockedTarget)
}

func TestAC_SEC_09_RedirectsAreCheckedAtEveryHop(t *testing.T) {
	forbidden := listen(t, "127.0.0.1:0")
	s := serve(t, publicHost, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, r.URL.Query().Get("to"), http.StatusFound)
	})
	g := guard(off)
	g.resolver = names(map[string][]string{"inside.test": {"10.0.0.5"}})
	for _, to := range []string{
		"http://169.254.169.254/latest/meta-data/",
		"http://127.0.0.1:" + forbidden.port() + "/",
		"http://2130706433:" + forbidden.port() + "/",
		"http://0x7f.1:" + forbidden.port() + "/",
		"http://inside.test/",
		"http://user:pw@" + publicHost + "/",
		"file:///etc/passwd",
		"gopher://" + publicHost + "/",
	} {
		t.Run(to, func(t *testing.T) {
			resp, err := get(t, g, s.URL+"/?to="+to, Options{MaxRedirects: 5})
			wantCode(t, err, BlockedTarget)
			if resp != nil {
				t.Fatal("a response came with the error")
			}
		})
	}
	if forbidden.hits.Load() != 0 {
		t.Fatal("a redirect reached a forbidden target")
	}
}

func TestFR_CHECK_12_AtMostFiveRedirects(t *testing.T) {
	var served atomic.Int32
	s := serve(t, publicHost, func(w http.ResponseWriter, r *http.Request) {
		served.Add(1)
		var n int
		fmt.Sscan(r.URL.Query().Get("n"), &n)
		if n > 0 {
			http.Redirect(w, r, fmt.Sprintf("/?n=%d", n-1), http.StatusMovedPermanently)
		}
	})
	g := guard(off)
	for _, c := range []struct {
		hops, max int
		status    int
		code      Code
		served    int32
	}{
		{5, 5, 200, "", 6},
		{6, 5, 0, HTTP3xx, 6},
		{6, 10, 0, HTTP3xx, 6},
		{2, 2, 200, "", 3},
		{3, 2, 0, HTTP3xx, 3},
		{3, 0, 301, "", 1},
		{3, -1, 301, "", 1},
	} {
		served.Store(0)
		resp, err := get(t, g, fmt.Sprintf("%s/?n=%d", s.URL, c.hops), Options{MaxRedirects: c.max})
		if c.code != "" {
			if e := wantCode(t, err, c.code); e.Status != 301 || e.Error() != "http_3xx (301)" {
				t.Errorf("%+v: %v", c, e)
			}
		} else if err != nil || resp.StatusCode != c.status {
			t.Errorf("%+v: %v %v", c, resp, err)
		}
		if served.Load() != c.served {
			t.Errorf("%+v: %d requests", c, served.Load())
		}
	}
}

func TestFR_NOTIF_10_SecretsStayOnTheFirstOrigin(t *testing.T) {
	type seen struct{ auth, custom, referer, cookie, agent string }
	var got sync.Map
	record := func(key string, r *http.Request) {
		got.Store(key, seen{r.Header.Get("Authorization"), r.Header.Get("X-Key"), r.Referer(), r.Header.Get("Cookie"), r.UserAgent()})
	}
	other := serve(t, publicHost, func(w http.ResponseWriter, r *http.Request) { record("other", r) })
	s := serve(t, publicHost, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/same" {
			record("same", r)
			return
		}
		http.Redirect(w, r, r.URL.Query().Get("to"), http.StatusTemporaryRedirect)
	})
	g := guard(off)
	for _, to := range []string{"same", other.URL + "/"} {
		req := request(t, deadline(t, time.Second), "GET", s.URL+"/?token="+secret+"&to="+to, nil)
		req.Header.Set("Authorization", secret)
		req.Header.Set("X-Key", secret)
		req.Header.Set("Cookie", "a="+secret)
		req.Header.Set("User-Agent", "hostwatch/test")
		resp, err := g.Do(req, Options{MaxRedirects: 5})
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	same, _ := got.Load("same")
	if v := same.(seen); v.auth != secret || v.custom != secret || v.agent != "hostwatch/test" {
		t.Error("headers lost on the same origin", v)
	}
	cross, _ := got.Load("other")
	if v := cross.(seen); v != (seen{agent: "hostwatch/test"}) {
		t.Errorf("another origin got %+v", v)
	}
	resp, err := get(t, g, s.URL+"/?to="+other.URL+"/", Options{MaxRedirects: 1})
	if err != nil || resp.StatusCode != 200 {
		t.Fatal(resp, err)
	}
	if cross, _ = got.Load("other"); cross.(seen).agent != "Go-http-client/1.1" {
		t.Error("a request without a User-Agent of its own sent", cross.(seen).agent)
	}
}

type sniffed struct {
	net.Listener
	tls *tls.Config
}

type peeked struct {
	net.Conn
	r *bufio.Reader
}

func (p peeked) Read(b []byte) (int, error) { return p.r.Read(b) }

func (s sniffed) Accept() (net.Conn, error) {
	c, err := s.Listener.Accept()
	if err != nil {
		return nil, err
	}
	p := peeked{c, bufio.NewReader(c)}
	if first, err := p.r.Peek(1); err == nil && first[0] == 0x16 {
		return tls.Server(p, s.tls), nil
	}
	return p, nil
}

func TestFR_NOTIF_10_HTTPSToHTTPDropsHeadersOnTheSameHostAndPort(t *testing.T) {
	l, err := net.Listen("tcp", publicHost+":0")
	if err != nil {
		t.Fatal(err)
	}
	var overHTTP atomic.Value
	server := &http.Server{ErrorLog: discard, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil && r.URL.Path == "/plain" {
			overHTTP.Store(r.Header.Get("Authorization") + r.Referer())
			return
		}
		http.Redirect(w, r, "http://"+r.Host+"/plain", http.StatusFound)
	})}
	go server.Serve(sniffed{l, &tls.Config{Certificates: []tls.Certificate{certificate(t, time.Hour, publicHost)}}})
	defer server.Close()
	req := request(t, deadline(t, 5*time.Second), "GET", "https://"+l.Addr().String(), nil)
	req.Header.Set("Authorization", secret)
	resp, err := guard(off).Do(req, Options{MaxRedirects: 1, SkipTLSVerify: true})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if overHTTP.Load() != "" {
		t.Fatalf("sent over http: %q", overHTTP.Load())
	}
}

func TestFR_NOTIF_10_OnlyGETAndHEADFollowRedirects(t *testing.T) {
	var posted, followed atomic.Int32
	other := serve(t, publicHost, func(http.ResponseWriter, *http.Request) { followed.Add(1) })
	s := serve(t, publicHost, func(w http.ResponseWriter, r *http.Request) {
		posted.Add(1)
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	})
	g := guard(off)
	for _, method := range []string{"POST", "PUT", "DELETE"} {
		resp, err := g.Do(request(t, deadline(t, time.Second), method, s.URL, strings.NewReader(secret)), Options{MaxRedirects: 5})
		if err != nil || resp.StatusCode != 307 {
			t.Fatal(method, resp, err)
		}
		resp.Body.Close()
	}
	if posted.Load() != 3 || followed.Load() != 0 {
		t.Fatal(posted.Load(), followed.Load())
	}
	resp, err := g.Do(request(t, deadline(t, time.Second), "HEAD", s.URL, nil), Options{MaxRedirects: 5})
	if err != nil || resp.StatusCode != 200 || followed.Load() != 1 {
		t.Fatal("HEAD", resp, err, followed.Load())
	}
	resp.Body.Close()
}

func TestFR_CHECK_12_AllowPrivateIsReadForEveryConnection(t *testing.T) {
	var allow atomic.Bool
	var conns atomic.Int32
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	l, err := net.Listen("tcp", privateHost+":0")
	if err != nil {
		t.Fatal(err)
	}
	s.Listener.Close()
	s.Listener = l
	s.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			conns.Add(1)
		}
	}
	s.Start()
	defer s.Close()
	g := guard(allow.Load)
	for i, want := range []bool{false, true, false, true} {
		allow.Store(want)
		_, err := get(t, g, s.URL, Options{})
		if want && err != nil {
			t.Fatal(i, err)
		}
		if !want {
			wantCode(t, err, BlockedTarget)
		}
	}
	if conns.Load() != 2 {
		t.Fatal("connections:", conns.Load())
	}
}

func TestFR_CHECK_12_ARedirectHopIsANewCheckedConnection(t *testing.T) {
	var allow atomic.Bool
	allow.Store(true)
	var after atomic.Int32
	s := serve(t, privateHost, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/next" {
			after.Add(1)
			return
		}
		allow.Store(false)
		http.Redirect(w, r, "/next", http.StatusFound)
	})
	_, err := get(t, guard(allow.Load), s.URL, Options{MaxRedirects: 5})
	wantCode(t, err, BlockedTarget)
	if after.Load() != 0 {
		t.Fatal("the second hop reused the first connection")
	}
}

func TestAC_SEC_10_ProxyEnvironmentIsIgnored(t *testing.T) {
	if os.Getenv("NETGUARD_FRESH_PROCESS") == "" {
		cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v")
		cmd.Env = append(os.Environ(), "NETGUARD_FRESH_PROCESS=1")
		if out, err := cmd.CombinedOutput(); err != nil || !bytes.Contains(out, []byte("--- PASS: "+t.Name())) {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	proxy := listen(t, publicHost+":0")
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"} {
		t.Setenv(name, "http://"+proxy.Addr().String())
	}
	t.Setenv("NO_PROXY", "nothing.test")
	t.Setenv("no_proxy", "nothing.test")
	s := serve(t, publicHost, func(http.ResponseWriter, *http.Request) {})
	port := s.URL[strings.LastIndex(s.URL, ":")+1:]
	g := guard(off)
	g.resolver = names(map[string][]string{"hook.test": {publicHost}, "gone.test": {"10.0.0.5"}})
	resp, err := get(t, g, "http://hook.test:"+port, Options{})
	if err != nil || resp.StatusCode != 200 {
		t.Fatal(resp, err)
	}
	_, err = get(t, g, "https://hook.test:"+port, Options{})
	wantCode(t, err, TLSFailed)
	_, err = get(t, g, "http://gone.test/", Options{})
	wantCode(t, err, BlockedTarget)
	if proxy.hits.Load() != 0 {
		t.Fatal("the proxy was used")
	}
}

func raw(t *testing.T, handle func(net.Conn)) string {
	t.Helper()
	l, err := net.Listen("tcp", publicHost+":0")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	done := make(chan struct{})
	t.Cleanup(func() {
		close(done)
		l.Close()
		wg.Wait()
	})
	wg.Go(func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			wg.Go(func() {
				defer c.Close()
				stop := make(chan struct{})
				defer close(stop)
				go func() {
					select {
					case <-done:
						c.Close()
					case <-stop:
					}
				}()
				c.Read(make([]byte, 4096))
				handle(c)
			})
		}
	})
	return "http://" + l.Addr().String() + "/hook?key=" + secret
}

func settles(t *testing.T, before int) {
	t.Helper()
	for end := time.Now().Add(12 * time.Second); runtime.NumGoroutine() > before; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			buf := make([]byte, 1<<20)
			t.Fatalf("%d goroutines, had %d\n%s", runtime.NumGoroutine(), before, buf[:runtime.Stack(buf, true)])
		}
	}
}

func drain(c net.Conn) { io.Copy(io.Discard, c) }

func TestNFR_23_SlowReceiversStopAtTheDeadline(t *testing.T) {
	cases := map[string]struct {
		url  string
		body bool
	}{
		"silent":          {url: raw(t, drain)},
		"silent over TLS": {url: strings.Replace(raw(t, drain), "http:", "https:", 1)},
		"half a header": {url: raw(t, func(c net.Conn) {
			io.WriteString(c, "HTTP/1.1 200 OK\r\nX-A: ")
			drain(c)
		})},
		"a body that never ends": {url: raw(t, func(c net.Conn) {
			io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\nabc")
			drain(c)
		}), body: true},
		"a client that stops reading": {url: raw(t, func(c net.Conn) { time.Sleep(time.Second) })},
	}
	before := runtime.NumGoroutine()
	g := guard(off)
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			var send io.Reader
			if name == "a client that stops reading" {
				send = bytes.NewReader(make([]byte, 32<<20))
			}
			resp, err := g.Do(request(t, deadline(t, 300*time.Millisecond), "POST", c.url, send), Options{})
			if c.body {
				if err != nil {
					t.Fatal(err)
				}
				_, err = io.ReadAll(resp.Body)
				resp.Body.Close()
			}
			e := wantCode(t, err, Timeout)
			if took := time.Since(start); took < 250*time.Millisecond || took > 3*time.Second {
				t.Error("stopped after", took)
			}
			if e.Error() != "timeout" {
				t.Error(e)
			}
		})
	}
	settles(t, before)
}

func TestNFR_23_SwitchingProtocolsCannotOutliveTheDeadline(t *testing.T) {
	url := raw(t, func(c net.Conn) {
		io.WriteString(c, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: x\r\n\r\n")
		drain(c)
	})
	before := runtime.NumGoroutine()
	req := request(t, deadline(t, 300*time.Millisecond), "GET", url, nil)
	done := make(chan error, 1)
	go func() {
		resp, err := guard(off).Do(req, Options{})
		if err == nil {
			_, err = io.ReadAll(resp.Body)
			resp.Body.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if e := wantCode(t, err, ConnectFailed); e.Status != 101 {
			t.Error(e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the call outlived its deadline")
	}
	settles(t, before)
}

func TestNFR_23_CancelEndsTheCallAndKeepsItsCause(t *testing.T) {
	url := raw(t, drain)
	before := runtime.NumGoroutine()
	for _, scheme := range []string{"http", "https"} {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		time.AfterFunc(100*time.Millisecond, cancel)
		start := time.Now()
		_, err := guard(off).Do(request(t, ctx, "GET", strings.Replace(url, "http", scheme, 1), nil), Options{})
		wantCode(t, err, Timeout)
		if !errors.Is(err, context.Canceled) || time.Since(start) > time.Second {
			t.Fatal(err, time.Since(start))
		}
	}
	settles(t, before)
}

func TestNFR_23_FiftyMiBBodyIsCutAtOneMiB(t *testing.T) {
	chunk := bytes.Repeat([]byte("a"), 32<<10)
	s := serve(t, publicHost, func(w http.ResponseWriter, _ *http.Request) {
		for range 50 << 20 / len(chunk) {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	})
	g := guard(off)
	before := runtime.NumGoroutine()
	var was, is runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&was)
	resp, err := g.Do(request(t, deadline(t, 10*time.Second), "GET", s.URL, nil), Options{})
	if err != nil {
		t.Fatal(err)
	}
	n, err := io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	runtime.ReadMemStats(&is)
	if n != 1<<20 || err != nil {
		t.Fatal(n, err)
	}
	if grew := is.TotalAlloc - was.TotalAlloc; grew > 2<<20 {
		t.Errorf("allocated %d bytes", grew)
	}
	settles(t, before)
}

func TestNFR_23_CompressedBodiesAreNotExpanded(t *testing.T) {
	var bomb bytes.Buffer
	z := gzip.NewWriter(&bomb)
	z.Write(make([]byte, 50<<20))
	z.Close()
	var accept atomic.Value
	s := serve(t, publicHost, func(w http.ResponseWriter, r *http.Request) {
		accept.Store(r.Header.Get("Accept-Encoding"))
		w.Header().Set("Content-Encoding", "gzip")
		w.Write(bomb.Bytes())
	})
	resp, err := get(t, guard(off), s.URL, Options{})
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(resp.Body)
	if err != nil || !bytes.Equal(got, bomb.Bytes()) || accept.Load() != "" {
		t.Fatal(len(got), bomb.Len(), accept.Load(), err)
	}
}

func TestNFR_23_EndlessHeadersAreCut(t *testing.T) {
	url := raw(t, func(c net.Conn) {
		io.WriteString(c, "HTTP/1.1 200 OK\r\n")
		line := []byte("X-A: " + strings.Repeat("a", 1000) + "\r\n")
		for {
			if _, err := c.Write(line); err != nil {
				return
			}
		}
	})
	before := runtime.NumGoroutine()
	var was, is runtime.MemStats
	runtime.ReadMemStats(&was)
	start := time.Now()
	_, err := get(t, guard(off), url, Options{})
	runtime.ReadMemStats(&is)
	wantCode(t, err, ConnectFailed)
	if took := time.Since(start); took > 2*time.Second || is.TotalAlloc-was.TotalAlloc > 2<<20 {
		t.Error(took, is.TotalAlloc-was.TotalAlloc)
	}
	settles(t, before)
}

func certificate(t *testing.T, left time.Duration, host string) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: host},
		NotBefore:    time.Now().Add(-48 * time.Hour),
		NotAfter:     time.Now().Add(left),
		IPAddresses:  []net.IP{net.ParseIP(host)},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func tlsServer(t *testing.T, cert tls.Certificate, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	l, err := net.Listen("tcp", publicHost+":0")
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewUnstartedServer(h)
	s.Listener.Close()
	s.Listener = l
	s.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	s.Config.ErrorLog = discard
	s.StartTLS()
	t.Cleanup(s.Close)
	return s
}

func refusing(t *testing.T) string {
	t.Helper()
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { syscall.Close(fd) })
	if err := syscall.Bind(fd, &syscall.SockaddrInet4{Addr: netip.MustParseAddr(publicHost).As4()}); err != nil {
		t.Fatal(err)
	}
	bound, err := syscall.Getsockname(fd)
	if err != nil {
		t.Fatal(err)
	}
	return net.JoinHostPort(publicHost, strconv.Itoa(bound.(*syscall.SockaddrInet4).Port))
}

func TestFR_CHECK_12_RequestsSpeakHTTP11ToAServerThatOffersMore(t *testing.T) {
	s := unstarted(t, publicHost+":0", func(http.ResponseWriter, *http.Request) {})
	s.EnableHTTP2 = true
	s.StartTLS()
	resp, err := get(t, guard(off), s.URL, Options{SkipTLSVerify: true})
	if err != nil || resp.Proto != "HTTP/1.1" {
		t.Fatal(resp, err)
	}
}

func TestAC_SEC_22_EveryFailureIsAFixedCodeWithoutTheURL(t *testing.T) {
	refused := refusing(t)
	expired := tlsServer(t, certificate(t, -time.Hour, publicHost), nil)
	wrongName := tlsServer(t, certificate(t, time.Hour, "93.184.216.34"), nil)
	g := guard(off)
	g.resolver = names(nil)
	query := "/hook?key=" + secret
	for _, c := range []struct {
		name, url, message string
		code               Code
		cause              func(error) bool
	}{
		{"DNS", "http://no-such-name.test" + query, "dns_failed", DNSFailed, nil},
		{"refused", "http://" + refused + query, "connect_failed", ConnectFailed,
			func(err error) bool { return errors.Is(err, syscall.ECONNREFUSED) }},
		{"reset", raw(t, func(c net.Conn) { c.(*net.TCPConn).SetLinger(0) }), "connect_failed", ConnectFailed, nil},
		{"not HTTP", raw(t, func(c net.Conn) {
			io.WriteString(c, "SSH-2.0 "+secret+"\r\n")
			drain(c)
		}), "connect_failed", ConnectFailed, nil},
		{"bad Location", raw(t, func(c net.Conn) {
			io.WriteString(c, "HTTP/1.1 302 Found\r\nLocation: http://[::1/"+secret+"\r\nContent-Length: 0\r\n\r\n")
			drain(c)
		}), "connect_failed", ConnectFailed, nil},
		{"TLS expired", expired.URL + query, "tls_failed", TLSFailed, func(err error) bool {
			var v *tls.CertificateVerificationError
			var invalid x509.CertificateInvalidError
			return errors.As(err, &v) && errors.As(err, &invalid) && invalid.Reason == x509.Expired && len(v.UnverifiedCertificates) == 1
		}},
		{"TLS wrong name", wrongName.URL + query, "tls_failed", TLSFailed, func(err error) bool {
			var name x509.HostnameError
			return errors.As(err, &name)
		}},
		{"HTTPS to a plain server", strings.Replace(raw(t, func(c net.Conn) {
			io.WriteString(c, "HTTP/1.1 400 Bad Request\r\n\r\n")
			drain(c)
		}), "http:", "https:", 1), "tls_failed", TLSFailed, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := get(t, g, c.url, Options{MaxRedirects: 5})
			e := wantCode(t, err, c.code)
			if e.Error() != c.message || e.Status != 0 {
				t.Error(e.Error(), e.Status)
			}
			if c.cause != nil && !c.cause(err) {
				t.Errorf("cause %v", errors.Unwrap(err))
			}
			for u := err; u != nil; u = errors.Unwrap(u) {
				if strings.Contains(u.Error(), secret) || strings.Contains(u.Error(), "/hook") {
					t.Errorf("the chain names the target: %v", u)
				}
			}
		})
	}
}

func TestNFR_23_DNSThatNeverAnswersIsATimeout(t *testing.T) {
	g := guard(off)
	g.resolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		client, server := net.Pipe()
		go drain(server)
		return client, nil
	}}
	before := runtime.NumGoroutine()
	short := func() context.Context { return deadline(t, 200*time.Millisecond) }
	_, resolved := g.Resolve(short(), "slow.test")
	_, dialed := g.Dial(short(), "slow.test:80")
	_, done := g.Do(request(t, short(), "GET", "http://slow.test/", nil), Options{})
	for _, err := range []error{resolved, dialed, done, g.CheckURL(short(), "http://slow.test/")} {
		wantCode(t, err, Timeout)
	}
	settles(t, before)
}

func TestFR_NOTIF_05_StatusCodes(t *testing.T) {
	for status, want := range map[int]string{
		200: "", 204: "", 299: "",
		101: "connect_failed (101)", 199: "connect_failed (199)", 600: "connect_failed (600)",
		300: "http_3xx (300)", 399: "http_3xx (399)",
		400: "http_4xx (400)", 499: "http_4xx (499)",
		500: "http_5xx (500)", 599: "http_5xx (599)",
	} {
		err := StatusError(status)
		if want == "" {
			if err != nil {
				t.Error(status, err)
			}
			continue
		}
		var e *Error
		if !errors.As(err, &e) || e.Error() != want || e.Status != status {
			t.Errorf("%d: %v", status, err)
		}
	}
}

func TestNFR_23_EveryCallNeedsADeadline(t *testing.T) {
	r := listen(t, publicHost+":0")
	g := guard(off)
	body := &closeSpy{Reader: strings.NewReader("x")}
	req := request(t, context.Background(), "POST", "http://"+r.Addr().String(), body)
	for _, err := range []error{
		second(g.Do(req, Options{})),
		second(g.Dial(context.Background(), r.Addr().String())),
		second(g.Resolve(context.Background(), publicHost)),
		g.CheckURL(context.Background(), "http://"+publicHost),
	} {
		if !errors.Is(err, errNoDeadline) {
			t.Error(err)
		}
	}
	if r.hits.Load() != 0 || !body.closed {
		t.Error("hits", r.hits.Load(), "closed", body.closed)
	}
}

type closeSpy struct {
	io.Reader
	closed bool
}

func (c *closeSpy) Close() error { c.closed = true; return nil }

func second[T any](_ T, err error) error { return err }

func TestFR_CHECK_12_RefusedRequestsCloseTheirBody(t *testing.T) {
	body := &closeSpy{Reader: strings.NewReader("x")}
	_, err := guard(off).Do(request(t, deadline(t, time.Second), "POST", "http://user:pw@"+publicHost, body), Options{})
	wantCode(t, err, BlockedTarget)
	if !body.closed {
		t.Fatal("body left open")
	}
}

func TestFR_CHECK_04_DialBoundsTheConnection(t *testing.T) {
	url := raw(t, drain)
	address := url[len("http://"):strings.Index(url, "/hook")]
	c, err := guard(off).Dial(deadline(t, 200*time.Millisecond), address)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, err = c.Read(make([]byte, 1))
	var timeout net.Error
	if !errors.As(err, &timeout) || !timeout.Timeout() {
		t.Fatal(err)
	}
}

func TestFR_CHECK_04_DialFailuresAreFixedCodes(t *testing.T) {
	refused := refusing(t)
	g := guard(off)
	g.resolver = names(nil)
	_, err := g.Dial(deadline(t, time.Second), refused)
	wantCode(t, err, ConnectFailed)
	if !errors.Is(err, syscall.ECONNREFUSED) {
		t.Error(errors.Unwrap(err))
	}
	_, err = g.Dial(deadline(t, time.Second), "gone.test:80")
	wantCode(t, err, DNSFailed)
	past, cancel := context.WithTimeout(context.Background(), -time.Second)
	defer cancel()
	_, err = g.Dial(past, refused)
	wantCode(t, err, Timeout)
	canceled, cancel := context.WithTimeout(context.Background(), time.Second)
	cancel()
	_, err = g.Dial(canceled, refused)
	if !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
}

func TestFR_CHECK_12_ANumericTypoIsAnInvalidTarget(t *testing.T) {
	g := guard(on)
	ctx := deadline(t, time.Second)
	for _, host := range []string{"192.168.1.300", "192.168.1", "10.0.0.256", "2130706433", "0x7f.1"} {
		_, resolveErr := g.Resolve(ctx, host)
		_, dialErr := g.Dial(ctx, host+":80")
		for door, err := range map[string]error{"save": g.CheckURL(ctx, "http://"+host+"/"), "resolve": resolveErr, "dial": dialErr} {
			wantCode(t, err, BlockedTarget)
			if !errors.Is(err, ErrInvalidTarget) {
				t.Errorf("%s %q: %v is not an invalid target", door, host, errors.Unwrap(err))
			}
		}
	}
}

func TestFR_BACKUP_05_OnlyACallThatAsksForItReadsMoreThanOneMiB(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(make([]byte, 3<<20))
	}))
	defer server.Close()
	for _, tt := range []struct{ asked, got int64 }{{0, 1 << 20}, {2 << 20, 2 << 20}, {4 << 20, 3 << 20}} {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := PermitLoopback().Do(req, Options{MaxBody: tt.asked})
		if err != nil {
			t.Fatal(err)
		}
		n, err := io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		cancel()
		if n != tt.got || err != nil {
			t.Errorf("MaxBody %d: read %d bytes, %v, want %d", tt.asked, n, err, tt.got)
		}
	}
}
