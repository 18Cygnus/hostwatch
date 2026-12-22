package httpx

import (
	"bufio"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func start(t *testing.T, h http.Handler, tune func(*http.Server)) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := NewServer(h, slog.New(slog.DiscardHandler))
	if tune != nil {
		tune(s)
	}
	go s.Serve(ln)
	t.Cleanup(func() { s.Close() })
	return ln.Addr().String()
}

func dial(t *testing.T, addr string) net.Conn {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	conn.SetDeadline(time.Now().Add(30 * time.Second))
	return conn
}

func closedAfter(t *testing.T, conn net.Conn) time.Duration {
	t.Helper()
	begin := time.Now()
	if _, err := io.Copy(io.Discard, conn); err != nil && strings.Contains(err.Error(), "i/o timeout") {
		t.Fatal("the server never closed the connection")
	}
	return time.Since(begin)
}

func TestNFR_23_H1_03_DefaultLimits(t *testing.T) {
	s := NewServer(ok, slog.New(slog.DiscardHandler))
	if s.ReadHeaderTimeout != 10*time.Second || s.ReadTimeout != 30*time.Second || s.WriteTimeout != 60*time.Second || s.IdleTimeout != 120*time.Second {
		t.Fatalf("limits %v %v %v %v", s.ReadHeaderTimeout, s.ReadTimeout, s.WriteTimeout, s.IdleTimeout)
	}
}

func TestAC_SEC_19_H1_03_SlowHeaderIsCutWithinTenSeconds(t *testing.T) {
	t.Parallel()
	conn := dial(t, start(t, ok, nil))
	begin := time.Now()
	go func() {
		for _, b := range []byte("GET / HTTP/1.1\r\nHost: hub\r\nX-Slow: aaaaaaaaaaaaaaaaaaaaaaaa") {
			if _, err := conn.Write([]byte{b}); err != nil {
				return
			}
			time.Sleep(time.Second)
		}
	}()
	closedAfter(t, conn)
	if d := time.Since(begin); d < 9*time.Second || d > 11*time.Second {
		t.Fatalf("closed after %v, want 10s", d)
	}
}

func TestAC_SEC_19_NFR_23_H1_03_HeaderLimitIsSixteenKiB(t *testing.T) {
	addr := start(t, ok, nil)
	for size, want := range map[int]int{15 << 10: 200, 16<<10 + 512: 431, 20 << 10: 431} {
		head := "GET / HTTP/1.1\r\nHost: hub\r\nConnection: close\r\nX-Big: "
		conn := dial(t, addr)
		go io.WriteString(conn, head+strings.Repeat("a", size-len(head)-4)+"\r\n\r\n")
		res, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil {
			t.Fatalf("%d bytes: %v", size, err)
		}
		if res.StatusCode != want {
			t.Errorf("%d bytes: status %d, want %d", size, res.StatusCode, want)
		}
	}
}

func TestNFR_23_H1_03_IdleConnectionIsClosed(t *testing.T) {
	conn := dial(t, start(t, ok, func(s *http.Server) { s.IdleTimeout = time.Second }))
	io.WriteString(conn, "GET / HTTP/1.1\r\nHost: hub\r\n\r\n")
	if d := closedAfter(t, conn); d < 900*time.Millisecond || d > 5*time.Second {
		t.Fatalf("idle connection closed after %v, want the injected 1s", d)
	}
}

func TestNFR_23_H1_04_StreamIsNotCutAndStalledReaderIs(t *testing.T) {
	short := func(s *http.Server) {
		s.ReadHeaderTimeout, s.ReadTimeout, s.WriteTimeout = time.Second, time.Second, time.Second
	}
	chunk := []byte(strings.Repeat("x", 1<<20))
	const chunks = 32
	result := make(chan error, 1)
	big := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var err error
		for i := 0; i < chunks && err == nil; i++ {
			_, err = w.Write(chunk)
		}
		if err == nil {
			err = r.Context().Err()
		}
		result <- err
	})
	for name, c := range map[string]struct {
		handler http.Handler
		cut     bool
	}{"regular route": {big, true}, "stream": {Stream(t.Context(), big), false}} {
		t.Run(name, func(t *testing.T) {
			conn := dial(t, start(t, c.handler, short))
			io.WriteString(conn, "GET / HTTP/1.1\r\nHost: hub\r\nConnection: close\r\n\r\n")
			time.Sleep(3 * time.Second)
			n, _ := io.Copy(io.Discard, conn)
			err := <-result
			if c.cut && (err == nil || n >= chunks<<20) {
				t.Fatalf("stalled reader got %d bytes, handler error %v", n, err)
			}
			if !c.cut && (err != nil || n < chunks<<20) {
				t.Fatalf("stream got %d bytes, handler error %v", n, err)
			}
		})
	}
}
