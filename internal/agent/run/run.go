package run

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/18cygnus/hostwatch/internal/agent/client"
	"github.com/18cygnus/hostwatch/internal/agent/creds"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/proto"
	"github.com/18cygnus/hostwatch/internal/version"
)

const (
	ExitNotEnrolled = 4
	ExitUnavailable = 69
	ExitWrite       = 74
	ExitConfig      = 78

	defaultInterval = 15 * time.Second
	minInterval     = 10 * time.Second
	maxInterval     = 60 * time.Second
	finalPush       = 5 * time.Second
	maxSkew         = 5 * time.Minute
)

type Source interface {
	Collect(context.Context) proto.Sample
	Host(proto.Sample) proto.HostInfo
}

type Options struct {
	HubURL, Token, CredsFile      string
	Name, Group, Provider, Region string
	Interval                      time.Duration
	AllowInsecureHTTP             bool
	Source                        Source
	Clock                         clock.Clock
	Log                           *slog.Logger
	Out                           io.Writer
	Transport                     http.RoundTripper
}

type Error struct {
	Code int
	Err  error
}

func (e *Error) Error() string { return e.Err.Error() }

func (e *Error) Unwrap() error { return e.Err }

func fail(code int, format string, args ...any) error {
	return &Error{code, fmt.Errorf(format, args...)}
}

func (o Options) client(hubURL string) (*client.Client, error) {
	c, err := client.New(hubURL, o.AllowInsecureHTTP)
	if err != nil {
		return nil, &Error{ExitConfig, err}
	}
	if o.Transport != nil {
		c.HTTP.Transport = o.Transport
	}
	return c, nil
}

type reading struct {
	sample proto.Sample
	host   proto.HostInfo
}

type agent struct {
	Options
	cred     creds.Credentials
	hub      *client.Client
	queue    *client.Queue
	state    creds.State
	host     proto.HostInfo
	interval atomic.Int64
	elapsed  func() time.Duration
	logged   map[string]time.Duration
	dropped  int
}

func Run(ctx context.Context, o Options) error {
	if o.Interval != 0 && (o.Interval < minInterval || o.Interval > maxInterval) {
		return fail(ExitConfig, "interval must be 10 to 60 seconds")
	}
	if o.HubURL != "" {
		if _, err := o.client(o.HubURL); err != nil {
			return err
		}
	}
	cred, err := creds.Open(o.CredsFile, o.Log)
	if errors.Is(err, fs.ErrNotExist) {
		if o.Token == "" || o.HubURL == "" {
			return fail(ExitConfig, "not enrolled: run hw agent enroll --hub URL --token TOKEN, or set HW_HUB_URL and HW_TOKEN")
		}
		if err := Enroll(ctx, o, false); err != nil {
			return err
		}
		cred, err = creds.Open(o.CredsFile, o.Log)
	}
	if err != nil {
		return &Error{ExitConfig, err}
	}
	hub, err := o.client(cred.HubURL)
	if err != nil {
		return err
	}
	if o.HubURL != "" && o.HubURL != cred.HubURL {
		o.Log.Warn("--hub and HW_HUB_URL are ignored after enrollment, edit hub_url in the credentials file to move", "hub_url", cred.HubURL)
	}
	a := &agent{Options: o, cred: cred, hub: hub, elapsed: clock.Stopwatch(), logged: map[string]time.Duration{}}
	return a.loop(ctx)
}

func (a *agent) loop(ctx context.Context) error {
	a.interval.Store(int64(cmp.Or(a.Interval, defaultInterval)))
	a.host = a.Source.Host(proto.Sample{})
	a.queue = client.NewQueue(a.elapsed(), a.every())
	if err := a.save(); err != nil {
		return err
	}
	samples := make(chan reading, client.Capacity)
	sampling, stop := context.WithCancel(ctx)
	defer stop()
	go a.sample(sampling, samples)
	for ctx.Err() == nil {
		if strings.HasPrefix(a.cred.HubURL, "http:") && a.once("plain http", time.Hour) {
			a.Log.Warn("Sending the agent secret over plain HTTP. Anyone on the path can read it.")
		}
		select {
		case <-ctx.Done():
			continue
		case r := <-samples:
			a.add(r, samples)
		case <-clock.After(a.queue.Due - a.elapsed()):
		}
		if ctx.Err() == nil && a.queue.Due <= a.elapsed() {
			a.push(ctx)
		}
		if err := a.save(); err != nil {
			return err
		}
	}
	select {
	case r := <-samples:
		a.add(r, samples)
	default:
	}
	last, cancel := context.WithTimeout(context.WithoutCancel(ctx), finalPush)
	defer cancel()
	a.push(last)
	return a.save()
}

func (a *agent) sample(ctx context.Context, out chan<- reading) {
	for {
		next := clock.After(a.every())
		s := a.Source.Collect(ctx)
		select {
		case out <- reading{s, a.Source.Host(s)}:
		case <-ctx.Done():
			return
		}
		select {
		case <-next:
		case <-ctx.Done():
			return
		}
	}
}

func (a *agent) every() time.Duration { return time.Duration(a.interval.Load()) }

func (a *agent) add(first reading, more <-chan reading) {
	for {
		a.host = first.host
		a.queue.Add(first.sample)
		select {
		case first = <-more:
		default:
			a.warnDropped()
			return
		}
	}
}

func (a *agent) warnDropped() {
	if a.queue.Dropped > a.dropped && a.once("ring full", 10*time.Minute) {
		a.dropped = a.queue.Dropped
		a.Log.Warn("buffer is full, oldest samples dropped", "dropped_samples", a.dropped)
	}
}

func (a *agent) once(key string, every time.Duration) bool {
	now := a.elapsed()
	if last, ok := a.logged[key]; ok && now-last < every {
		return false
	}
	a.logged[key] = now
	return true
}

func (a *agent) reload() {
	cred, err := creds.Read(a.CredsFile)
	if err != nil || (cred.HostID == a.cred.HostID && cred.AgentSecret == a.cred.AgentSecret && cred.HubURL == a.cred.HubURL) {
		return
	}
	hub, err := a.client(cred.HubURL)
	if err != nil {
		return
	}
	if cred.HostID != a.cred.HostID {
		a.Log.Warn("enrolled as a new host, buffer of the old host discarded", "host_id", cred.HostID, "samples", a.queue.Len())
		a.queue, a.dropped = client.NewQueue(a.elapsed(), a.every()), 0
		a.state.LastOKAt, a.state.ClockSkewMS = time.Time{}, 0
		clear(a.logged)
	}
	a.cred, a.hub = cred, hub
}

func (a *agent) push(ctx context.Context) {
	a.reload()
	samples, stats := a.queue.Send()
	before := a.queue.Phase
	out := a.hub.Push(ctx, a.cred.AgentSecret, a.cred.HostID, proto.PushRequest{
		ProtocolVersion: version.ProtocolVersion,
		AgentVersion:    version.Version,
		SentAt:          a.Clock.Now().UTC(),
		IntervalSeconds: int(a.every() / time.Second),
		Host:            a.host,
		Stats:           stats,
		Samples:         samples,
	})
	discarded := a.queue.Done(a.elapsed(), a.every(), out, rand.Float64())
	if errors.Is(ctx.Err(), context.Canceled) {
		return
	}
	a.Log.Debug("push", "status", out.Status, "samples", len(samples), "buffered", a.queue.Len())
	a.warnDropped()
	a.report(out, discarded, before)
}

func (a *agent) report(out client.Outcome, discarded int, before client.Phase) {
	switch out.Kind {
	case client.Acked:
		if before != client.Online && a.once("connected", 15*time.Minute) {
			a.Log.Info("reporting to the hub", "hub", a.cred.HubURL, "host_id", a.cred.HostID)
		}
		a.acknowledged(out.Response)
	case client.Unauthorized:
		if a.once("unauthorized", 15*time.Minute) {
			a.Log.Error(fmt.Sprintf("credential rejected by hub (HTTP 401 %s) at %s. The host may have been deleted, "+
				"or the hub was restored from a backup made before this host was enrolled. Ask an admin to re-enroll: "+
				"create an enrollment token (Add host), then run hw agent enroll --token <token> --force. "+
				"The agent keeps retrying (every 5 minutes at most).", cmp.Or(out.Code, "invalid_credentials"), a.cred.HubURL))
		}
	case client.Incompatible:
		if a.once("incompatible", 15*time.Minute) {
			a.Log.Error("Agent " + version.Version + " is not supported by this hub. Update the agent.")
		}
	case client.Rejected:
		a.Log.Warn("hub rejected the batch, samples dropped", "status", out.Status, "code", out.Code,
			"request_id", out.RequestID, "samples", discarded)
	case client.TooLarge:
		if discarded > 0 {
			a.Log.Warn("sample too large for the hub, dropped", "request_id", out.RequestID, "samples", discarded)
		}
	default:
		if a.once("retry", 10*time.Minute) {
			a.Log.Warn("push failed, will retry", "status", out.Status, "code", out.Code, "request_id", out.RequestID, "reason", out.Detail)
		}
	}
}

func (a *agent) acknowledged(r proto.PushResponse) {
	a.state.LastOKAt, a.state.ClockSkewMS = a.Clock.Now().UTC(), r.ClockSkewMS
	if skew := a.Clock.Now().Sub(r.ServerTime).Abs(); skew > maxSkew && a.once("skew", time.Hour) {
		a.Log.Warn(fmt.Sprintf("Your clock differs from the hub by %d s. Enable NTP (systemd-timesyncd or chrony).", int(skew/time.Second)))
	}
	hinted := time.Duration(r.Hints.IntervalSeconds) * time.Second
	if a.Interval == 0 && hinted >= minInterval && hinted <= maxInterval {
		a.interval.Store(int64(hinted))
	}
	if u := r.Hints.PublicURL; u != "" && strings.TrimRight(u, "/") != strings.TrimRight(a.cred.HubURL, "/") && a.once("public url", time.Hour) {
		a.Log.Warn("the hub reports another public URL, edit hub_url in the credentials file to move", "public_url", u, "hub_url", a.cred.HubURL)
	}
	if older(version.Version, r.Hints.MinAgentVersion) && a.once("outdated", 24*time.Hour) {
		a.Log.Info("this agent is older than the hub asks for, update it", "version", version.Version, "min_agent_version", r.Hints.MinAgentVersion)
	}
}

func older(have, want string) bool {
	parse := func(v string) (out [3]int, ok bool) {
		core, _, _ := strings.Cut(strings.TrimPrefix(v, "v"), "-")
		parts := strings.Split(core, ".")
		if len(parts) != 3 {
			return out, false
		}
		for i, p := range parts {
			n, err := strconv.Atoi(p)
			if err != nil {
				return out, false
			}
			out[i] = n
		}
		return out, true
	}
	h, haveOK := parse(have)
	w, wantOK := parse(want)
	return haveOK && wantOK && slices.Compare(h[:], w[:]) < 0
}

func (a *agent) save() error {
	now := a.Clock.Now().UTC()
	if phase := string(a.queue.Phase); phase != a.state.State {
		a.state.State, a.state.Since = phase, now
	}
	a.state.Version, a.state.Buffered, a.state.Dropped = creds.Version, a.queue.Len(), a.queue.Dropped
	if err := creds.Save(creds.StatePath(a.CredsFile), a.state); err != nil {
		return fail(ExitWrite, "cannot write the agent state: %w", err)
	}
	return nil
}
