package httpx

import (
	"bufio"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/netip"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

type peer struct {
	net.Conn
	address string
	closed  bool
}

func (p *peer) RemoteAddr() net.Addr {
	return net.TCPAddrFromAddrPort(netip.AddrPortFrom(netip.MustParseAddr(p.address), 4000))
}

func (p *peer) Close() error {
	p.closed = true
	return nil
}

func limited(files uint64, trusted ...string) (func(string) *peer, func(*peer), *clock.Fake, *logBuffer) {
	s, c, logs := &http.Server{}, testkit.NewClock(), &logBuffer{}
	var prefixes []netip.Prefix
	for _, p := range trusted {
		prefixes = append(prefixes, netip.MustParsePrefix(p))
	}
	LimitConns(s, files, prefixes, c, slog.New(slog.NewTextHandler(logs, nil)))
	open := func(address string) *peer {
		p := &peer{address: address}
		s.ConnState(p, http.StateNew)
		return p
	}
	return open, func(p *peer) { s.ConnState(p, http.StateClosed) }, c, logs
}

func admitted(open func(string) *peer, address func(int) string, tries int) (n int) {
	for i := range tries {
		if !open(address(i)).closed {
			n++
		}
	}
	return n
}

func one(address string) func(int) string { return func(int) string { return address } }

func TestNFR_23_AC_SEC_19_R2A_1_TwoHundredFiftySixConnectionsPerAddress(t *testing.T) {
	for name, c := range map[string]struct {
		address, same, other string
	}{
		"ipv4":          {"192.0.2.1", "::ffff:192.0.2.1", "192.0.2.2"},
		"ipv6 per /64":  {"2001:db8:0:1::1", "2001:db8:0:1:ffff:ffff:ffff:ffff", "2001:db8:0:2::1"},
		"mapped is one": {"::ffff:192.0.2.9", "192.0.2.9", "192.0.2.10"},
	} {
		open, closing, _, _ := limited(1 << 20)
		first := open(c.address)
		if n := admitted(open, one(c.address), 255); n != 255 || first.closed {
			t.Fatalf("%s: %d more admitted, first closed %t", name, n, first.closed)
		}
		if refused := open(c.same); !refused.closed {
			t.Errorf("%s: the 257th connection stays open", name)
		} else {
			closing(refused)
		}
		if !open(c.same).closed {
			t.Errorf("%s: a refused connection that closes makes room", name)
		}
		if open(c.other).closed {
			t.Errorf("%s: %s is refused with another address at its limit", name, c.other)
		}
		closing(first)
		if open(c.same).closed || !open(c.same).closed {
			t.Errorf("%s: one closed connection makes room for one", name)
		}
	}
}

func TestNFR_23_R2A_2_ATrustedProxyHasNoLimitOfItsOwn(t *testing.T) {
	open, _, _, _ := limited(1<<20, "172.30.0.0/24", "fd00::/8")
	for _, address := range []string{"172.30.0.5", "::ffff:172.30.0.6", "fd00::1"} {
		if n := admitted(open, one(address), 300); n != 300 {
			t.Errorf("%s: %d of 300 admitted", address, n)
		}
	}
	open, _, _, _ = limited(1<<20, "172.30.0.0/24")
	if n := admitted(open, one("172.30.1.5"), 300); n != 256 {
		t.Errorf("an address beside the trusted range: %d admitted", n)
	}
}

func TestNFR_23_R2A_3_TheTotalStaysBelowTheFileLimit(t *testing.T) {
	spread := func(i int) string { return fmt.Sprintf("10.%d.%d.1", i>>8, i&255) }
	for files, want := range map[uint64]int{64: 48, 512: 384, 1024: 768, 4096: 1024, 1 << 20: 1024, math.MaxUint64: 1024} {
		for name, trusted := range map[string][]string{"from many addresses": nil, "through a proxy": {"10.0.0.0/8"}} {
			address := spread
			if trusted != nil {
				address = one("10.0.0.1")
			}
			open, closing, _, _ := limited(files, trusted...)
			first := open(address(0))
			if n := admitted(open, func(i int) string { return address(i + 1) }, 5000); first.closed || n+1 != want {
				t.Errorf("%d files, %s: %d admitted, want %d", files, name, n+1, want)
			}
			closing(first)
			if open(address(0)).closed {
				t.Errorf("%d files, %s: no room after a close", files, name)
			}
		}
	}
}

func TestNFR_23_R2A_4_RefusalsAreLoggedOnceAMinute(t *testing.T) {
	open, _, c, logs := limited(1 << 20)
	admitted(open, one("192.0.2.1"), 256)
	if logs.String() != "" {
		t.Fatal(logs)
	}
	admitted(open, one("192.0.2.1"), 40)
	c.Advance(59 * time.Second)
	open("192.0.2.1")
	got := logs.String()
	if strings.Count(got, "\n") != 1 || !strings.Contains(got, "level=WARN") || !strings.Contains(got, "trusted_proxies") || !strings.Contains(got, "peer=192.0.2.1 refused=1 open=256") {
		t.Fatalf("log %q", got)
	}
	c.Advance(time.Second)
	open("192.0.2.1")
	if got := logs.String(); strings.Count(got, "\n") != 2 || !strings.Contains(got, "refused=41 ") {
		t.Fatalf("log %q", got)
	}

	var closing func(*peer)
	open, closing, c, logs = limited(1024)
	admitted(open, one("192.0.2.1"), 256)
	for range 3 {
		open("192.0.2.1")
		held := []*peer{}
		for i := range 513 {
			held = append(held, open(fmt.Sprintf("10.0.%d.%d", i>>8, i&255)))
		}
		if !held[512].closed {
			t.Fatal("the hub is not full")
		}
		for _, p := range held {
			closing(p)
		}
		c.Advance(time.Minute)
	}
	if got := logs.String(); strings.Count(got, "from one address") != 3 || strings.Count(got, "as many open as it takes") != 3 {
		t.Fatalf("one reason hides the other: %q", got)
	}

	open, _, _, logs = limited(64)
	admitted(open, func(i int) string { return fmt.Sprintf("192.0.2.%d", i) }, 49)
	if got := logs.String(); !strings.Contains(got, "as many open as it takes") || strings.Contains(got, "trusted_proxies") || !strings.Contains(got, "peer=192.0.2.48 refused=1 open=48") {
		t.Fatalf("log %q", got)
	}
}

func TestNFR_23_R2A_5_TheServerClosesWhatIsOverTheLimitAndKeepsTheRest(t *testing.T) {
	stream := make(chan struct{})
	t.Cleanup(func() { close(stream) })
	mux := http.NewServeMux()
	mux.Handle("GET /", ok)
	mux.Handle("GET /stream", Stream(t.Context(), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.(http.Flusher).Flush()
		<-stream
		io.WriteString(w, "still here")
	})))
	addr := start(t, mux, func(s *http.Server) {
		LimitConns(s, 1<<20, nil, testkit.NewClock(), slog.New(slog.DiscardHandler))
	})
	ask := func(conn net.Conn, path string) (*http.Response, error) {
		io.WriteString(conn, "GET "+path+" HTTP/1.1\r\nHost: hub\r\n\r\n")
		return http.ReadResponse(bufio.NewReader(conn), nil)
	}
	served := func(conn net.Conn) {
		t.Helper()
		res, err := ask(conn, "/")
		if err != nil || res.StatusCode != 200 {
			t.Fatal(res, err)
		}
		io.Copy(io.Discard, res.Body)
	}

	streaming := dial(t, addr)
	res, err := ask(streaming, "/stream")
	if err != nil || res.StatusCode != 200 {
		t.Fatal(res, err)
	}
	held := make([]net.Conn, 255)
	for i := range held {
		held[i] = dial(t, addr)
		served(held[i])
	}
	if d := closedAfter(t, dial(t, addr)); d > 2*time.Second {
		t.Fatalf("the 257th connection was closed after %v", d)
	}
	other, err := (&net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP("127.0.0.2")}}).Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { other.Close() })
	served(other)
	served(held[0])
	held[1].Close()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if res, err := ask(dial(t, addr), "/"); err == nil && res.StatusCode == 200 {
			break
		} else if time.Now().After(end) {
			t.Fatal("no room after a connection closed", err)
		}
	}
	stream <- struct{}{}
	if body, err := io.ReadAll(io.LimitReader(res.Body, 10)); string(body) != "still here" {
		t.Fatalf("the open stream answered %q %v", body, err)
	}
}

func TestNFR_23_R2A_12_NothingIsKeptForAnAddressThatLeft(t *testing.T) {
	open, closing, _, _ := limited(1 << 20)
	heap := func() int64 {
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return int64(m.HeapAlloc)
	}
	before := heap()
	for i := range 100_000 {
		closing(open(fmt.Sprintf("10.%d.%d.%d", i>>16, i>>8&255, i&255)))
	}
	if grown := heap() - before; grown > 1<<20 {
		t.Errorf("%d bytes kept after 100000 addresses came and went", grown)
	}
	runtime.KeepAlive(closing)
}
