package e2e

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/netip"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/agent/collect"
	"github.com/18cygnus/hostwatch/internal/agent/creds"
	"github.com/18cygnus/hostwatch/internal/agent/run"
	"github.com/18cygnus/hostwatch/internal/cli"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/config"
	"github.com/18cygnus/hostwatch/internal/hub"
	"github.com/18cygnus/hostwatch/internal/proto"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/web"
)

const (
	childEnv = "HW_E2E_HUB"
	password = "correct horse battery"
	email    = "ada@example.test"
)

type childSpec struct {
	Listen, Data, Config string
	Now                  int64
}

func TestMain(m *testing.M) {
	if spec := os.Getenv(childEnv); spec != "" {
		os.Exit(runHub(spec))
	}
	os.Exit(m.Run())
}

func runHub(text string) int {
	var spec childSpec
	if err := json.Unmarshal([]byte(text), &spec); err != nil {
		return 3
	}
	fake := clock.NewFake(time.Unix(0, spec.Now))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()
	go func() {
		for lines := bufio.NewScanner(os.Stdin); lines.Scan(); {
			at, err := strconv.ParseInt(lines.Text(), 10, 64)
			if err != nil {
				os.Exit(3)
			}
			fake.Advance(time.Unix(0, at).Sub(fake.Now()))
			fmt.Println("ok")
		}
	}()
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	slog.SetDefault(log)
	err := hub.Run(ctx, hub.Options{
		Config: config.Hub{Listen: spec.Listen, DataDir: spec.Data, ConfigDir: spec.Config, DBReaders: 2,
			TrustedProxies: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}},
		Log: log, Clock: fake, UI: web.FS, AppJS: web.AppJS,
		Listening: func(l net.Listener) { fmt.Println("listening", l.Addr()) },
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "hw hub:", err)
		return 1
	}
	return 0
}

type text struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *text) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *text) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type process struct {
	cmd     *exec.Cmd
	in      io.WriteCloser
	answers chan string
	exited  chan struct{}
}

type world struct {
	t, root           *testing.T
	clock             *clock.Fake
	dir, data, config string
	address, url      string
	offset            time.Duration
	readyLines        int
	environment       []string
	log               *text
	mu                sync.Mutex
	hub               *process
	agents            activity
}

type activity struct {
	mu    sync.Mutex
	due   []time.Duration
	busy  int
	quiet func() time.Duration
}

func (a *activity) note(busy int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.busy += busy
	a.quiet = clock.Stopwatch()
}

func (a *activity) wake(now time.Duration) {
	a.mu.Lock()
	defer a.mu.Unlock()
	before := len(a.due)
	if a.due = slices.DeleteFunc(a.due, func(due time.Duration) bool { return due <= now }); len(a.due) < before {
		a.quiet = clock.Stopwatch()
	}
}

func (a *activity) idle() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.busy == 0 && (a.quiet == nil || a.quiet() > 10*time.Millisecond)
}

type watched struct {
	w *world
	run.Source
}

func (s watched) Collect(ctx context.Context) proto.Sample {
	s.w.agents.note(1)
	defer s.w.agents.note(-1)
	return s.Source.Collect(ctx)
}

func (s watched) Elapsed() time.Duration { return s.w.clock.Elapsed() }

func (s watched) After(d time.Duration) <-chan time.Time {
	a := &s.w.agents
	a.note(0)
	a.mu.Lock()
	a.due = append(a.due, s.w.clock.Elapsed()+max(d, 0))
	a.mu.Unlock()
	return s.w.clock.After(d)
}

func newWorld(t *testing.T, environment ...string) *world {
	t.Helper()
	dir := t.TempDir()
	w := &world{t: t, root: t, clock: clock.NewFake(time.Unix(clock.Real{}.Now().Unix(), 0)), dir: dir,
		data: filepath.Join(dir, "data"), config: filepath.Join(dir, "config"), address: "127.0.0.1:0", log: &text{}, environment: environment}
	t.Cleanup(func() {
		w.kill()
		if strings.Contains(w.log.String(), "DATA RACE") || strings.Contains(w.log.String(), "\npanic:") || strings.Contains(w.log.String(), "msg=panic") {
			t.Error("the hub reported a race or a panic")
		}
		if t.Failed() {
			t.Log("hub log, last lines:\n" + tail(w.log.String(), 60))
		}
	})
	return w
}

func tail(s string, lines int) string {
	all := strings.Split(strings.TrimRight(s, "\n"), "\n")
	return strings.Join(all[max(0, len(all)-lines):], "\n")
}

func (w *world) step(t *testing.T, name string, f func(t *testing.T)) {
	t.Run(name, func(sub *testing.T) {
		outer := w.t
		w.t = sub
		defer func() { w.t = outer }()
		f(sub)
	})
}

func (w *world) hubTime() time.Time { return w.clock.Now().Add(w.offset) }

func (w *world) launch() *process {
	w.t.Helper()
	spec, err := json.Marshal(childSpec{w.address, w.data, w.config, w.hubTime().UnixNano()})
	if err != nil {
		w.t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(append(os.Environ(), "GORACE=atexit_sleep_ms=0"), w.environment...)
	cmd.Env = append(cmd.Env, childEnv+"="+string(spec))
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	cmd.Stderr = w.log
	in, err := cmd.StdinPipe()
	if err != nil {
		w.t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		w.t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		w.t.Fatal(err)
	}
	p := &process{cmd, in, make(chan string, 16), make(chan struct{})}
	go func() {
		for lines := bufio.NewScanner(out); lines.Scan(); {
			p.answers <- lines.Text()
		}
		cmd.Wait()
		close(p.exited)
	}()
	return p
}

func (w *world) answer(p *process) string {
	w.t.Helper()
	select {
	case line := <-p.answers:
		return line
	case <-p.exited:
		w.t.Fatal("the hub exited:\n" + tail(w.log.String(), 30))
	case <-clock.After(30 * time.Second):
		w.t.Fatal("the hub does not answer:\n" + tail(w.log.String(), 30))
	}
	return ""
}

func (w *world) spawn() *process {
	w.t.Helper()
	w.readyLines = strings.Count(w.log.String(), "msg=ready")
	p := w.launch()
	address, found := strings.CutPrefix(w.answer(p), "listening ")
	if !found {
		w.t.Fatal("the hub did not say where it listens")
	}
	w.address, w.url = address, "http://"+address
	w.mu.Lock()
	w.hub = p
	w.mu.Unlock()
	return p
}

func (w *world) start() {
	w.t.Helper()
	w.spawn()
	w.ready()
}

func (w *world) ready() {
	w.t.Helper()
	for end := clock.Stopwatch(); ; time.Sleep(5 * time.Millisecond) {
		res, err := http.Get(w.url + "/healthz")
		if err == nil {
			res.Body.Close()
			if res.StatusCode == http.StatusOK {
				w.eventually("the start is in the log", func() bool { return strings.Count(w.log.String(), "msg=ready") > w.readyLines })
				return
			}
		}
		if end() > 30*time.Second {
			w.t.Fatal("the hub is not ready:\n" + tail(w.log.String(), 30))
		}
	}
}

func (w *world) end(signal syscall.Signal) (code int, took time.Duration) {
	w.mu.Lock()
	p := w.hub
	w.hub = nil
	w.mu.Unlock()
	if p == nil {
		return 0, 0
	}
	since := clock.Stopwatch()
	p.cmd.Process.Signal(signal)
	select {
	case <-p.exited:
	case <-clock.After(30 * time.Second):
		p.cmd.Process.Kill()
		w.t.Error("the hub did not stop:\n" + tail(w.log.String(), 30))
		<-p.exited
	}
	return p.cmd.ProcessState.ExitCode(), since()
}

func (w *world) kill() { w.end(syscall.SIGKILL) }

func (w *world) terminate() {
	w.t.Helper()
	if code, took := w.end(syscall.SIGTERM); code != 0 || took >= 15*time.Second {
		w.t.Fatalf("SIGTERM: exit %d after %v\n%s", code, took, tail(w.log.String(), 30))
	}
}

func (w *world) current() *process {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.hub
}

func (w *world) sync() {
	p := w.current()
	if p == nil {
		return
	}
	if _, err := fmt.Fprintln(p.in, w.hubTime().UnixNano()); err != nil {
		return
	}
	select {
	case got := <-p.answers:
		if got != "ok" {
			w.t.Fatal("unexpected answer from the hub: " + got)
		}
	case <-p.exited:
	case <-clock.After(30 * time.Second):
		w.t.Fatal("the hub does not answer:\n" + tail(w.log.String(), 30))
	}
}

func (w *world) advance(d time.Duration) {
	w.offset += d
	w.sync()
	w.offset -= d
	w.clock.Advance(d)
	w.settle()
}

func (w *world) settle() {
	w.agents.wake(w.clock.Elapsed())
	for since := clock.Stopwatch(); !w.agents.idle() && since() < 10*time.Second; time.Sleep(2 * time.Millisecond) {
	}
}

func (w *world) pass(d time.Duration) {
	for ; d > 0; d -= time.Second {
		w.advance(min(d, time.Second))
	}
}

func (w *world) until(what string, limit time.Duration, done func() bool) time.Duration {
	w.t.Helper()
	var passed time.Duration
	for real := clock.Stopwatch(); ; {
		if done() {
			return passed
		}
		if real() > 2*time.Minute || passed >= limit && real() > 20*time.Second {
			w.t.Fatalf("%s: not after %v of fake time", what, passed)
		}
		if passed >= limit {
			time.Sleep(5 * time.Millisecond)
			continue
		}
		w.advance(time.Second)
		passed += time.Second
	}
}

func (w *world) eventually(what string, done func() bool) {
	w.t.Helper()
	for since := clock.Stopwatch(); !done(); time.Sleep(10 * time.Millisecond) {
		if since() > 15*time.Second {
			w.t.Fatal(what)
		}
	}
}

func (w *world) database(metrics bool, query string, args ...any) string {
	w.t.Helper()
	db, err := sqlitex.Open(context.Background(), sqlitex.Options{Dir: w.data, Readers: 1})
	if err != nil {
		w.t.Fatal(err)
	}
	defer db.Close()
	file := db.Hostwatch
	if metrics {
		file = db.Metrics
	}
	var rows []string
	err = file.Reader.Do(context.Background(), func(tx *sqlitex.Tx) error {
		found, err := tx.Query(query, args...)
		if err != nil {
			return err
		}
		defer found.Close()
		columns, err := found.Columns()
		for err == nil && found.Next() {
			values := make([]any, len(columns))
			pointers := make([]any, len(columns))
			for i := range values {
				pointers[i] = &values[i]
			}
			if err := found.Scan(pointers...); err != nil {
				return err
			}
			parts := make([]string, len(values))
			for i, v := range values {
				parts[i] = fmt.Sprint(v)
				if v == nil {
					parts[i] = "NULL"
				}
			}
			rows = append(rows, strings.Join(parts, "|"))
		}
		if err != nil {
			return err
		}
		return found.Err()
	})
	if err != nil {
		w.t.Fatal(query, err)
	}
	return strings.Join(rows, "\n")
}

func (w *world) write(query string, args ...any) {
	w.t.Helper()
	db, err := sqlitex.Open(context.Background(), sqlitex.Options{Dir: w.data, Readers: 1})
	if err != nil {
		w.t.Fatal(err)
	}
	defer db.Close()
	if err := db.Hostwatch.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
		_, err := tx.Exec(query, args...)
		return err
	}); err != nil {
		w.t.Fatal(query, err)
	}
}

func (w *world) intact() {
	w.t.Helper()
	for _, metrics := range []bool{false, true} {
		if got := w.database(metrics, "PRAGMA integrity_check"); got != "ok" {
			w.t.Fatalf("integrity of metrics=%t: %s", metrics, got)
		}
	}
}

type answer struct {
	status int
	header http.Header
	body   map[string]any
	raw    string
}

func (a answer) at(path ...string) any {
	var v any = a.body
	for _, key := range path {
		switch here := v.(type) {
		case map[string]any:
			v = here[key]
		case []any:
			i, err := strconv.Atoi(key)
			if err != nil || i >= len(here) {
				return nil
			}
			v = here[i]
		default:
			return nil
		}
	}
	return v
}

func (a answer) text(path ...string) string {
	if v := a.at(path...); v != nil {
		return fmt.Sprint(v)
	}
	return ""
}

func (a answer) list(path ...string) []any {
	v, _ := a.at(path...).([]any)
	return v
}

type browser struct {
	w      *world
	client *http.Client
	csrf   string
}

func (w *world) browser() *browser {
	jar, err := cookiejar.New(nil)
	if err != nil {
		w.t.Fatal(err)
	}
	return &browser{w: w, client: &http.Client{Jar: jar, Timeout: 20 * time.Second}}
}

func (b *browser) request(method, path, body string, header map[string]string) *http.Request {
	b.w.t.Helper()
	req, err := http.NewRequest(method, b.w.url+path, strings.NewReader(body))
	if err != nil {
		b.w.t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if method != http.MethodGet {
		req.Header.Set("Origin", b.w.url)
		req.Header.Set("X-CSRF-Token", b.csrf)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	return req
}

func (b *browser) call(method, path, body string, header ...map[string]string) answer {
	b.w.t.Helper()
	var extra map[string]string
	if len(header) > 0 {
		extra = header[0]
	}
	res, err := b.client.Do(b.request(method, path, body, extra))
	if err != nil {
		b.w.t.Fatal(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		b.w.t.Fatal(err)
	}
	out := answer{status: res.StatusCode, header: res.Header, body: map[string]any{}, raw: string(data)}
	json.Unmarshal(data, &out.body)
	if token := out.text("csrf_token"); token != "" {
		b.csrf = token
	}
	return out
}

func (b *browser) want(status int, method, path, body string, header ...map[string]string) answer {
	b.w.t.Helper()
	got := b.call(method, path, body, header...)
	if got.status != status {
		b.w.t.Fatalf("%s %s: %d %s, want %d", method, path, got.status, got.raw, status)
	}
	return got
}

var codeLine = regexp.MustCompile(`msg="setup code for the first admin" setup_code=([0-9A-Z-]{14}) `)

func (w *world) setupCode() string {
	w.t.Helper()
	found := codeLine.FindAllStringSubmatch(w.log.String(), -1)
	if len(found) == 0 {
		w.t.Fatal("no setup code in the log")
	}
	return found[len(found)-1][1]
}

func (w *world) bootstrapBody(code, publicURL, zone string) string {
	data, err := json.Marshal(map[string]any{"setup_code": code, "recovery_key_saved": true, "email": email,
		"display_name": "Ada", "password": password, "public_url": publicURL, "timezone": zone})
	if err != nil {
		w.t.Fatal(err)
	}
	return string(data)
}

func (w *world) admin() *browser {
	w.t.Helper()
	b := w.browser()
	b.want(201, "POST", "/api/v1/setup/bootstrap", w.bootstrapBody(w.setupCode(), w.url, "Europe/Berlin"))
	return b
}

func (b *browser) token() string {
	b.w.t.Helper()
	return b.want(201, "POST", "/api/v1/enrollment-tokens", `{"ttl_seconds":3600}`).text("secret")
}

type exchange struct {
	path     string
	at       time.Duration
	bearer   string
	request  proto.PushRequest
	enroll   proto.EnrollRequest
	status   int
	response proto.PushResponse
	raw      string
	err      error
}

type wire struct {
	w         *world
	mu        sync.Mutex
	exchanges []exchange
	rewrite   func(*http.Response, []byte) []byte
	before    func()
	base      *http.Transport
}

func (r *wire) RoundTrip(req *http.Request) (*http.Response, error) {
	r.w.agents.note(1)
	defer r.w.agents.note(-1)
	body, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	req.Body = io.NopCloser(bytes.NewReader(body))
	e := exchange{path: req.URL.Path, at: r.w.clock.Elapsed(), bearer: strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")}
	plain, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	decoded, err := io.ReadAll(plain)
	if err != nil {
		return nil, err
	}
	if e.path == "/agent/v1/push" {
		err = json.Unmarshal(decoded, &e.request)
	} else {
		err = json.Unmarshal(decoded, &e.enroll)
	}
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	before := r.before
	r.mu.Unlock()
	if before != nil {
		before()
	}
	res, err := r.base.RoundTrip(req)
	if err == nil {
		var data []byte
		data, err = io.ReadAll(res.Body)
		res.Body.Close()
		r.mu.Lock()
		rewrite := r.rewrite
		r.mu.Unlock()
		if rewrite != nil {
			data = rewrite(res, data)
		}
		res.Body = io.NopCloser(bytes.NewReader(data))
		res.ContentLength = int64(len(data))
		e.status, e.raw = res.StatusCode, string(data)
		json.Unmarshal(data, &e.response)
	}
	e.err = err
	r.mu.Lock()
	r.exchanges = append(r.exchanges, e)
	r.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return res, nil
}

func (r *wire) answering(f func(*http.Response, []byte) []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rewrite = f
}

func (r *wire) beforeEach(f func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.before = f
}

func (r *wire) seen() []exchange {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.exchanges)
}

func (r *wire) pushes() (out []exchange) {
	for _, e := range r.seen() {
		if e.path == "/agent/v1/push" {
			out = append(out, e)
		}
	}
	return out
}

func (r *wire) accepted() (n int) {
	for _, e := range r.pushes() {
		if e.status == 200 {
			n++
		}
	}
	return n
}

type agent struct {
	w        *world
	creds    string
	log, out *text
	wire     *wire
	options  run.Options
	cancel   context.CancelFunc
	done     chan error
}

func (w *world) agent(name, token string) *agent {
	w.t.Helper()
	a := &agent{w: w, creds: filepath.Join(w.dir, "agent-"+name, "credentials.json"), log: &text{}, out: &text{},
		wire: &wire{w: w, base: http.DefaultTransport.(*http.Transport).Clone()}}
	log := slog.New(slog.NewTextHandler(a.log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	source := watched{w, collect.New(collect.Options{Clock: w.clock, Log: log, NetIfaces: "lo"})}
	a.options = run.Options{
		HubURL: w.url, Token: token, Name: name, CredsFile: a.creds, AllowInsecureHTTP: true,
		Source: source, Clock: w.clock, Timers: source, Log: log, Out: a.out, Transport: a.wire,
	}
	w.t.Cleanup(func() {
		a.stop()
		a.wire.base.CloseIdleConnections()
	})
	return a
}

func (a *agent) start() *agent {
	a.w.agents.note(0)
	ctx, cancel := context.WithCancel(context.Background())
	a.cancel, a.done = cancel, make(chan error, 1)
	go func() { a.done <- run.Run(ctx, a.options) }()
	return a
}

func (a *agent) stop() {
	a.w.t.Helper()
	if a.cancel == nil {
		return
	}
	a.cancel()
	a.cancel = nil
	select {
	case err := <-a.done:
		if err != nil {
			a.w.t.Error("the agent ended with", err)
		}
	case <-clock.After(20 * time.Second):
		a.w.t.Error("the agent did not stop")
	}
}

func (a *agent) credentials() creds.Credentials {
	a.w.t.Helper()
	c, err := creds.Read(a.creds)
	if err != nil {
		a.w.t.Fatal(err)
	}
	return c
}

func (a *agent) state() creds.State {
	s, _ := creds.ReadState(creds.StatePath(a.creds))
	return s
}

func (a *agent) reports(limit time.Duration) time.Duration {
	a.w.t.Helper()
	before := a.wire.accepted()
	return a.w.until("the agent reports", limit, func() bool { return a.wire.accepted() > before })
}

func command(args ...string) (code int, stdout, stderr string) {
	var out, errb bytes.Buffer
	code = cli.Run(args, &out, &errb)
	return code, out.String(), errb.String()
}

func digest(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
