//go:build dev

package devtools

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	mathrand "math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/18cygnus/hostwatch/internal/agent/client"
	"github.com/18cygnus/hostwatch/internal/agent/creds"
	"github.com/18cygnus/hostwatch/internal/agent/run"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/proto"
	"github.com/18cygnus/hostwatch/internal/version"
)

const (
	healthy = "healthy"
	rising  = "cpu"
	flap    = "flap"
	skewed  = "skew"
	full    = "disk"

	enrollBurst = 10
	enrollEvery = 6100 * time.Millisecond

	floodHostPerSecond   = 30
	floodRandomPerSecond = 1000
	healthPerSecond      = 1
	maxInFlight          = 256
)

var knownProfiles = []string{healthy, rising, flap, skewed, full}

type simOptions struct {
	token              string
	hosts              int
	profiles           []string
	interval, duration time.Duration
	flood              bool
}

type reading struct {
	cpu, mem, disk, load, netMbps float64
	ramGiB                        int
	uptime                        time.Duration
}

func sample(ts time.Time, r reading) proto.Sample {
	const diskTotal = int64(80) << 30
	total := int64(r.ramGiB) << 30
	available := int64(float64(total) * (1 - r.mem/100))
	used := int64(float64(diskTotal) * r.disk / 100)
	bps := r.netMbps * 1e6 / 8
	uptime := int64(r.uptime / time.Second)
	return proto.Sample{TS: ts, CPUPct: &r.cpu, Load1: &r.load, Load5: &r.load, Load15: &r.load,
		MemTotalBytes: &total, MemAvailableBytes: &available,
		Disks: []proto.Disk{{Mount: "/", TotalBytes: diskTotal, UsedBytes: &used}}, NetRxBps: &bps, NetTxBps: &bps, UptimeSeconds: &uptime}
}

type fakeHost struct {
	name, profile string
	interval      time.Duration
	offset        time.Duration
	up            func() time.Duration

	mu   sync.Mutex
	last reading
}

func newFakeHost(name, profile string, interval time.Duration) *fakeHost {
	h := &fakeHost{name: name, profile: profile, interval: interval, up: clock.Stopwatch(),
		last: reading{cpu: 10 + 40*mathrand.Float64(), mem: 30 + 30*mathrand.Float64(), disk: 20 + 40*mathrand.Float64(), netMbps: 20, ramGiB: 8}}
	switch profile {
	case skewed:
		h.offset = -time.Hour
	case full:
		h.last.disk = 97
	}
	return h
}

func (h *fakeHost) Now() time.Time { return clock.Real{}.Now().Add(h.offset) }

func (h *fakeHost) Collect(context.Context) proto.Sample {
	h.mu.Lock()
	defer h.mu.Unlock()
	walk := func(v, step, low, high float64) float64 {
		return min(high, max(low, v+step*(2*mathrand.Float64()-1)))
	}
	r := &h.last
	r.cpu, r.mem, r.netMbps = walk(r.cpu, 5, 2, 70), walk(r.mem, 2, 10, 80), walk(r.netMbps, 4, 1, 200)
	switch h.profile {
	case rising:
		r.cpu = min(98, 30+10*float64(h.up()/h.interval))
	case full:
		r.disk = walk(r.disk, 0.2, 96, 99)
	}
	r.load, r.uptime = r.cpu/25, h.up()+day
	return sample(h.Now().UTC().Truncate(time.Second), *r)
}

func (h *fakeHost) MachineID() string { return "" }

func (h *fakeHost) Host(proto.Sample) proto.HostInfo {
	ram, osName := int64(8)<<30, "Simulated Linux"
	return proto.HostInfo{Hostname: h.name, OSName: &osName, Arch: "amd64", Cores: 4, RAMTotalBytes: &ram}
}

type outcomes struct {
	Status map[string]int `json:"status"`
	P95MS  float64        `json:"p95_ms"`
	MaxMS  float64        `json:"max_ms"`
	took   []time.Duration
}

type tally struct {
	mu       sync.Mutex
	requests map[string]*outcomes
}

func (t *tally) add(request, status string, took time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	o := t.requests[request]
	if o == nil {
		o = &outcomes{Status: map[string]int{}}
		t.requests[request] = o
	}
	o.Status[status]++
	o.took = append(o.took, took)
}

func (t *tally) finish() map[string]*outcomes {
	milliseconds := func(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }
	for _, o := range t.requests {
		slices.Sort(o.took)
		o.P95MS, o.MaxMS = milliseconds(o.took[(len(o.took)*95-1)/100]), milliseconds(o.took[len(o.took)-1])
	}
	return t.requests
}

type counted struct {
	next   http.RoundTripper
	tally  *tally
	prefix string
}

func (c counted) RoundTrip(r *http.Request) (*http.Response, error) {
	took := clock.Stopwatch()
	res, err := c.next.RoundTrip(r)
	request, cause := c.prefix+path.Base(r.URL.Path), context.Cause(r.Context())
	switch {
	case err == nil:
		c.tally.add(request, strconv.Itoa(res.StatusCode), took())
	case cause == nil || cause == context.DeadlineExceeded:
		c.tally.add(request, "error", took())
	}
	return res, err
}

type sim struct {
	simOptions
	hub, dir string
	tally    tally
	log      *slog.Logger
}

type simSummary struct {
	Hosts    int                  `json:"hosts"`
	Profiles []string             `json:"profiles"`
	Seconds  float64              `json:"seconds"`
	Requests map[string]*outcomes `json:"requests"`
}

func (s *sim) client(prefix string) (*client.Client, error) {
	c, err := client.New(s.hub, true)
	if err != nil {
		return nil, err
	}
	c.HTTP.Transport.(*http.Transport).MaxIdleConnsPerHost = maxInFlight
	c.HTTP.Transport = counted{c.HTTP.Transport, &s.tally, prefix}
	return c, nil
}

func simulate(ctx context.Context, hubURL string, o simOptions, log io.Writer) (any, error) {
	dir, err := os.MkdirTemp("", "hw-sim-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	s := &sim{simOptions: o, hub: hubURL, dir: dir, tally: tally{requests: map[string]*outcomes{}},
		log: slog.New(slog.NewTextHandler(log, &slog.HandlerOptions{Level: slog.LevelError}))}
	if o.duration > 0 {
		var expire context.CancelFunc
		ctx, expire = context.WithTimeoutCause(ctx, o.duration, context.Canceled)
		defer expire()
	}
	ctx, abort := context.WithCancelCause(ctx)
	defer abort(nil)
	elapsed := clock.Stopwatch()
	var wg sync.WaitGroup
	start := func(slot int, member func(context.Context) error) {
		wg.Go(func() {
			if !wait(ctx, time.Duration(max(0, slot-enrollBurst+1))*enrollEvery) {
				return
			}
			if err := member(ctx); err != nil && ctx.Err() == nil {
				abort(err)
			}
		})
	}
	for i := range o.hosts {
		start(i, func(ctx context.Context) error { return s.agent(ctx, i) })
	}
	if o.flood {
		start(o.hosts, s.flood)
	}
	wg.Wait()
	summary := &simSummary{Hosts: o.hosts, Profiles: o.profiles, Seconds: elapsed().Round(time.Second).Seconds(), Requests: s.tally.finish()}
	if err := context.Cause(ctx); !errors.Is(err, context.Canceled) {
		return summary, err
	}
	return summary, nil
}

func wait(ctx context.Context, d time.Duration) bool {
	select {
	case <-clock.After(d):
	case <-ctx.Done():
	}
	return ctx.Err() == nil
}

func enroll(ctx context.Context, c *client.Client, token string, r proto.EnrollRequest) (proto.EnrollResponse, error) {
	for {
		response, out := c.Enroll(ctx, token, r)
		switch {
		case out.Kind == client.Acked:
			return response, nil
		case out.Status != http.StatusTooManyRequests || !wait(ctx, out.RetryAfter):
			return response, fmt.Errorf("enroll %s: %d %s %s", *r.Name, out.Status, out.Code, out.Detail)
		}
	}
}

func (s *sim) agent(ctx context.Context, i int) error {
	profile := s.profiles[i%len(s.profiles)]
	host := newFakeHost(fmt.Sprintf("sim-%02d-%s", i+1, profile), profile, s.interval)
	transport, err := s.client("")
	if err != nil {
		return err
	}
	options := run.Options{CredsFile: filepath.Join(s.dir, host.name, "credentials.json"), Interval: s.interval,
		AllowInsecureHTTP: true, Source: host, Clock: host, Log: s.log.With("host", host.name), Out: io.Discard,
		Transport: transport.HTTP.Transport}
	provider := "sim"
	enrolled, err := enroll(ctx, transport, s.token, proto.EnrollRequest{ProtocolVersion: version.ProtocolVersion,
		AgentVersion: version.Version, Name: &host.name, Provider: &provider, Host: host.Host(proto.Sample{})})
	if err != nil {
		return err
	}
	if err := creds.Save(options.CredsFile, creds.Credentials{Version: creds.Version, HubURL: s.hub, HostID: enrolled.HostID,
		AgentSecret: enrolled.AgentSecret, Name: enrolled.Name}); err != nil {
		return err
	}
	if profile != flap {
		return run.Run(ctx, options)
	}
	for {
		up, stop := context.WithTimeoutCause(ctx, 4*s.interval, context.Canceled)
		err := run.Run(up, options)
		stop()
		if err != nil || !wait(ctx, 8*s.interval) {
			return err
		}
	}
}

func (s *sim) flood(ctx context.Context) error {
	abusive, err := s.client("flood_host_")
	if err != nil {
		return err
	}
	random, err := s.client("flood_random_")
	if err != nil {
		return err
	}
	probe, err := s.client("")
	if err != nil {
		return err
	}
	target, err := url.Parse(s.hub)
	if err != nil {
		return err
	}
	if ip, _ := netip.ParseAddr(target.Hostname()); ip.Is4() && ip.IsLoopback() {
		outsideTheFloodCap := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 2)}
		probe.HTTP.Transport.(counted).next.(*http.Transport).DialContext = (&net.Dialer{Timeout: 10 * time.Second,
			LocalAddr: outsideTheFloodCap}).DialContext
	}
	host := newFakeHost("sim-flood", healthy, s.interval)
	enrolled, err := enroll(ctx, abusive, s.token, proto.EnrollRequest{ProtocolVersion: version.ProtocolVersion,
		AgentVersion: version.Version, Name: &host.name, Host: host.Host(proto.Sample{})})
	if err != nil {
		return err
	}
	push := func(c *client.Client, secret func() string) func(context.Context) {
		return func(ctx context.Context) {
			c.Push(ctx, secret(), enrolled.HostID, proto.PushRequest{ProtocolVersion: version.ProtocolVersion, AgentVersion: version.Version,
				SentAt: host.Now().UTC(), IntervalSeconds: int(s.interval / time.Second), Host: host.Host(proto.Sample{}),
				Samples: []proto.Sample{host.Collect(ctx)}})
		}
	}
	health := func(ctx context.Context) {
		req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimRight(s.hub, "/")+"/healthz", nil)
		if err != nil {
			return
		}
		if res, err := probe.HTTP.Do(req); err == nil {
			io.Copy(io.Discard, res.Body)
			res.Body.Close()
		}
	}
	var wg sync.WaitGroup
	wg.Go(func() { pace(ctx, floodHostPerSecond, push(abusive, func() string { return enrolled.AgentSecret })) })
	wg.Go(func() { pace(ctx, floodRandomPerSecond, push(random, func() string { return "hwa_" + rand.Text() })) })
	wg.Go(func() { pace(ctx, healthPerSecond, health) })
	wg.Wait()
	return nil
}

func pace(ctx context.Context, perSecond int, fire func(context.Context)) {
	var wg sync.WaitGroup
	defer wg.Wait()
	busy := make(chan struct{}, maxInFlight)
	elapsed := clock.Stopwatch()
	for sent := 0; wait(ctx, 10*time.Millisecond); {
		for due := int(elapsed() * time.Duration(perSecond) / time.Second); sent < due; sent++ {
			select {
			case busy <- struct{}{}:
				wg.Go(func() {
					fire(ctx)
					<-busy
				})
			default:
			}
		}
	}
}
