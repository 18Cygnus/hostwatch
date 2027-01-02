package hub

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/18cygnus/hostwatch/internal/agent/client"
	"github.com/18cygnus/hostwatch/internal/alert"
	"github.com/18cygnus/hostwatch/internal/alert/dispatch"
	"github.com/18cygnus/hostwatch/internal/check"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/heartbeat"
	"github.com/18cygnus/hostwatch/internal/ids"
	"github.com/18cygnus/hostwatch/internal/netguard"
	"github.com/18cygnus/hostwatch/internal/notify"
	"github.com/18cygnus/hostwatch/internal/proto"
	"github.com/18cygnus/hostwatch/internal/secrets"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
	"github.com/18cygnus/hostwatch/internal/uplink"
)

var lanNames = map[string]string{"nas.lan": "10.9.1.9", "ntfy.lan": "10.9.1.8"}

var publicNames = map[string]string{
	"vps.example.com": "198.51.100.30", "beat.example.com": "198.51.100.21", "ntfy.example.com": "198.51.100.20",
	"push.example.org": "198.51.100.22", "site0.example.net": "198.51.100.10", "site1.example.net": "198.51.100.11", "site2.example.net": "198.51.100.12",
	"vps.example.net": "198.51.100.30", "alias.example.net": "198.51.100.30",
	"app0.example.net": "198.51.100.30", "app1.example.net": "198.51.100.30", "app2.example.net": "198.51.100.30",
	"app3.example.net": "198.51.100.30", "app4.example.net": "198.51.100.30", "app5.example.net": "198.51.100.30",
	"app6.example.net": "198.51.100.30", "app7.example.net": "198.51.100.30", "app8.example.net": "198.51.100.30",
}

var publicNames6 = map[string]string{"app8.example.net": "2a01:4f8:1:30::1"}

var ownName = map[string]string{"198.51.100.21": "beat.example.com", "198.51.100.20": "ntfy.example.com", "198.51.100.22": "push.example.org",
	"198.51.100.10": "site0.example.net", "198.51.100.11": "site1.example.net", "198.51.100.12": "site2.example.net"}

const tailscaleAtHome = "100.64.0.8"

type network struct {
	mu                   sync.Mutex
	guard                *netguard.Guard
	prober               *check.Prober
	phone                *phone
	down, noDNS, noRoute bool
	router               bool
	loss                 func() bool
	dead                 map[string]bool
	dials                []dialled
	beats                int
	heals                string
	mute                 []string
	early                bool
	asked                []time.Time
	dns
}

type dns struct {
	quick, home bool
	slow        time.Duration
}

type dialled struct {
	at      time.Time
	address string
}

func newNetwork() *network {
	n := &network{dead: map[string]bool{}}
	n.phone = &phone{}
	n.guard = testkit.Network(n.answer, n.connect)
	n.prober = check.New(n.guard, clock.Real{})
	n.prober.Routed = func() bool {
		n.mu.Lock()
		defer n.mu.Unlock()
		return !n.noRoute
	}
	return n
}

func (n *network) state(f func(n *network)) {
	n.mu.Lock()
	defer n.mu.Unlock()
	f(n)
}

func (n *network) answer(host string) (a testkit.Answer) {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := n.down && !n.early || n.noDNS || n.noRoute || slices.ContainsFunc(n.mute, func(domain string) bool { return strings.HasSuffix(host, domain) })
	if ip := lanNames[host]; ip != "" {
		a.IPs, out = []netip.Addr{netip.MustParseAddr(ip)}, n.home && (n.noDNS || slices.Contains(n.mute, ""))
	} else {
		a.After = n.slow
	}
	for _, names := range []map[string]string{publicNames, publicNames6} {
		if ip := names[host]; ip != "" {
			a.IPs = append(a.IPs, netip.MustParseAddr(ip))
		}
	}
	if ip, ok := crowdAddress(host); ok {
		a.IPs = append(a.IPs, ip)
	}
	if len(a.IPs) > 0 {
		n.asked = append(n.asked, time.Now())
	}
	if a.Fails = out; out {
		a.After = testkit.Never
		if n.quick {
			a.After = 0
		}
	}
	return a
}

func (n *network) answers(host string, ip netip.Addr) (ok bool, rejected bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	lan := !netguard.Beyond(ip) || ip.String() == tailscaleAtHome
	switch {
	case n.dead[host] || n.dead[ip.String()] || n.dead[ownName[ip.String()]]:
		return false, false
	case !lan && (n.down || n.noRoute):
		return false, n.router
	case !lan && n.loss != nil && n.loss():
		return false, false
	}
	return true, false
}

func (n *network) dial(ctx context.Context, address string) (net.Conn, error) {
	n.state(func(n *network) { n.dials = append(n.dials, dialled{time.Now(), address}) })
	return n.guard.Dial(ctx, address)
}

type wire struct {
	net.Conn
	remote net.Addr
}

func (w wire) RemoteAddr() net.Addr { return w.remote }

func (n *network) connect(ctx context.Context, to netip.AddrPort) (net.Conn, error) {
	ok, rejected := n.answers("", to.Addr())
	switch {
	case rejected:
		return nil, os.NewSyscallError("connect", syscall.EHOSTUNREACH)
	case !ok:
		<-ctx.Done()
		return nil, ctx.Err()
	}
	time.Sleep(20 * time.Millisecond)
	client, server := net.Pipe()
	go n.serve(server)
	return wire{client, net.TCPAddrFromAddrPort(to)}, nil
}

func (n *network) serve(c net.Conn) {
	defer c.Close()
	r := bufio.NewReader(c)
	req, err := http.ReadRequest(r)
	if err != nil {
		return
	}
	body, _ := io.ReadAll(req.Body)
	host := netguard.HostOf("http://" + req.Host)
	hangs := false
	n.state(func(n *network) { hangs = n.dead[host] })
	if hangs {
		io.Copy(io.Discard, r)
		return
	}
	switch {
	case req.Method == http.MethodPost:
		n.phone.mu.Lock()
		n.phone.messages = append(n.phone.messages, message{time.Now(), host, req.Header.Get("Title"), string(body), req.Header.Get("Priority")})
		n.phone.mu.Unlock()
	case strings.HasPrefix(req.URL.Path, "/ping/"):
		n.state(func(n *network) { n.beats++ })
	}
	io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
}

func (n *network) probe(ctx context.Context, s check.Spec) check.Result {
	host := netguard.HostOf(s.Target)
	ip, err := netip.ParseAddr(host)
	n.state(func(n *network) {
		if n.heals == host && n.down {
			n.heals = ""
			time.AfterFunc(s.Timeout/2, func() { n.state(func(n *network) { n.down = false }) })
		}
	})
	if s.Type != check.ICMP || err != nil {
		return n.prober.Probe(ctx, s)
	}
	ok, rejected := n.answers(host, ip)
	switch {
	case !n.prober.Routed() && netguard.Beyond(ip):
		return check.Result{Error: check.HubOffline, Unanswered: true}
	case rejected:
		return check.Result{Error: check.Unreachable, Unanswered: true}
	case !ok:
		time.Sleep(s.Timeout)
		return check.Result{Error: check.Timeout, Unanswered: true}
	}
	time.Sleep(30 * time.Millisecond)
	return check.Result{OK: true}
}

type message struct {
	at             time.Time
	channel, title string
	body, priority string
}

type phone struct {
	mu       sync.Mutex
	messages []message
}

func (p *phone) on(channel string) (out []message) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, m := range p.messages {
		if m.channel == channel {
			out = append(out, m)
		}
	}
	return out
}

type agent struct {
	id, name, ip string
	queued       bool
}

type cfg struct {
	checks            []string
	heartbeat         string
	channels          []string
	agents            []agent
	blind             bool
	jitter            func(time.Duration) time.Duration
	retries, interval int
}

func usual() cfg {
	return cfg{
		checks:    []string{"http://site0.example.net/", "http://site1.example.net/", "http://198.51.100.40/", "198.51.100.41:80", "ping 198.51.100.42", "http://nas.lan/", "10.9.1.9:9000"},
		heartbeat: "http://beat.example.com/ping/TESTTESTTEST",
		channels:  []string{"http://ntfy.example.com", "http://ntfy.lan"},
		agents:    []agent{{name: "vps-1", ip: "198.51.100.50"}, {name: "vps-2", ip: "100.64.0.7"}, {name: "nas", ip: "10.9.1.9"}},
		retries:   2, interval: 60,
	}
}

type wallClock struct{ step atomic.Int64 }

func (c *wallClock) Now() time.Time { return time.Now().Add(time.Duration(c.step.Load())) }

type house struct {
	wall   wallClock
	t      *testing.T
	ctx    context.Context
	stop   context.CancelFunc
	db     *sqlitex.DB
	key    secrets.Key
	net    *network
	phone  *phone
	cfg    cfg
	work   sync.WaitGroup
	up     *uplink.Uplink
	sched  *check.Scheduler
	engine *alert.Engine
}

func newHouse(t *testing.T, c cfg) *house {
	t.Helper()
	db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: t.TempDir(), Readers: 4})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	key, err := secrets.Create(t.Context(), filepath.Join(t.TempDir(), "key"))
	if err != nil {
		t.Fatal(err)
	}
	n := newNetwork()
	h := &house{t: t, db: db, key: key, net: n, phone: n.phone, cfg: c}
	now := time.Now().Unix()
	h.config("UPDATE hub_settings SET created_at = ?1, setup_completed_at = ?1, public_url = 'https://hub.example', timezone = 'UTC'", now)
	h.config("UPDATE backup_settings SET last_success_at = ?", now+10*86400)
	h.config("UPDATE alert_rules SET enabled = 0 WHERE kind = 'backup_stale'")
	if c.heartbeat != "" {
		h.config("UPDATE hub_settings SET heartbeat_url_enc = ?, heartbeat_key_id = ?", key.Seal(secrets.HeartbeatURL(), []byte(c.heartbeat)), key.ID())
	}
	for i, to := range c.channels {
		id := ids.New(ids.Channel, time.Now())
		host := netguard.HostOf(to)
		h.config(`INSERT INTO notification_channels (id, name, type, summary, config_enc, key_id, secret_hints_json, enabled, default_urgencies, last_success_at, created_at, updated_at)
			VALUES (?1, ?2, 'ntfy', ?2, ?3, ?4, '{}', 1, '["wake","today"]', ?5, ?5, ?5)`, id, host,
			key.Seal(secrets.ChannelConfig(id), []byte(`{"base_url":"`+to+`","topic":"t`+strconv.Itoa(i)+`"}`)), key.ID(), now)
		h.config("INSERT INTO alert_rule_channels (rule_id, channel_id) SELECT id, ? FROM alert_rules", id)
	}
	for i, target := range c.checks {
		kind := "http"
		switch {
		case strings.HasPrefix(target, "ping "):
			kind, target = "icmp", target[5:]
		case !strings.HasPrefix(target, "http"):
			kind = "tcp"
		}
		h.config(`INSERT INTO checks (id, name, type, target, group_id, interval_seconds, retries, created_at, updated_at)
			VALUES (?, ?, ?, ?, (SELECT id FROM groups WHERE name = 'External'), ?, ?, ?, ?)`,
			fmt.Sprintf("chk_%026d", i+1), target, kind, target, c.interval, c.retries, now, now)
	}
	for i := range h.cfg.agents {
		a := &h.cfg.agents[i]
		a.id = testkit.HostID(i + 1)
		h.config("INSERT INTO hosts (id, name, agent_secret_hash, created_at) VALUES (?, ?, ?, ?)", a.id, a.name, fmt.Sprintf("%064d", i), now)
	}
	h.start()
	return h
}

func (h *house) config(query string, args ...any) {
	h.t.Helper()
	if err := h.db.Hostwatch.Writer.Do(h.t.Context(), func(tx *sqlitex.Tx) error {
		_, err := tx.Exec(query, args...)
		return err
	}); err != nil {
		h.t.Fatal(err)
	}
}

func (h *house) rows(query string, args ...any) (out []string) {
	h.t.Helper()
	if err := h.db.Hostwatch.Reader.Do(h.t.Context(), func(tx *sqlitex.Tx) error {
		rows, err := tx.Query(query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				return err
			}
			out = append(out, s)
		}
		return rows.Err()
	}); err != nil {
		h.t.Fatal(err)
	}
	return out
}

func (h *house) start() {
	h.t.Helper()
	ctx, stop := context.WithCancel(h.t.Context())
	h.ctx, h.stop = ctx, stop
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	timers, publish := clock.RealTimers(), func(string, any) {}
	outbox := notify.NewOutbox(h.db, h.key, h.net.guard, publish, &h.wall, log)
	up, err := uplink.New(ctx, uplink.Options{DB: h.db, Clock: &h.wall, Timers: timers, Witnesses: witnesses(h.db, h.key),
		Returned: func() {
			if !h.cfg.blind {
				outbox.Wake()
			}
		},
		Dial: h.net.dial, Lookup: h.net.guard.Lookup, Publish: publish, Log: log,
		Routed: func() bool {
			h.net.mu.Lock()
			defer h.net.mu.Unlock()
			return !h.net.noRoute
		}})
	if err != nil {
		h.t.Fatal(err)
	}
	h.up = up
	dispatcher := dispatch.New(h.db, &h.wall, alert.Silencer{}, outbox.Wake, publish, log)
	h.engine = alert.New(h.db, &h.wall, timers, publish, log)
	h.engine.Notify, dispatcher.Firing = dispatcher.Wake, h.engine.Firing
	options := check.Options{DB: h.db, Probe: h.net.probe, Clock: &h.wall, Timers: timers, Publish: publish, Log: log, Slots: 64, Judge: h.engine, Jitter: h.cfg.jitter}
	if !h.cfg.blind {
		h.engine.Silent, options.Unreached, options.Online = up.Silent, up.Unreached, up.Online
		outbox.Blind, outbox.Reach, outbox.Unnamed = up.Blind, up.Reach, up.Unnamed
	}
	h.sched = check.NewScheduler(ctx, options)
	pinger := &heartbeat.Sender{DB: h.db, Key: h.key, Client: h.net.guard, Publish: publish, Clock: &h.wall, Log: log,
		Health: func(context.Context) (string, error) { return "", nil }}
	h.work = sync.WaitGroup{}
	for _, run := range []func(){
		func() { h.engine.Run(ctx) }, func() { h.sched.Run(ctx) }, func() { dispatcher.Run(ctx, timers) },
		func() { outbox.Run(ctx, timers) }, func() { pinger.Run(ctx, timers) },
	} {
		h.work.Go(run)
	}
	if !h.cfg.blind {
		h.work.Go(func() { up.Run(ctx) })
	}
	for i, a := range h.cfg.agents {
		if a.queued {
			h.work.Go(func() { h.queued(ctx, a, rand.New(rand.NewPCG(uint64(i), 110))) })
		} else {
			h.work.Go(func() { h.report(ctx, a) })
		}
	}
}

func (h *house) heard(ctx context.Context, a agent) bool {
	if ok, _ := h.net.answers(a.name, netip.MustParseAddr(a.ip)); !ok {
		return false
	}
	now := h.wall.Now().Unix()
	if err := h.db.Metrics.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		if _, err := storemetrics.Touch(ctx, tx, a.id, now, now); err != nil {
			return err
		}
		return storemetrics.SetPresence(ctx, tx, storemetrics.Push{HostID: a.id, RemoteIP: a.ip, Received: now, IntervalSeconds: 15, LastSampleTS: now})
	}); err != nil {
		return false
	}
	h.engine.Poke(a.id, &proto.Sample{TS: h.wall.Now()})
	return true
}

func (h *house) report(ctx context.Context, a agent) {
	for ctx.Err() == nil {
		h.heard(ctx, a)
		select {
		case <-ctx.Done():
		case <-time.After(15 * time.Second):
		}
	}
}

func (h *house) queued(ctx context.Context, a agent, random *rand.Rand) {
	const every = 15 * time.Second
	start := time.Now()
	queue := client.NewQueue(0, every)
	sample := time.Duration(random.Int64N(int64(every)))
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case <-time.After(max(0, min(sample, queue.Due)-time.Since(start))):
		}
		now := time.Since(start)
		if now >= sample {
			queue.Add(proto.Sample{TS: time.Now()})
			sample += every
		}
		if queue.Due <= now {
			queue.Send()
			out := client.Outcome{Kind: client.Acked}
			if !h.heard(ctx, a) {
				out.Kind = client.Retry
			}
			queue.Done(time.Since(start), every, out, random.Float64())
		}
	}
}

func (h *house) halt() {
	h.stop()
	h.work.Wait()
}

func (h *house) close() {
	h.halt()
	time.Sleep(time.Minute)
}

func (h *house) run(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

func withoutRace(t *testing.T) {
	t.Helper()
	if raceEnabled {
		t.Skip("make test-homes plays it, and RandomHomes looks for races")
	}
}

func settledHouse(t *testing.T, c cfg, story func(h *house)) {
	t.Helper()
	withoutRace(t)
	synctest.Test(t, func(t *testing.T) {
		h := newHouse(t, c)
		defer h.close()
		h.run(10 * time.Minute)
		story(h)
	})
}

func (h *house) incidents() []string {
	return h.rows("SELECT coalesce(check_name, host_name, '') || ' ' || status FROM incidents ORDER BY 1")
}

func (h *house) metric(query string) []string {
	return h.rows(strings.ReplaceAll(query, "FROM ", "FROM metrics."))
}

func (h *house) failedRows() []string {
	return h.metric("SELECT c.target FROM check_results r JOIN main.checks c ON c.id = r.check_id WHERE NOT r.ok")
}

func (h *house) failingEvents() []string {
	return h.metric("SELECT text FROM hub_events WHERE kind = 'check_state' AND level = 'crit'")
}

func (h *house) history() []string {
	return h.metric("SELECT kind || ': ' || text FROM hub_events WHERE kind LIKE 'hub_%' ORDER BY id")
}

func (h *house) since(start time.Time, channel, words string) (out []message) {
	for _, m := range h.phone.on(channel) {
		if m.at.After(start) && strings.Contains(m.title+" "+m.body, words) {
			out = append(out, m)
		}
	}
	return out
}

const mine, atHome = "ntfy.example.com", "ntfy.lan"

func (h *house) cut(d time.Duration, during func()) (from time.Time) {
	from = time.Now()
	h.net.state(func(n *network) { n.down = true })
	h.run(min(d, time.Minute))
	if during != nil {
		during()
	}
	h.run(d - min(d, time.Minute))
	h.net.state(func(n *network) { n.down = false })
	return from
}

func (h *house) quietOutage(t *testing.T, from time.Time, told bool) {
	t.Helper()
	if got := h.incidents(); len(got) > 0 {
		t.Errorf("incidents %q", got)
	}
	if got := h.failedRows(); len(got) > 0 {
		t.Errorf("failed rows of %q", got)
	}
	if got := h.failingEvents(); len(got) > 0 {
		t.Errorf("events %q", got)
	}
	got := h.since(from, mine, "")
	want := 0
	if told {
		want = 1
	}
	if len(got) != want || told && !strings.Contains(got[0].body, "The hub had no internet from") && !strings.Contains(got[0].body, "The hub could not look up names from") {
		t.Errorf("phone got %d messages, want %d: %+v", len(got), want, got)
	}
}

func TestFR_CHECK_06_ARY110_C01_C02_AnInternetOutageRaisesNothing(t *testing.T) {
	for _, router := range []bool{false, true} {
		for _, d := range []time.Duration{90 * time.Second, 150 * time.Second, 300 * time.Second, 600 * time.Second} {
			t.Run(fmt.Sprintf("router answers %v, %s", router, d), func(t *testing.T) {
				settledHouse(t, usual(), func(h *house) {
					h.net.state(func(n *network) { n.router = router })
					from := h.cut(d, nil)
					h.run(20 * time.Minute)
					h.quietOutage(t, from, d >= 3*time.Minute+30*time.Second)
					if got := h.history(); len(got) != 2 || got[0] != "hub_offline: The hub lost its internet connection" || !strings.HasPrefix(got[1], "hub_online: The hub is back online after ") {
						t.Errorf("history %q", got)
					}
				})
			})
		}
	}
}

func TestFR_ALERT_05_ARY110_WithOnlyServersAndAHeartbeatAnOutageRaisesNothing(t *testing.T) {
	c := usual()
	c.checks, c.channels = nil, []string{"http://ntfy.lan"}
	settledHouse(t, c, func(h *house) {
		h.cut(15*time.Minute, nil)
		h.run(20 * time.Minute)
		if got := h.incidents(); len(got) > 0 {
			t.Errorf("incidents %q", got)
		}
		if got := h.history(); len(got) != 2 {
			t.Errorf("history %q", got)
		}
	})
}

func TestFR_CHECK_06_ARY110_C03_AHubWithoutARouteGuardsHostsTooAndPingNeverPasses(t *testing.T) {
	settledHouse(t, usual(), func(h *house) {
		from := time.Now()
		h.net.state(func(n *network) { n.noRoute = true })
		h.run(10 * time.Minute)
		if got := h.metric("SELECT 'ran' FROM check_results r JOIN main.checks c ON c.id = r.check_id WHERE c.type = 'icmp' AND r.ts > unixepoch('now') - 540"); len(got) > 0 {
			t.Errorf("ping passed while the hub had no route: %d rows", len(got))
		}
		h.net.state(func(n *network) { n.noRoute = false })
		h.run(20 * time.Minute)
		h.quietOutage(t, from, true)
	})
}

func TestFR_ALERT_05_ARY110_C04_TheNASIsStillReportedWhileTheInternetIsOut(t *testing.T) {
	settledHouse(t, usual(), func(h *house) {
		var died time.Time
		h.cut(15*time.Minute, func() {
			died = time.Now()
			h.net.state(func(n *network) { n.dead["10.9.1.9"] = true })
		})
		got := h.since(died, atHome, "nas")
		if len(got) == 0 || got[0].at.Sub(died) > 4*time.Minute {
			t.Errorf("the NAS dying was not reported on the home channel in time: %+v", got)
		}
	})
}

func TestFR_ALERT_05_ARY110_C05_C06_WhatReallyDiedIsReportedAfterTheInternetReturns(t *testing.T) {
	settledHouse(t, usual(), func(h *house) {
		h.cut(10*time.Minute, func() {
			h.net.state(func(n *network) { n.dead["site0.example.net"], n.dead["vps-1"] = true, true })
		})
		back := time.Now()
		h.run(20 * time.Minute)
		if got, want := h.incidents(), []string{"http://site0.example.net/ open", "vps-1 open"}; !slices.Equal(got, want) {
			t.Errorf("incidents %q, want %q", got, want)
		}
		for words, limit := range map[string]time.Duration{"site0": 2*time.Minute + 30*time.Second, "vps-1": 5*time.Minute + 45*time.Second} {
			got := h.since(back, mine, words)
			if len(got) == 0 || got[0].at.Sub(back) > limit+30*time.Second {
				t.Errorf("%s: told %+v, internet back %s", words, got, back.Format(time.TimeOnly))
			}
		}
	})
}

func TestFR_ALERT_05_ARY110_C07_ADeadVPSWithEveryOutsideCheckOnItIsReportedAsFastAsBefore(t *testing.T) {
	c := usual()
	c.checks = []string{"http://vps.example.net/", "http://alias.example.net/", "198.51.100.30:22"}
	c.agents = []agent{{name: "vps", ip: "198.51.100.30"}}
	settledHouse(t, c, func(h *house) {
		died := time.Now()
		h.net.state(func(n *network) { n.dead["198.51.100.30"], n.dead["vps"] = true, true })
		h.run(10 * time.Minute)
		rows := h.metric(fmt.Sprintf("SELECT c.target || ' ' || count(*) FROM check_results r JOIN main.checks c ON c.id = r.check_id WHERE NOT r.ok AND r.ts >= %d GROUP BY c.target HAVING count(*) < 8", died.Unix()))
		if len(rows) > 0 || len(h.history()) > 0 {
			t.Errorf("cycles were left out: %q, history %q", rows, h.history())
		}
		for words, limit := range map[string]time.Duration{"vps stopped": 3*time.Minute + 45*time.Second, "vps.example.net": 3*time.Minute + 15*time.Second} {
			got := h.since(died, mine, words)
			if len(got) == 0 || got[0].at.Sub(died) > limit {
				t.Errorf("%s: %+v, died %s, incidents %q", words, got, died.Format(time.TimeOnly), h.incidents())
			}
		}
	})
}

func TestFR_HUB_05_ARY110_C08_DeadWitnessesLetTheHomeChannelHearOfADeadSite(t *testing.T) {
	settledHouse(t, usual(), func(h *house) {
		died := time.Now()
		h.net.state(func(n *network) {
			n.dead["beat.example.com"], n.dead["ntfy.example.com"], n.dead["site1.example.net"] = true, true, true
		})
		h.run(10 * time.Minute)
		if got := h.since(died, atHome, "site1"); len(got) == 0 || got[0].at.Sub(died) > 4*time.Minute {
			t.Errorf("told %+v, incidents %q", got, h.incidents())
		}
		if got := h.history(); len(got) > 0 {
			t.Errorf("history %q", got)
		}
	})
}

func outcome(t *testing.T, c cfg) (incidents, notes []string) {
	t.Helper()
	settledHouse(t, c, func(h *house) {
		h.cut(8*time.Minute, nil)
		h.run(20 * time.Minute)
		incidents = h.incidents()
		for _, m := range h.phone.on(atHome) {
			if strings.Contains(m.body, "The hub's own connection may be down.") {
				notes = append(notes, m.title)
			}
		}
	})
	return incidents, notes
}

func TestFR_ALERT_06_ARY110_C09_C10_WithoutAWitnessOutsideTheHubJudgesAsBefore(t *testing.T) {
	for name, change := range map[string]func(c *cfg){
		"no heartbeat and no channel": func(c *cfg) { c.heartbeat, c.channels = "", []string{"http://ntfy.lan"} },
		"a heartbeat on the LAN":      func(c *cfg) { c.heartbeat, c.channels = "http://10.9.1.9/ping/x", []string{"http://ntfy.lan"} },
	} {
		t.Run(name, func(t *testing.T) {
			c := usual()
			change(&c)
			was := c
			was.blind = true
			before, _ := outcome(t, was)
			after, notes := outcome(t, c)
			if !slices.Equal(before, after) || len(after) == 0 {
				t.Errorf("incidents %q, without the guard %q", after, before)
			}
			if len(notes) == 0 {
				t.Error("no message says the hub's own connection may be down, though the NAS passes")
			}
		})
	}
}

func TestFR_CHECK_06_ARY110_C12_AHubThatStartsBeforeTheRouterRaisesNothing(t *testing.T) {
	settledHouse(t, usual(), func(h *house) {
		h.halt()
		from := time.Now()
		h.net.state(func(n *network) { n.down = true })
		h.start()
		h.run(5 * time.Minute)
		h.net.state(func(n *network) { n.down = false })
		h.run(20 * time.Minute)
		h.quietOutage(t, from, true)
	})
}

func TestFR_HUB_05_ARY110_AHubRestartedDuringTheOutageStillSaysSoAfterwards(t *testing.T) {
	settledHouse(t, usual(), func(h *house) {
		from := time.Now()
		h.net.state(func(n *network) { n.down = true })
		h.run(4 * time.Minute)
		h.halt()
		h.start()
		h.run(4 * time.Minute)
		h.net.state(func(n *network) { n.down = false })
		h.run(20 * time.Minute)
		h.quietOutage(t, from, true)
		if got := h.since(from, mine, "had no internet from 00:1"); len(got) != 1 {
			t.Errorf("messages %+v", h.since(from, mine, ""))
		}
	})
}

func TestFR_CHECK_12_ARY110_C13_OnlyDNSOutIsTheHubOfflineAndAMissingNameIsNot(t *testing.T) {
	t.Run("DNS gone", func(t *testing.T) {
		settledHouse(t, usual(), func(h *house) {
			from := time.Now()
			h.net.state(func(n *network) { n.noDNS = true })
			h.run(8 * time.Minute)
			h.net.state(func(n *network) { n.noDNS = false })
			h.run(20 * time.Minute)
			h.quietOutage(t, from, true)
			if got := h.since(from, mine, "")[0].body; !strings.Contains(got, "The hub could not look up names from 00:1") || !strings.Contains(got, " to 00:18 (") {
				t.Errorf("message %q", got)
			}
			if got := h.history(); len(got) != 2 || got[0] != "hub_offline: The hub cannot look up names" {
				t.Errorf("history %q", got)
			}
		})
	})
	t.Run("one name is gone", func(t *testing.T) {
		c := usual()
		c.checks = append(c.checks, "http://gone.example.net/")
		settledHouse(t, c, func(h *house) {
			if got := h.incidents(); !slices.Equal(got, []string{"http://gone.example.net/ open"}) {
				t.Errorf("incidents %q", got)
			}
			if got := h.history(); len(got) > 0 {
				t.Errorf("history %q", got)
			}
		})
	})
}

func TestFR_ALERT_05_ARY152_WhatNeedsNoNameGoesOnWhileTheDNSIsOut(t *testing.T) {
	settledHouse(t, usual(), func(h *house) {
		from := time.Now()
		h.net.state(func(n *network) { n.noDNS = true })
		h.run(20 * time.Minute)
		h.net.state(func(n *network) {
			n.dead["vps-1"], n.dead["198.51.100.40"], n.dead["site0.example.net"] = true, true, true
		})
		h.run(2 * time.Hour)
		if got := h.incidents(); !slices.Equal(got, []string{"http://198.51.100.40/ open", "vps-1 open"}) {
			t.Errorf("incidents %q", got)
		}
		for _, name := range []string{"vps-1", "198.51.100.40"} {
			if got := h.since(from, "ntfy.lan", name); len(got) == 0 || got[0].at.Sub(from) > 25*time.Minute {
				t.Errorf("%s at home %+v", name, got)
			}
		}
		if got := h.since(from, mine, ""); len(got) > 0 {
			t.Errorf("sent without a name %+v", got)
		}
		back := time.Now()
		h.net.state(func(n *network) { n.noDNS = false })
		h.run(20 * time.Minute)
		if got := h.incidents(); len(got) != 3 {
			t.Errorf("incidents %q", got)
		}
		for _, name := range []string{"vps-1", "198.51.100.40", "site0.example.net"} {
			if got := h.since(back, mine, name); len(got) != 1 || got[0].at.Sub(back) > 5*time.Minute {
				t.Errorf("%s on the phone %+v", name, got)
			}
		}
		if got := h.since(back, mine, ""); len(got) > 4 {
			t.Errorf("%d messages at once %+v", len(got), got)
		}
	})
}

func TestFR_ALERT_05_ARY110_C14_AFlappingLineRaisesNothingMoreAndADeadSiteIsStillReported(t *testing.T) {
	flap := func(c cfg, during func(h *house)) (got []string, extra []message) {
		settledHouse(t, c, func(h *house) {
			from := time.Now()
			for i := range 30 {
				h.net.state(func(n *network) { n.down = i%2 == 0 })
				h.run(20 * time.Second)
			}
			h.net.state(func(n *network) { n.down = false })
			during(h)
			h.run(20 * time.Minute)
			got, extra = h.incidents(), h.since(from, mine, "The hub had no internet")
		})
		return got, extra
	}
	nothing := func(*house) {}
	was := usual()
	was.blind = true
	before, _ := flap(was, nothing)
	after, told := flap(usual(), nothing)
	if len(after) > len(before) || len(told) > 1 {
		t.Errorf("incidents %q (without the guard %q), %d hub messages", after, before, len(told))
	}
	after, _ = flap(usual(), func(h *house) { h.net.state(func(n *network) { n.dead["site0.example.net"] = true }) })
	if !slices.Contains(after, "http://site0.example.net/ open") {
		t.Errorf("incidents %q", after)
	}
	lossy := 0
	drop := func() bool { lossy++; return lossy%10 < 3 }
	after, _ = flap(usual(), func(h *house) {
		h.net.state(func(n *network) { n.loss, n.dead["site1.example.net"] = drop, true })
	})
	if !slices.Contains(after, "http://site1.example.net/ open") {
		t.Errorf("with 30%% loss, incidents %q", after)
	}
}

func TestFR_CHECK_09_ARY110_C16_RunNowDuringAnOutageSaysTheHubIsOffline(t *testing.T) {
	settledHouse(t, usual(), func(h *house) {
		h.net.state(func(n *network) { n.down = true })
		h.run(2 * time.Minute)
		for _, id := range h.rows("SELECT id FROM checks WHERE target LIKE '%site0%'") {
			before := len(h.metric("SELECT 'x' FROM check_results WHERE trigger = 'manual'"))
			asked := time.Now()
			_, err := h.sched.RunNow(id)
			for errors.Is(err, check.ErrRunning) {
				h.run(time.Second)
				asked = time.Now()
				_, err = h.sched.RunNow(id)
			}
			if !errors.Is(err, check.HubOffline) || time.Since(asked) > 15*time.Second {
				t.Errorf("run now: %v after %s", err, time.Since(asked))
			}
			if after := len(h.metric("SELECT 'x' FROM check_results WHERE trigger = 'manual'")); after != before {
				t.Error("a row was stored")
			}
		}
	})
}

func TestFR_CHECK_06_ARY110_C15_AProbeThatStartedDuringTheOutageDoesNotFireAOneFailureRule(t *testing.T) {
	withoutRace(t)
	c := usual()
	c.retries = 0
	c.checks = []string{"http://198.51.100.40/", "198.51.100.41:80"}
	synctest.Test(t, func(t *testing.T) {
		h := newHouse(t, c)
		defer h.close()
		h.config(`UPDATE alert_rules SET params_json = '{"fail_count":1,"recover_count":2}' WHERE kind = 'check_failing'`)
		h.run(10 * time.Minute)
		h.net.state(func(n *network) { n.down = true })
		h.run(3 * time.Minute)
		h.net.state(func(n *network) { n.heals = "198.51.100.40" })
		h.run(20 * time.Minute)
		h.net.state(func(n *network) {
			if n.down {
				t.Error("no probe started while the internet was out")
			}
		})
		if got := h.incidents(); len(got) > 0 {
			t.Errorf("incidents %q", got)
		}
		if got := h.failedRows(); len(got) > 0 {
			t.Errorf("failed rows of %q", got)
		}
	})
}

func TestFR_HUB_05_ARY110_C18_C19_WitnessesAreOnlyAskedWhenSomethingLooksWrong(t *testing.T) {
	settledHouse(t, usual(), func(h *house) {
		h.net.state(func(n *network) {
			if len(n.dials) > 0 {
				t.Errorf("healthy, yet dialled %v", n.dials)
			}
			n.dead["site0.example.net"], n.beats = true, 0
		})
		h.run(time.Hour)
		h.net.state(func(n *network) {
			if len(n.dials) == 0 || len(n.dials) > 64 {
				t.Errorf("one site down for an hour: %d connections", len(n.dials))
			}
			if n.beats < 59 || n.beats > 61 {
				t.Errorf("%d heartbeat calls in an hour", n.beats)
			}
			n.down = true
		})
		h.run(10 * time.Minute)
		h.net.state(func(n *network) {
			configured := []string{"198.51.100.40:80", "198.51.100.41:80"}
			for _, name := range []string{"beat.example.com", "ntfy.example.com", "site0.example.net", "site1.example.net"} {
				configured = append(configured, name+":80", publicNames[name]+":80")
			}
			for _, d := range n.dials {
				if !slices.Contains(configured, d.address) {
					t.Errorf("dialled %s", d.address)
					break
				}
			}
		})
	})
}

func TestFR_ALERT_05_ARY110_C20_AnAlertOpenBeforeTheOutageStaysOpen(t *testing.T) {
	settledHouse(t, usual(), func(h *house) {
		h.net.state(func(n *network) { n.dead["site0.example.net"], n.dead["vps-1"] = true, true })
		h.run(10 * time.Minute)
		from := h.cut(45*time.Minute, nil)
		h.run(5 * time.Minute)
		if got, want := h.incidents(), []string{"http://site0.example.net/ open", "vps-1 open"}; !slices.Equal(got, want) {
			t.Errorf("incidents %q, want %q", got, want)
		}
		if got := h.since(from, mine, "Recovered"); len(got) > 0 {
			t.Errorf("told %+v", got)
		}
		for _, m := range h.since(from, atHome, "Still firing") {
			if strings.Contains(m.body, "offline") || strings.Contains(m.body, "internet") {
				t.Errorf("a reminder speaks of the hub: %+v", m)
			}
		}
	})
}

func TestFR_ALERT_05_ARY110_R10_AFlappingLineHidesNoDeadServerAndAccusesNoHealthyOne(t *testing.T) {
	for _, half := range []time.Duration{20 * time.Second, 60 * time.Second, 100 * time.Second} {
		t.Run(half.String(), func(t *testing.T) {
			c := usual()
			c.agents = []agent{{name: "dead", ip: "198.51.100.200", queued: true}}
			for i := range 10 {
				c.agents = append(c.agents, agent{name: fmt.Sprintf("healthy-%d", i), ip: fmt.Sprintf("198.51.100.%d", 201+i), queued: true})
			}
			settledHouse(t, c, func(h *house) {
				died := time.Now()
				h.net.state(func(n *network) { n.dead["dead"] = true })
				for i := range int(2 * time.Hour / half) {
					h.net.state(func(n *network) { n.down = i%2 == 0 })
					h.run(half)
				}
				opened := h.rows("SELECT host_name || ' ' || (opened_at - ?) FROM incidents WHERE rule_kind = 'host_offline' ORDER BY opened_at", died.Unix())
				if len(opened) != 1 || !strings.HasPrefix(opened[0], "dead ") {
					t.Errorf("host alerts (name, seconds after the death): %q", opened)
				}
				t.Log("opened", opened)
			})
		})
	}
}

func TestFR_ALERT_05_ARY110_R2_AHeartbeatDeadForDaysHidesNoDeadServer(t *testing.T) {
	settledHouse(t, oneServer("http://ntfy.lan"), func(h *house) {
		h.net.state(func(n *network) { n.dead["beat.example.com"] = true })
		h.run(time.Hour)
		h.mustHearOfTheServer("vps stopped", "vps.example.net")
	})
}

func TestFR_ALERT_05_ARY110_R3_TheSecondServerToDieIsReported(t *testing.T) {
	c := oneServer("http://ntfy.example.com", "http://ntfy.lan")
	c.heartbeat = ""
	c.checks = []string{"http://ntfy.example.com/", "http://site0.example.net/"}
	c.agents = []agent{{name: "vps-a", ip: "198.51.100.20"}, {name: "vps-b", ip: "198.51.100.10"}}
	settledHouse(t, c, func(h *house) {
		h.net.state(func(n *network) { n.dead["198.51.100.10"], n.dead["vps-b"] = true, true })
		h.run(time.Hour)
		died := time.Now()
		h.net.state(func(n *network) { n.dead["198.51.100.20"], n.dead["vps-a"] = true, true })
		h.run(time.Hour)
		for _, words := range []string{"vps-a stopped", "ntfy.example.com"} {
			if got := h.since(died, atHome, words); len(got) == 0 || got[0].at.Sub(died) > 5*time.Minute {
				t.Errorf("%s: %d messages; incidents %q; history %q", words, len(got), h.incidents(), h.history())
			}
		}
	})
}

func oneServer(channels ...string) cfg {
	c := usual()
	c.checks = []string{"http://vps.example.net/"}
	c.agents = []agent{{name: "vps", ip: "198.51.100.30"}}
	c.channels = channels
	return c
}

func (h *house) mustHearOfTheServer(words ...string) {
	h.t.Helper()
	died := time.Now()
	h.net.state(func(n *network) { n.dead["198.51.100.30"], n.dead["vps"] = true, true })
	h.run(time.Hour)
	for _, w := range words {
		if got := h.since(died, atHome, w); len(got) == 0 || got[0].at.Sub(died) > 5*time.Minute {
			h.t.Errorf("%s: %d messages; incidents %q; history %q", w, len(got), h.incidents(), h.history())
		}
	}
}

func TestFR_CHECK_12_ARY110_R6_AnAlertClosedByHandAsksNobody(t *testing.T) {
	settledHouse(t, oneServer("http://ntfy.lan"), func(h *house) {
		h.net.state(func(n *network) { n.dead["vps"] = true })
		h.run(10 * time.Minute)
		h.config("UPDATE incidents SET status = 'resolved', resolved_at = ?, resolve_reason = 'manual', manual_latch = 1 WHERE host_name = 'vps'", time.Now().Unix())
		h.run(time.Minute)
		h.net.state(func(n *network) { n.dials = nil })
		h.run(time.Hour)
		h.net.state(func(n *network) {
			if len(n.dials) > 0 {
				t.Errorf("%d connections in an hour", len(n.dials))
			}
		})
	})
}

func TestFR_HUB_05_ARY110_C11_R7_OnlyAnAddressThatHasAnsweredIsAWitness(t *testing.T) {
	c := oneServer("http://ntfy.example.com")
	settledHouse(t, c, func(h *house) {
		hosts := func() (out []string) {
			list, err := witnesses(h.db, h.key)(h.t.Context())
			if err != nil {
				t.Fatal(err)
			}
			for _, w := range list {
				if w.Port != "" {
					out = append(out, w.Host)
				}
			}
			slices.Sort(out)
			return out
		}
		all := []string{"beat.example.com", "ntfy.example.com", "vps.example.net"}
		if got := hosts(); !slices.Equal(got, all) {
			t.Fatalf("witnesses %q", got)
		}
		h.config("UPDATE notification_channels SET last_test_ok = NULL, updated_at = last_success_at + 60")
		if got := hosts(); slices.Contains(got, "ntfy.example.com") {
			t.Error("a channel that never answered at its new address")
		}
		h.config("UPDATE notification_channels SET last_test_ok = 1")
		if got := hosts(); !slices.Contains(got, "ntfy.example.com") {
			t.Error("the test reached it")
		}
		for failure, want := range map[string]bool{"": false, "timeout": true, "connect_failed": true, "dns_failed": true, "http_5xx (503)": false, "tls_failed": false} {
			h.config("UPDATE notification_channels SET last_error = nullif(?, ''), last_error_at = iif(?1 = '', NULL, unixepoch())", failure)
			list, err := witnesses(h.db, h.key)(h.t.Context())
			if err != nil {
				t.Fatal(err)
			}
			for _, w := range list {
				if w.Host == "ntfy.example.com" && (w.Failed > 0) != want {
					t.Errorf("a channel whose last message failed with %q: failed at %d", failure, w.Failed)
				}
			}
		}
		h.config("UPDATE notification_channels SET last_test_ok = NULL, last_success_at = NULL")
		h.halt()
		h.metricExec("DELETE FROM metrics_meta WHERE key = 'heartbeat.last_ok'")
		h.metricExec("UPDATE check_state SET last_ok_at = NULL")
		if got := hosts(); len(got) != 0 {
			t.Errorf("nothing has answered, yet %q", got)
		}
		h.start()
	})
}

func (h *house) metricExec(query string) {
	h.t.Helper()
	if err := h.db.Metrics.Writer.Do(h.t.Context(), func(tx *sqlitex.Tx) error {
		_, err := tx.Exec(query)
		return err
	}); err != nil {
		h.t.Fatal(err)
	}
}
