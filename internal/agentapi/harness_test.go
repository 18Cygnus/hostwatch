package agentapi_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/agentapi"
	"github.com/18cygnus/hostwatch/internal/api"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/httpx"
	"github.com/18cygnus/hostwatch/internal/ids"
	"github.com/18cygnus/hostwatch/internal/ingest"
	"github.com/18cygnus/hostwatch/internal/secrets"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

type hub struct {
	t       testing.TB
	dir     string
	clock   *clock.Fake
	db      *sqlitex.DB
	service *ingest.Service
	agents  *agentapi.API
	observe func(context.Context)
	server  *httptest.Server
	logs    *logBuffer
	ip      atomic.Int32
	tokens  atomic.Int32
}

func newHub(t testing.TB) *hub {
	h := &hub{t: t, dir: t.TempDir(), clock: testkit.NewClock(), logs: &logBuffer{}}
	h.start()
	t.Cleanup(h.stop)
	return h
}

func (h *hub) start() {
	h.t.Helper()
	ctx := context.Background()
	db, err := sqlitex.Open(ctx, sqlitex.Options{Dir: h.dir, Readers: 2})
	if err != nil {
		h.t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(h.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	service, err := ingest.New(ctx, db, h.clock, log)
	if err != nil {
		h.t.Fatal(err)
	}
	agents := agentapi.New(service, h.clock, log)
	mux := api.Mux(api.Config{
		Clock: h.clock,
		Authorize: func(w http.ResponseWriter, r *http.Request, rt api.Route) (*http.Request, string, *httpx.Problem) {
			if strings.HasPrefix(rt.Path, "/agent/") {
				return agents.Authorize(w, r, rt.MinRole)
			}
			return r, "", nil
		},
	}, api.AccountHandlers(nil, nil, nil), api.SetupHandlers(nil, nil, nil, secrets.Key{}, ""), api.InventoryHandlers(nil, nil, nil, nil, nil),
		api.HubHandlers(nil, nil, secrets.Key{}, nil, nil, clock.Real{}, nil), api.RuleHandlers(nil, nil, nil, nil, nil), api.CheckHandlers(nil, nil, nil, nil, nil, clock.Real{}, nil),
		api.ChannelHandlers(nil, nil, secrets.Key{}, nil, nil, nil, clock.Real{}, nil), api.IncidentHandlers(nil, nil, nil, nil, nil), api.SilenceHandlers(nil, nil, nil, nil, nil),
		api.BackupHandlers(nil, nil, nil, secrets.Key{}, nil, "", nil, nil, clock.Real{}, nil),
		map[string]http.Handler{"getHealth": api.Health(log, writersAlive(db)), "getStream": http.NotFoundHandler()}, agents.Handlers())
	h.db, h.service, h.agents = db, service, agents
	wrapped := httpx.Wrap(mux, httpx.Options{
		Log: log, Clock: h.clock, PublicURL: func() string { return "" },
		TrustedProxies: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")},
	})
	h.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.observe != nil {
			h.observe(r.Context())
		}
		wrapped.ServeHTTP(w, r)
	}))
	h.server.Client().Timeout = slowdown * 10 * time.Second
}

func writersAlive(db *sqlitex.DB) func(context.Context) error {
	return func(ctx context.Context) error {
		nothing := func(*sqlitex.Tx) error { return nil }
		return errors.Join(db.Hostwatch.Writer.Do(ctx, nothing), db.Metrics.Writer.Do(ctx, nothing))
	}
}

func hold(do func(context.Context, func(*sqlitex.Tx) error) error) (release func()) {
	held, done, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(finished)
		do(context.Background(), func(*sqlitex.Tx) error {
			close(held)
			<-done
			return nil
		})
	}()
	<-held
	return sync.OnceFunc(func() {
		close(done)
		<-finished
	})
}

func (h *hub) logged(message string) bool { return strings.Contains(h.logs.String(), message) }

func (h *hub) stop() {
	h.server.Close()
	h.db.Close()
}

func (h *hub) restart() {
	h.stop()
	h.start()
}

func (h *hub) exec(file sqlitex.File, query string, args ...any) {
	h.t.Helper()
	err := file.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
		_, err := tx.Exec(query, args...)
		return err
	})
	if err != nil {
		h.t.Fatal(err)
	}
}

func (h *hub) remove(id string) {
	h.t.Helper()
	h.service.Revoke(id)
	err := h.db.Hostwatch.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
		_, err := tx.Exec("DELETE FROM hosts WHERE id = ?", id)
		return err
	})
	if err = errors.Join(err, h.service.Sweep(context.Background(), id)); err != nil {
		h.t.Error(err)
	}
}

func (h *hub) settings(assignments string, args ...any) {
	h.t.Helper()
	h.exec(h.db.Hostwatch, "UPDATE hub_settings SET "+assignments, args...)
}

func (h *hub) rows(file sqlitex.File, query string, args ...any) (out []string) {
	h.t.Helper()
	err := file.Reader.Do(context.Background(), func(tx *sqlitex.Tx) error {
		rows, err := tx.Query(query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		columns, err := rows.Columns()
		if err != nil {
			return err
		}
		for rows.Next() {
			values := make([]any, len(columns))
			pointers := make([]any, len(columns))
			for i := range values {
				pointers[i] = &values[i]
			}
			if err := rows.Scan(pointers...); err != nil {
				return err
			}
			parts := make([]string, len(values))
			for i, v := range values {
				if v == nil {
					v = "NULL"
				}
				parts[i] = fmt.Sprint(v)
			}
			out = append(out, strings.Join(parts, "|"))
		}
		return rows.Err()
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return out
}

func (h *hub) config(query string, args ...any) []string {
	h.t.Helper()
	return h.rows(h.db.Hostwatch, query, args...)
}

func (h *hub) metrics(query string, args ...any) []string {
	h.t.Helper()
	return h.rows(h.db.Metrics, query, args...)
}

func (h *hub) want(got []string, want ...string) {
	h.t.Helper()
	if !slices.Equal(got, want) {
		h.t.Fatalf("got %q, want %q", got, want)
	}
}

func hash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

type tokenOptions struct {
	ttl     time.Duration
	group   any
	tags    string
	revoked bool
}

func (h *hub) token(o tokenOptions) string {
	h.t.Helper()
	token := fmt.Sprintf("hwe_TESTTESTTEST%031d", h.tokens.Add(1))
	now := h.clock.Now()
	var revoked any
	if o.revoked {
		revoked = now.Unix()
	}
	if o.ttl == 0 {
		o.ttl = time.Hour
	}
	if o.tags == "" {
		o.tags = "[]"
	}
	h.exec(h.db.Hostwatch, `INSERT INTO enrollment_tokens (id, token_hash, token_prefix, default_group_id, default_tag_ids_json, expires_at, revoked_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, ids.New(ids.Token, now), hash(token), token[:8], o.group, o.tags, now.Add(o.ttl).Unix(), revoked)
	return token
}

type reply struct {
	status int
	header http.Header
	body   map[string]any
	raw    []byte
}

func (r reply) code() string {
	code, _ := r.body["code"].(string)
	return code
}

func (r reply) num(field string) int {
	v, _ := r.body[field].(float64)
	return int(v)
}

func (r reply) flag(field string) bool {
	v, _ := r.body[field].(bool)
	return v
}

func (r reply) text(field string) string {
	v, _ := r.body[field].(string)
	return v
}

func (h *hub) do(method, path, bearer, ip string, body []byte, header ...string) reply {
	req, err := http.NewRequest(method, h.server.URL+path, bytes.NewReader(body))
	if err != nil {
		panic(err)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if ip != "" {
		req.Header.Set("X-Forwarded-For", ip)
	}
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	res, err := h.server.Client().Do(req)
	if err != nil {
		h.t.Error(err)
		return reply{body: map[string]any{}}
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		h.t.Error(err)
	}
	out := reply{status: res.StatusCode, header: res.Header, raw: raw, body: map[string]any{}}
	json.Unmarshal(raw, &out.body)
	return out
}

func (h *hub) freshIP() string {
	n := h.ip.Add(1)
	return fmt.Sprintf("10.%d.%d.%d", n>>16&255, n>>8&255, n&255)
}

func encode(v any) []byte {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return data
}

type object = map[string]any

func hostFacts(name string) object {
	return object{
		"hostname": name, "os_name": "Ubuntu 24.04", "arch": "arm64", "cores": 4,
		"ram_total_bytes": 8 << 30, "disk_total_bytes": 80 << 30, "addresses": []string{"203.0.113.17"},
	}
}

func enrollBody(name string) object {
	return object{"protocol_version": 1, "agent_version": "0.1.0", "host": hostFacts(name)}
}

func (h *hub) enrollRaw(token string, body any) reply {
	return h.do("POST", "/agent/v1/enroll", token, h.freshIP(), encode(body))
}

type agent struct {
	h                *hub
	id, secret, name string
	ip               string
}

func (h *hub) enroll(name string) *agent {
	h.t.Helper()
	res := h.enrollRaw(h.token(tokenOptions{}), enrollBody(name))
	if res.status != http.StatusCreated {
		h.t.Fatalf("enroll %s: %d %s", name, res.status, res.raw)
	}
	return &agent{h: h, id: res.text("host_id"), secret: res.text("agent_secret"), name: res.text("name")}
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func sample(ts time.Time) object {
	return object{
		"ts": stamp(ts), "interval_seconds": 15, "cpu_pct": 42.5, "load1": 1.5, "load5": 1.25, "load15": 1,
		"mem_total_bytes": 8 << 30, "mem_available_bytes": 3 << 30, "swap_total_bytes": 0, "swap_used_bytes": 0,
		"disks": []object{
			{"mount": "/", "total_bytes": 1000, "used_bytes": 250, "free_bytes": 700},
			{"mount": "/data", "total_bytes": 200, "used_bytes": 150},
		},
		"net_rx_bps": 18200.5, "net_tx_bps": 9100.25, "uptime_seconds": ts.Unix() - testkit.Epoch.Unix() + 1_000_000,
	}
}

func (a *agent) body(skew time.Duration, samples ...object) object {
	if samples == nil {
		samples = []object{}
	}
	return object{
		"protocol_version": 1, "agent_version": "0.1.0", "sent_at": a.h.clock.Now().Add(skew).UTC().Format(time.RFC3339Nano),
		"interval_seconds": 15, "host": hostFacts(a.name), "samples": samples,
	}
}

func (a *agent) send(body []byte, header ...string) reply {
	return a.h.do("POST", "/agent/v1/push", a.secret, a.ip, body, header...)
}

func (a *agent) stall(body []byte, sent int) (finish func() int) {
	reader, writer := io.Pipe()
	req, err := http.NewRequest("POST", a.h.server.URL+"/agent/v1/push", reader)
	if err != nil {
		a.h.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+a.secret)
	status := make(chan int, 1)
	go func() {
		res, err := a.h.server.Client().Do(req)
		if err != nil {
			a.h.t.Error(err)
			status <- 0
			return
		}
		res.Body.Close()
		status <- res.StatusCode
	}()
	writer.Write(body[:sent])
	return sync.OnceValue(func() int {
		writer.Write(body[sent:])
		writer.Close()
		return <-status
	})
}

func (a *agent) push(skew time.Duration, samples ...object) reply {
	a.h.clock.Advance(2 * time.Second)
	return a.send(encode(a.body(skew, samples...)))
}

func (a *agent) accept(skew time.Duration, samples ...object) reply {
	a.h.t.Helper()
	res := a.push(skew, samples...)
	if res.status != http.StatusOK {
		a.h.t.Fatalf("push: %d %s", res.status, res.raw)
	}
	return res
}

func (h *hub) settle() {
	h.t.Helper()
	if err := <-h.service.Touch(context.Background(), "nobody", h.clock.Now()); err != nil {
		h.t.Fatal(err)
	}
}

func (a *agent) lastSeen() string {
	a.h.t.Helper()
	a.h.settle()
	got := a.h.metrics("SELECT last_seen_at FROM host_presence WHERE host_id = ?", a.id)
	if len(got) != 1 {
		a.h.t.Fatalf("presence rows: %q", got)
	}
	return got[0]
}

func (a *agent) sampleCount() string {
	a.h.t.Helper()
	return a.h.metrics("SELECT count(*) FROM host_samples WHERE host_id = ?", a.id)[0]
}

func counts(h *hub, r reply, accepted, duplicate, tooOld int) {
	h.t.Helper()
	if r.status != http.StatusOK || r.num("accepted") != accepted || r.num("duplicate") != duplicate || r.num("too_old") != tooOld {
		h.t.Fatalf("want accepted=%d duplicate=%d too_old=%d, got %d %s", accepted, duplicate, tooOld, r.status, r.raw)
	}
}

func refused(h *hub, r reply, status int, code string) {
	h.t.Helper()
	if r.status != status || r.code() != code {
		h.t.Fatalf("want %d %s, got %d %s", status, code, r.status, r.raw)
	}
}
