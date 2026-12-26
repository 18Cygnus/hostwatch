package hub

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/18cygnus/hostwatch/internal/api"
	"github.com/18cygnus/hostwatch/internal/config"
	"github.com/18cygnus/hostwatch/internal/httpx"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func options(t *testing.T) (Options, *syncBuffer) {
	logs := &syncBuffer{}
	return Options{
		Config: config.Hub{Listen: "127.0.0.1:0", ConfigDir: t.TempDir(), DataDir: t.TempDir(), DBReaders: 2},
		Log:    slog.New(slog.NewTextHandler(logs, nil)),
		UI:     fstest.MapFS{"index.html": {Data: []byte("<title>hostwatch</title>")}},
		AppJS:  func() []byte { return []byte("app()") },
	}, logs
}

type running struct {
	url      string
	listener net.Listener
	stop     context.CancelFunc
	done     chan error
}

func boot(t *testing.T, o Options, build builder) running {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	listening := make(chan net.Listener, 1)
	o.Listening = func(l net.Listener) { listening <- l }
	r := running{stop: cancel, done: make(chan error, 1)}
	go func() { r.done <- run(ctx, o, build) }()
	t.Cleanup(cancel)
	select {
	case r.listener = <-listening:
		r.url = "http://" + r.listener.Addr().String()
	case err := <-r.done:
		t.Fatalf("hub did not start: %v", err)
	}
	return r
}

func (r running) wait(t *testing.T) error {
	t.Helper()
	select {
	case err := <-r.done:
		return err
	case <-time.After(20 * time.Second):
		t.Fatal("the hub did not stop")
		return nil
	}
}

func get(t *testing.T, url string) (*http.Response, string) {
	t.Helper()
	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res, string(body)
}

func awaitNot(t *testing.T, url string, status int) *http.Response {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		res, err := http.Get(url)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != status {
			return res
		}
		res.Body.Close()
		if time.Now().After(end) {
			t.Fatalf("%s: still %d", url, status)
		}
	}
}

func await(t *testing.T, url string, status int) (*http.Response, string) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		res, body := get(t, url)
		if res.StatusCode == status {
			return res, body
		}
		if time.Now().After(end) {
			t.Fatalf("%s: status %d %s, want %d", url, res.StatusCode, body, status)
		}
	}
}

func TestFR_HUB_02_H1_02_UnavailableUntilMigratedAndAssembled(t *testing.T) {
	o, _ := options(t)
	release := make(chan struct{})
	h := boot(t, o, func(ctx context.Context, db *sqlitex.DB, o Options) (http.Handler, error) {
		<-release
		return wireHTTP(ctx, db, o)
	})
	for _, path := range []string{"/healthz", "/", "/api/v1/hosts"} {
		res, body := get(t, h.url+path)
		if res.StatusCode != 503 || !strings.Contains(body, `"code":"unavailable"`) || res.Header.Get("Retry-After") == "" || res.Header.Get("Content-Security-Policy") == "" {
			t.Fatalf("%s while starting: %d %s", path, res.StatusCode, body)
		}
	}
	close(release)
	if _, body := await(t, h.url+"/healthz", 200); body != `{"status":"ok"}` {
		t.Fatalf("healthz %s", body)
	}
	h.stop()
	if err := h.wait(t); err != nil {
		t.Fatal(err)
	}
}

func TestFR_HUB_02_H1_02_UnavailableWhenAWriterIsStuck(t *testing.T) {
	for _, file := range []string{"hostwatch.db", "metrics.db"} {
		t.Run(file, func(t *testing.T) {
			o, logs := options(t)
			var db *sqlitex.DB
			h := boot(t, o, func(ctx context.Context, opened *sqlitex.DB, o Options) (http.Handler, error) {
				db = opened
				return wireHTTP(ctx, opened, o)
			})
			await(t, h.url+"/healthz", 200)
			writer := db.Hostwatch.Writer
			if file == "metrics.db" {
				writer = db.Metrics.Writer
			}
			stuck, release := make(chan struct{}), make(chan struct{})
			go writer.Do(context.Background(), func(*sqlitex.Tx) error {
				close(stuck)
				<-release
				return nil
			})
			<-stuck
			res, body := get(t, h.url+"/healthz")
			if res.StatusCode != 503 || strings.Contains(body, file) || strings.Contains(body, "deadline") {
				t.Fatalf("healthz with a stuck writer: %d %s", res.StatusCode, body)
			}
			if !strings.Contains(logs.String(), "not ready") {
				t.Error("the reason is not logged")
			}
			close(release)
			await(t, h.url+"/healthz", 200)
			h.stop()
			if err := h.wait(t); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestFR_HUB_11_H1_01_ServesUIAndHealthOnAnEmptyDirectory(t *testing.T) {
	o, logs := options(t)
	h := boot(t, o, wireHTTP)
	await(t, h.url+"/healthz", 200)
	for path, want := range map[string]string{"/": "<title>hostwatch</title>", "/js/app.js": "app()", "/invite": "<title>hostwatch</title>"} {
		if res, body := get(t, h.url+path); res.StatusCode != 200 || body != want || res.Header.Get("Strict-Transport-Security") != "" {
			t.Errorf("%s: %d %q %v", path, res.StatusCode, body, res.Header)
		}
	}
	if res, err := http.Post(h.url+"/api/v1/backups/settings", "application/json", nil); err != nil || res.StatusCode != 405 {
		t.Errorf("a method the contract lacks: %v %v", res, err)
	}
	h.stop()
	if err := h.wait(t); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(logs.String(), "level=ERROR") || strings.Contains(logs.String(), "level=WARN") {
		t.Errorf("log:\n%s", logs)
	}
	if res, err := http.Get(h.url + "/healthz"); err == nil {
		res.Body.Close()
		t.Error("still listening after stop")
	}
}

func TestAC_SEC_18_FR_HUB_01_SavedPublicURLDecidesHSTSAndWinsOverConfig(t *testing.T) {
	for saved, hsts := range map[string]string{"https://hub.example.test": "max-age=31536000", "http://hub.example.test": ""} {
		o, logs := options(t)
		db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: o.Config.DataDir})
		if err != nil {
			t.Fatal(err)
		}
		err = db.Hostwatch.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
			_, err := tx.Exec("UPDATE hub_settings SET public_url = ?", saved)
			return err
		})
		if err := errors.Join(err, db.Close()); err != nil {
			t.Fatal(err)
		}
		o.Config.PublicURL = "https://configured.example.test"
		h := boot(t, o, wireHTTP)
		await(t, h.url+"/healthz", 200)
		if res, _ := get(t, h.url+"/"); res.Header.Get("Strict-Transport-Security") != hsts {
			t.Errorf("%s: HSTS %q", saved, res.Header.Get("Strict-Transport-Security"))
		}
		if got := logs.String(); !strings.Contains(got, "level=WARN") || !strings.Contains(got, "public_url") {
			t.Errorf("no warning about public_url:\n%s", got)
		}
		h.stop()
		if err := h.wait(t); err != nil {
			t.Fatal(err)
		}
	}
}

func TestFR_HUB_12_H1_11_ShutdownFinishesRequestsStreamsAndQueuedWrites(t *testing.T) {
	o, _ := options(t)
	blocked, release, queued, streaming := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
	h := boot(t, o, func(ctx context.Context, db *sqlitex.DB, o Options) (http.Handler, error) {
		go db.Hostwatch.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
			close(blocked)
			<-release
			_, err := tx.Exec("CREATE TABLE accepted (n INTEGER)")
			return err
		})
		<-blocked
		mux := http.NewServeMux()
		mux.HandleFunc("GET /write", func(w http.ResponseWriter, r *http.Request) {
			close(queued)
			if err := db.Hostwatch.Writer.Do(r.Context(), func(tx *sqlitex.Tx) error {
				_, err := tx.Exec("INSERT INTO accepted VALUES (1)")
				return err
			}); err != nil {
				w.WriteHeader(500)
			}
		})
		mux.Handle("GET /stream", httpx.Stream(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, "hello\n")
			w.(http.Flusher).Flush()
			close(streaming)
			<-r.Context().Done()
			io.WriteString(w, "bye\n")
		})))
		return mux, nil
	})
	await(t, h.url+"/nope", 404)
	stream, err := http.Get(h.url + "/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Body.Close()
	lines := bufio.NewReader(stream.Body)
	lines.ReadString('\n')
	written := make(chan int, 1)
	go func() {
		res, err := http.Get(h.url + "/write")
		if err != nil {
			written <- 0
			return
		}
		res.Body.Close()
		written <- res.StatusCode
	}()
	<-queued
	<-streaming
	begin := time.Now()
	h.stop()
	if last, err := lines.ReadString('\n'); err != nil || last != "bye\n" {
		t.Fatalf("stream was not ended: %q %v", last, err)
	}
	time.Sleep(200 * time.Millisecond)
	close(release)
	if status := <-written; status != 200 {
		t.Fatalf("the request in flight got %d", status)
	}
	if err := h.wait(t); err != nil || time.Since(begin) > 15*time.Second {
		t.Fatalf("stopped after %v: %v", time.Since(begin), err)
	}
	db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: o.Config.DataDir})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var rows int
	var check string
	if err := db.Hostwatch.Reader.Do(t.Context(), func(tx *sqlitex.Tx) error {
		return errors.Join(tx.QueryRow("SELECT count(*) FROM accepted").Scan(&rows), tx.QueryRow("PRAGMA integrity_check").Scan(&check))
	}); err != nil || rows != 1 || check != "ok" {
		t.Fatalf("rows %d, integrity %q, %v", rows, check, err)
	}
}

func TestFR_HUB_12_H1_11_ShutdownIsBoundedWhenAHandlerAndAWriteHang(t *testing.T) {
	o, _ := options(t)
	o.ShutdownTimeout = 2 * time.Second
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
	err := h.wait(t)
	if d := time.Since(begin); d > 2500*time.Millisecond || err == nil {
		t.Fatalf("stopped after %v with %v", d, err)
	}
}

func TestFR_HUB_12_H1_11_ShutdownWhileStartingIsClean(t *testing.T) {
	o, _ := options(t)
	starting := make(chan struct{})
	h := boot(t, o, func(ctx context.Context, _ *sqlitex.DB, _ Options) (http.Handler, error) {
		close(starting)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	<-starting
	h.stop()
	if err := h.wait(t); err != nil {
		t.Fatal(err)
	}
}

func TestH1_12_PortInUse(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	o, _ := options(t)
	o.Config.Listen = taken.Addr().String()
	err = Run(t.Context(), o)
	if err == nil || !strings.Contains(err.Error(), "address already in use") || !strings.Contains(err.Error(), o.Config.Listen) {
		t.Fatalf("error %v", err)
	}
}

func TestFR_HUB_12_H1_11_StreamsOfTheWiredMuxEndOnShutdown(t *testing.T) {
	assembled := newMux
	t.Cleanup(func() { newMux = assembled })
	newMux = func(c api.Config, _ ...map[string]http.Handler) http.Handler {
		return httpx.Stream(c.Closing, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			io.WriteString(w, "bye")
		}))
	}
	o, _ := options(t)
	h := boot(t, o, wireHTTP)
	stream := awaitNot(t, h.url, http.StatusServiceUnavailable)
	defer stream.Body.Close()
	begin := time.Now()
	h.stop()
	if body, err := io.ReadAll(stream.Body); err != nil || string(body) != "bye" {
		t.Fatalf("stream %d was not ended: %q %v", stream.StatusCode, body, err)
	}
	if err := h.wait(t); err != nil || time.Since(begin) > 5*time.Second {
		t.Fatalf("stopped after %v: %v", time.Since(begin), err)
	}
}

func TestFR_HUB_01_H1_05_WiredHubHonoursTrustedProxies(t *testing.T) {
	o, logs := options(t)
	o.Config.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}
	h := boot(t, o, wireHTTP)
	await(t, h.url+"/healthz", 200)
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
	h.stop()
	if err := h.wait(t); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), "client_ip=203.0.113.9 ") {
		t.Fatalf("log:\n%s", logs)
	}
}

func TestFR_HUB_12_H1_11_ADeadListenerStopsStreamsAndProducers(t *testing.T) {
	o, _ := options(t)
	produced := make(chan struct{})
	h := boot(t, o, func(ctx context.Context, _ *sqlitex.DB, _ Options) (http.Handler, error) {
		context.AfterFunc(ctx, func() { close(produced) })
		return httpx.Stream(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			io.WriteString(w, "bye")
		})), nil
	})
	stream := awaitNot(t, h.url, http.StatusServiceUnavailable)
	defer stream.Body.Close()
	begin := time.Now()
	if err := h.listener.Close(); err != nil {
		t.Fatal(err)
	}
	if err := h.wait(t); err == nil || !strings.Contains(err.Error(), "use of closed network connection") || time.Since(begin) > 5*time.Second {
		t.Fatalf("stopped after %v: %v", time.Since(begin), err)
	}
	if body, err := io.ReadAll(stream.Body); err != nil || string(body) != "bye" {
		t.Fatalf("stream was not ended: %q %v", body, err)
	}
	select {
	case <-produced:
	case <-time.After(time.Second):
		t.Fatal("producers were not told to stop")
	}
}
