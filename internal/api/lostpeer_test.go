package api

import (
	"bufio"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/httpx"
)

const lostPeerChild = "HW_LOST_PEER_CHILD"

func TestFR_HUB_07_V2_AStreamLostWithoutResetFreesItsSlot(t *testing.T) {
	if os.Getenv(lostPeerChild) == "" {
		if out, err := exec.Command("unshare", "-rn", "true").CombinedOutput(); err != nil && os.Getenv("CI") == "" {
			t.Skipf("no user namespaces: %v %s", err, out)
		}
		child := exec.Command("unshare", "-rn", os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v", "-test.timeout=1m")
		child.Env = append(os.Environ(), lostPeerChild+"=1")
		out, err := child.CombinedOutput()
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	ip := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("ip", args...).CombinedOutput(); err != nil {
			t.Fatalf("ip %v: %v: %s", args, err, out)
		}
	}
	const hub, client = "192.0.2.1", "192.0.2.2"
	ip("link", "set", "lo", "up")
	ip("addr", "add", hub+"/32", "dev", "lo")
	ip("addr", "add", client+"/32", "dev", "lo")
	httpx.StreamLostAfter = 2 * time.Second
	w := newHubWorld(t)
	admin, _ := w.people(t)
	w.feed.keepalive = 200 * time.Millisecond
	ln, err := net.Listen("tcp", hub+":0")
	if err != nil {
		t.Fatal(err)
	}
	srv := httpx.NewServer(w.handler, slog.New(slog.DiscardHandler))
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	dialer := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(client)}, Timeout: 5 * time.Second}
	conn, err := dialer.DialContext(t.Context(), "tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	fmt.Fprintf(conn, "GET /api/v1/stream HTTP/1.1\r\nHost: hub.example.test\r\nCookie: hw_session=%s\r\n\r\n", admin.cookie)
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	for in := bufio.NewReader(conn); ; {
		line, err := in.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(line, "event: hello") {
			break
		}
	}
	open := func() int {
		w.feed.mu.Lock()
		defer w.feed.mu.Unlock()
		return len(w.feed.open)
	}
	if open() != 1 {
		t.Fatal("no stream is open")
	}
	ip("addr", "del", client+"/32", "dev", "lo")
	lost := time.Now()
	for ; open() != 0; time.Sleep(200 * time.Millisecond) {
		if time.Since(lost) > 30*time.Second {
			t.Fatal("the slot of a lost connection is still taken")
		}
	}
	t.Log("slot free after", time.Since(lost).Round(time.Second))
}
