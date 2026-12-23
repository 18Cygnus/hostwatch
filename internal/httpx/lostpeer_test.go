package httpx

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
)

func serving(t *testing.T, h http.Handler) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(h, slog.New(slog.DiscardHandler))
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return "http://" + ln.Addr().String()
}

func TestNFR_23_Q1_ASlowDownloadIsNotCut(t *testing.T) {
	slowFor := 5 * time.Second
	if asked, err := time.ParseDuration(os.Getenv("HW_SLOW_READ")); err == nil {
		slowFor = asked
	}
	defer func(production time.Duration) { StreamLostAfter = production }(StreamLostAfter)
	StreamLostAfter = time.Second
	const size = 16 << 20
	url := serving(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		NoWriteDeadline(w)
		w.Header().Set("Content-Length", "16777216")
		chunk := make([]byte, 64<<10)
		for range size / len(chunk) {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	}))
	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	got, step := 0, make([]byte, 100)
	for start := time.Now(); time.Since(start) < slowFor; time.Sleep(100 * time.Millisecond) {
		n, err := io.ReadFull(res.Body, step)
		if got += n; err != nil {
			t.Fatal("cut after ", time.Since(start), " and ", got, " bytes: ", err)
		}
	}
	rest, err := io.Copy(io.Discard, res.Body)
	if got += int(rest); err != nil || got != size {
		t.Fatal("a slow download was cut: ", got, " of ", size, " bytes, ", err)
	}
}

func userTimeout(t *testing.T, r *http.Request) (ms int) {
	t.Helper()
	raw, err := r.Context().Value(connKey{}).(syscall.Conn).SyscallConn()
	if err != nil {
		t.Error(err)
		return 0
	}
	raw.Control(func(fd uintptr) { ms, err = syscall.GetsockoptInt(int(fd), syscall.IPPROTO_TCP, tcpUserTimeout) })
	if err != nil {
		t.Error(err)
	}
	return ms
}

func TestFR_HUB_07_Q2_OnlyARunningStreamCarriesTheUserTimeout(t *testing.T) {
	seen := make(chan string, 1)
	report := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- fmt.Sprint(r.RemoteAddr, " ", userTimeout(t, r))
	})
	mux := http.NewServeMux()
	mux.Handle("/plain", report)
	mux.Handle("/stream", Stream(context.Background(), report))
	url := serving(t, mux)
	var peer string
	for i, want := range []struct {
		path string
		ms   int
	}{{"/plain", 0}, {"/stream", 60000}, {"/plain", 0}} {
		res, err := http.Get(url + want.path)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, res.Body)
		res.Body.Close()
		from, ms, _ := strings.Cut(<-seen, " ")
		if i > 0 && from != peer {
			t.Fatal("the connection was not reused, so nothing is proven about reuse: ", from, " after ", peer)
		}
		if peer = from; ms != fmt.Sprint(want.ms) {
			t.Error(want.path, ": TCP_USER_TIMEOUT ", ms, " ms, want ", want.ms)
		}
	}
}
