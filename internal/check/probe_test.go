package check

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/netguard"
)

func broken(t *testing.T) string {
	t.Helper()
	return web(t, func(w http.ResponseWriter, r *http.Request) {
		raw := map[string]string{
			"/101":     "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: x\r\n\r\n",
			"/cut":     "HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\nshort",
			"/garbage": "SSH-2.0-OpenSSH\r\n",
			"/nothing": "",
		}
		if answer, ok := raw[r.URL.Path]; ok {
			c, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				return
			}
			defer c.Close()
			io.WriteString(c, answer)
			if r.URL.Path == "/101" {
				io.Copy(io.Discard, c)
			}
			return
		}
		f := w.(http.Flusher)
		switch r.URL.Path {
		case "/headers":
			f.Flush()
		case "/drip":
			w.Header().Set("Content-Length", "1000")
			for r.Context().Err() == nil {
				io.WriteString(w, "a")
				f.Flush()
				time.Sleep(20 * time.Millisecond)
			}
		}
		<-r.Context().Done()
	})
}

var badServers = []struct {
	path     string
	reason   Code
	status   int
	atTheEnd bool
}{
	{"/drip", Timeout, 200, true},
	{"/headers", Timeout, 200, true},
	{"/mute", Timeout, 0, true},
	{"/101", Status, 101, false},
	{"/cut", Unreachable, 200, false},
	{"/garbage", Unreachable, 0, false},
	{"/nothing", Unreachable, 0, false},
}

func TestFR_CHECK_03_4_BadServersFailWithTheirReason(t *testing.T) {
	url := broken(t)
	for _, c := range badServers {
		t.Run(c.path, func(t *testing.T) {
			s := httpSpec(url + c.path)
			s.Timeout = 300 * time.Millisecond
			expect(t, probe(t, s), c.reason, c.status)
		})
	}
}

func openFiles(t *testing.T) int {
	t.Helper()
	files, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	return len(files)
}

func TestNFR_23_AThousandBrokenProbesLeaveNothingBehind(t *testing.T) {
	url := broken(t)
	_, refusing := heldPort(t, "127.0.0.1", 0)
	untrusted := secureWeb(t, authority{}.issue(t, time.Now().Add(time.Hour), "127.0.0.1"), answer(200, ""))
	silent := silentPort(t, "127.0.0.1", 0)
	resolving(t, nil, 0)
	var specs []Spec
	for _, c := range badServers {
		s := httpSpec(url + c.path)
		s.Timeout = 30 * time.Millisecond
		specs = append(specs, s)
	}
	quiet := tcpSpec(silent)
	quiet.Timeout = 30 * time.Millisecond
	ping := pingSpec("127.0.0.1")
	specs = append(specs, quiet, ping, tcpSpec(refusing), tcpSpec("gone.test:80"), httpSpec("http://gone.test/"),
		httpSpec(untrusted), httpSpec("http://169.254.169.254/"), pingSpec("10.0.0.5"))
	p := prober()
	round := func(n int) {
		for i := range n {
			if got := p.Probe(t.Context(), specs[i%len(specs)]); got.OK != (specs[i%len(specs)].Type == ICMP && specs[i%len(specs)].Target == "127.0.0.1") {
				t.Fatal(specs[i%len(specs)].Target, got.OK, got.Error)
			}
		}
	}
	heap := func() int64 {
		runtime.GC()
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return int64(m.HeapAlloc)
	}
	round(len(specs))
	time.Sleep(200 * time.Millisecond)
	goroutines, files, memory := runtime.NumGoroutine(), openFiles(t), heap()
	round(1000)
	var g, f int
	var grown int64
	for range 120 {
		g, f, grown = runtime.NumGoroutine(), openFiles(t), heap()-memory
		if g <= goroutines && f <= files && grown < 2<<20 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Errorf("goroutines %d to %d, open files %d to %d, heap grew %d bytes", goroutines, g, files, f, grown)
}

func noSuchName(t *testing.T, address string) {
	t.Helper()
	server, err := net.ListenPacket("udp", address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.Close() })
	go func() {
		query := make([]byte, 512)
		for {
			n, from, err := server.ReadFrom(query)
			if err != nil {
				return
			}
			query[2], query[3] = query[2]|0x80, 0x83
			server.WriteTo(query[:n], from)
		}
	}()
}

func TestFR_CHECK_12_AHubWithNoWayOutSaysWhy(t *testing.T) {
	if !inNewNamespace(t, true) {
		return
	}
	if out, err := exec.Command("ip", "route", "show").CombinedOutput(); err == nil && len(out) > 0 {
		t.Fatalf("this namespace has a route out: %s", out)
	}
	ip := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("ip", args...).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
	ip("link", "set", "lo", "up")
	noSuchName(t, "127.0.0.1:53")
	var nameserver string
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, network, nameserver)
	}}
	p := New(netguard.New(func() bool { return false }), clock.Real{})
	for _, nameserver = range []string{"192.0.2.53:53", "127.0.0.1:53"} {
		for name, spec := range map[string]Spec{
			"http to an address": httpSpec("http://192.0.2.1/"),
			"tcp to an address":  tcpSpec(net.JoinHostPort("192.0.2.1", "443")),
			"tcp to IPv6":        tcpSpec("[2001:db8::1]:443"),
			"ping to an address": pingSpec("192.0.2.1"),
			"http to a name":     httpSpec("https://nothing.example.com/"),
			"tcp to a name":      tcpSpec("nothing.example.com:443"),
			"ping to a name":     pingSpec("nothing.example.com"),
		} {
			if got := p.Probe(t.Context(), spec); got.OK || got.Error != HubOffline {
				t.Error(nameserver, name, "ok", got.OK, "error", got.Error, "want", HubOffline)
			}
		}
	}
	ip("route", "add", "default", "dev", "lo")
	if got := p.Probe(t.Context(), tcpSpec("nothing.example.com:443")); got.Error != DNS {
		t.Error("with a route out an unknown name is the target's problem", got.Error)
	}
}
