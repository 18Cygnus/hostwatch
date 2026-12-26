package heartbeat

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/netguard"
	"github.com/18cygnus/hostwatch/internal/secrets"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

const secretPath = "/ping/TESTTESTTESTSECRET"

var epoch = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)

type locked struct {
	mu  sync.Mutex
	out bytes.Buffer
}

func (l *locked) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.out.Write(p)
}

func (l *locked) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.out.String()
}

type sickness struct {
	code string
	why  error
}

type world struct {
	sender    *Sender
	db        *sqlitex.DB
	key       secrets.Key
	clock     *clock.Fake
	logs      *locked
	sick      atomic.Pointer[sickness]
	published atomic.Int32
	calls     atomic.Int32
	answer    atomic.Pointer[http.HandlerFunc]
	url       string
}

func newWorld(t *testing.T) *world {
	t.Helper()
	db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: t.TempDir(), Readers: 2})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	key, err := secrets.Create(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &world{db: db, key: key, clock: clock.NewFake(epoch), logs: &locked{}}
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.calls.Add(1)
		if h := w.answer.Load(); h != nil {
			(*h)(rw, r)
		}
	}))
	t.Cleanup(server.Close)
	w.url = server.URL + secretPath
	w.sender = &Sender{DB: db, Key: key, Client: testkit.Guard(), Clock: w.clock, Log: slog.New(slog.NewTextHandler(w.logs, nil)),
		Publish: func(name string, _ any) {
			if name == "hub.status_changed" {
				w.published.Add(1)
			}
		},
		Health: func(context.Context) (string, error) {
			if sick := w.sick.Load(); sick != nil {
				return (*sick).code, (*sick).why
			}
			return "", nil
		}}
	return w
}

func (w *world) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if err := w.db.Hostwatch.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
		_, err := tx.Exec(query, args...)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func (w *world) store(t *testing.T, url string) {
	t.Helper()
	w.exec(t, "UPDATE hub_settings SET heartbeat_url_enc = ?, heartbeat_key_id = ?",
		w.key.Seal(secrets.HeartbeatURL(), []byte(url)), w.key.ID())
}

func (w *world) respond(h http.HandlerFunc) { w.answer.Store(&h) }

func (w *world) meta(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	if err := w.db.Metrics.Reader.Do(context.Background(), func(tx *sqlitex.Tx) error {
		rows, err := tx.Query("SELECT key, value FROM metrics_meta WHERE key GLOB 'heartbeat.*'")
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k, v string
			if err := rows.Scan(&k, &v); err != nil {
				return err
			}
			out[k] = v
		}
		return rows.Err()
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

const at = "1798761600"

func TestFR_HUB_05_AHealthyHubCallsTheURLWithGET(t *testing.T) {
	w := newWorld(t)
	var method, path, agent atomic.Value
	w.respond(func(_ http.ResponseWriter, r *http.Request) {
		method.Store(r.Method)
		path.Store(r.URL.Path)
		agent.Store(r.UserAgent())
	})
	w.store(t, w.url)
	w.sender.Beat(t.Context())
	if w.calls.Load() != 1 || method.Load() != "GET" || path.Load() != secretPath || !strings.HasPrefix(agent.Load().(string), "hostwatch/") {
		t.Fatal(w.calls.Load(), method.Load(), path.Load(), agent.Load())
	}
	got := w.meta(t)
	if got["heartbeat.last_ok"] != at || got["heartbeat.last_ping_at"] != at || got["heartbeat.last_error"] != "" || len(got) != 2 {
		t.Fatal(got)
	}
	if w.published.Load() != 1 {
		t.Fatal("published ", w.published.Load())
	}
}

func TestFR_HUB_14_AC_SEC_17_AnUnhealthyHubDoesNotCall(t *testing.T) {
	w := newWorld(t)
	w.store(t, w.url)
	why := errors.New("alert engine not seen for 2 minutes")
	if w.sender.Held() != "" {
		t.Fatal(w.sender.Held())
	}
	w.sick.Store(&sickness{"alert_engine_stalled", why})
	for range 3 {
		w.sender.Beat(t.Context())
	}
	got := w.meta(t)
	if w.calls.Load() != 0 || len(got) != 0 || w.sender.Held() != "alert_engine_stalled" || w.published.Load() != 1 {
		t.Fatal(w.calls.Load(), got, w.sender.Held(), w.published.Load())
	}
	if n := strings.Count(w.logs.String(), why.Error()); n != 1 {
		t.Fatal("the same reason is logged once, got ", n, w.logs)
	}
	w.sick.Store(&sickness{"database_failing", errors.New("database is full")})
	w.sender.Beat(t.Context())
	if w.sender.Held() != "database_failing" || w.published.Load() != 2 {
		t.Fatal("another reason: ", w.sender.Held(), w.published.Load())
	}
	w.sick.Store(nil)
	w.sender.Beat(t.Context())
	if w.calls.Load() != 1 || w.sender.Held() != "" || !strings.Contains(w.logs.String(), "heartbeat works again") {
		t.Fatal(w.calls.Load(), w.sender.Held(), w.logs)
	}
}

func TestFR_HUB_14_B4_07_ARemovedURLHoldsNothingBack(t *testing.T) {
	w := newWorld(t)
	w.store(t, w.url)
	w.sick.Store(&sickness{"database_failing", errors.New("database is full")})
	w.sender.Beat(t.Context())
	w.exec(t, "UPDATE hub_settings SET heartbeat_url_enc = NULL")
	w.sender.Beat(t.Context())
	if w.sender.Held() != "" || w.published.Load() != 2 {
		t.Fatal(w.sender.Held(), w.published.Load())
	}
}

func TestFR_HUB_14_AHubThatCannotStoreStillSaysWhyItHoldsTheCall(t *testing.T) {
	w := newWorld(t)
	w.store(t, w.url)
	if err := w.db.Metrics.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
		_, err := tx.Exec("CREATE TRIGGER full BEFORE INSERT ON metrics_meta BEGIN SELECT RAISE(ABORT, 'database or disk is full'); END")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	w.sick.Store(&sickness{"database_failing", errors.New("metrics.db: no space left on device")})
	for range 3 {
		w.sender.Beat(t.Context())
	}
	if n := strings.Count(w.logs.String(), "level=WARN"); n != 1 || w.published.Load() != 1 || w.sender.Held() != "database_failing" {
		t.Fatal(n, w.published.Load(), w.sender.Held(), w.logs)
	}
	w.sick.Store(nil)
	w.sender.Beat(t.Context())
	if w.calls.Load() != 1 || !strings.Contains(w.logs.String(), "heartbeat result not stored") || w.sender.Held() != "" {
		t.Fatal(w.calls.Load(), w.sender.Held(), w.logs)
	}
}

func TestFR_HUB_05_AFailedCallIsRecordedAndForgottenWhenItWorksAgain(t *testing.T) {
	w := newWorld(t)
	w.store(t, w.url)
	followed := atomic.Int32{}
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { followed.Add(1) }))
	defer elsewhere.Close()
	for code, want := range map[int]string{500: "http_5xx (500)", 404: "http_4xx (404)", 302: "http_3xx (302)"} {
		w.respond(func(rw http.ResponseWriter, r *http.Request) { http.Redirect(rw, r, elsewhere.URL, code) })
		w.sender.Beat(t.Context())
		if got := w.meta(t); got["heartbeat.last_error"] != want || got["heartbeat.last_ping_at"] != at || got["heartbeat.last_ok"] != "" {
			t.Fatal(code, got)
		}
	}
	if followed.Load() != 0 {
		t.Fatal("a redirect was followed")
	}
	w.respond(func(http.ResponseWriter, *http.Request) {})
	w.sender.Beat(t.Context())
	if got := w.meta(t); got["heartbeat.last_error"] != "" || got["heartbeat.last_ok"] != at {
		t.Fatal(got)
	}
}

func TestFR_HUB_05_B4_05_NeitherTheURLNorTheTokenReachesTheLogOrTheDatabase(t *testing.T) {
	w := newWorld(t)
	for url, want := range map[string]string{
		"http://10.0.0.1" + secretPath:                "blocked_target",
		"http://169.254.169.254" + secretPath:         "blocked_target",
		"http://user:pass@example.test" + secretPath:  "blocked_target",
		"http://[::1" + secretPath:                    "blocked_target",
		"http://a b" + secretPath:                     "blocked_target",
		"http://\x00" + secretPath:                    "blocked_target",
		"ftp://example.test" + secretPath:             "blocked_target",
		"http://hostwatch.invalid" + secretPath:       "dns_failed",
		"http://127.0.0.1:1" + secretPath:             "connect_failed",
		strings.Replace(w.url, "http:", "https:", 1):  "tls_failed",
		"http://" + strings.Repeat("a", 70) + ".test": "dns_failed",
	} {
		w.store(t, url)
		w.sender.Beat(t.Context())
		got := w.meta(t)["heartbeat.last_error"]
		if got != want && !(want == "dns_failed" && got == "timeout") {
			t.Errorf("%q: %q, want %q", url, got, want)
		}
	}
	all := w.logs.String()
	for _, v := range w.meta(t) {
		all += v
	}
	if strings.Contains(all, "TESTTESTTESTSECRET") || strings.Contains(all, "user:pass") {
		t.Fatal(all)
	}
}

func TestFR_HUB_05_B4_05_AnEndlessBodyIsNotRead(t *testing.T) {
	w := newWorld(t)
	written := make(chan int64, 1)
	w.respond(func(rw http.ResponseWriter, _ *http.Request) {
		n, _ := io.Copy(rw, io.LimitReader(zeros{}, 100<<20))
		written <- n
	})
	w.store(t, w.url)
	w.sender.Beat(t.Context())
	if got := w.meta(t); got["heartbeat.last_ok"] != at {
		t.Fatal(got)
	}
	if n := <-written; n > 16<<20 {
		t.Fatal("the hub took ", n)
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { return len(p), nil }

type deadlines struct {
	left  []time.Duration
	inner Client
}

func (d *deadlines) Do(r *http.Request, o netguard.Options) (*http.Response, error) {
	deadline, _ := r.Context().Deadline()
	d.left = append(d.left, time.Until(deadline))
	return d.inner.Do(r, o)
}

func TestFR_HUB_05_ACallMayTakeTenSeconds(t *testing.T) {
	w := newWorld(t)
	seen := &deadlines{inner: testkit.Guard()}
	w.sender.Client = seen
	w.store(t, w.url)
	w.sender.Beat(t.Context())
	if len(seen.left) != 1 || seen.left[0] > 10*time.Second || seen.left[0] < 9*time.Second {
		t.Fatal(seen.left)
	}
}

func TestFR_HUB_05_AStoppingHubRecordsNothing(t *testing.T) {
	w := newWorld(t)
	ctx, cancel := context.WithCancel(t.Context())
	w.respond(func(_ http.ResponseWriter, r *http.Request) {
		cancel()
		<-r.Context().Done()
	})
	w.store(t, w.url)
	w.sender.Beat(ctx)
	if got := w.meta(t); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestFR_HUB_05_AResultForAReplacedURLIsDropped(t *testing.T) {
	w := newWorld(t)
	w.store(t, w.url)
	w.respond(func(rw http.ResponseWriter, _ *http.Request) {
		w.store(t, w.url+"/new")
		rw.WriteHeader(500)
	})
	w.sender.Beat(t.Context())
	if got := w.meta(t); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestFR_HUB_04_05_NoURLOrAnUnreadableOneMeansNoCall(t *testing.T) {
	w := newWorld(t)
	w.sender.Health = func(context.Context) (string, error) {
		t.Error("health was checked with nothing to call")
		return "", nil
	}
	w.sender.Beat(t.Context())
	w.store(t, w.url)
	w.exec(t, "UPDATE hub_settings SET heartbeat_needs_reentry = 1")
	w.sender.Beat(t.Context())
	w.exec(t, "UPDATE hub_settings SET heartbeat_needs_reentry = 0, heartbeat_url_enc = x'0001'")
	w.sender.Beat(t.Context())
	if w.calls.Load() != 0 || len(w.meta(t)) != 0 {
		t.Fatal(w.calls.Load(), w.meta(t))
	}
}

func TestFR_HUB_05_B4_04_OneCallEvery60SecondsAndNoBurstAfterAPause(t *testing.T) {
	w := newWorld(t)
	w.store(t, w.url)
	ctx, cancel := context.WithCancel(t.Context())
	timers := &counted{Fake: w.clock}
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.sender.Run(ctx, timers)
	}()
	defer func() { cancel(); <-done }()
	waiting := func(n int32) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); timers.armed.Load() < n; time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("armed ", timers.armed.Load())
			}
		}
	}
	calls := func(n int32) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); w.calls.Load() < n; time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		if got := w.calls.Load(); got != n {
			t.Fatalf("%d calls, want %d", got, n)
		}
	}
	waiting(1)
	w.clock.Advance(59 * time.Second)
	calls(0)
	w.clock.Advance(time.Second)
	calls(1)
	waiting(2)
	w.clock.Advance(8 * time.Hour)
	calls(2)
	waiting(3)
	w.clock.Jump(-24 * time.Hour)
	w.clock.Advance(time.Minute)
	calls(3)
	waiting(4)
	if !slices.Equal(timers.asked, slices.Repeat([]time.Duration{time.Minute}, 4)) {
		t.Fatal(timers.asked)
	}
}

type counted struct {
	*clock.Fake
	armed atomic.Int32
	asked []time.Duration
}

func (c *counted) After(d time.Duration) <-chan time.Time {
	fire := c.Fake.After(d)
	c.asked = append(c.asked, d)
	c.armed.Add(1)
	return fire
}

func TestFR_HUB_05_B4_07_AFailedCallReachesTheStreamAndARecoveryIsLoggedOnce(t *testing.T) {
	w := newWorld(t)
	w.store(t, w.url)
	w.respond(func(rw http.ResponseWriter, _ *http.Request) { rw.WriteHeader(500) })
	w.sender.Beat(t.Context())
	if w.published.Load() != 1 {
		t.Fatal("published ", w.published.Load())
	}
	w.respond(func(http.ResponseWriter, *http.Request) {})
	for range 3 {
		w.sender.Beat(t.Context())
	}
	if n := strings.Count(w.logs.String(), "heartbeat works again"); n != 1 {
		t.Fatal(n, w.logs)
	}
}
