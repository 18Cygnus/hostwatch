package api

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/18cygnus/hostwatch/internal/alert"
	"github.com/18cygnus/hostwatch/internal/auth"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/httpx"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const (
	ringSize        = 500
	ringAge         = 120 * time.Second
	keepaliveEvery  = 15 * time.Second
	writeLimit      = 10 * time.Second
	recheckEvery    = 500 * time.Millisecond
	streamsPerOwner = 10
)

type frame struct {
	id   int64
	at   time.Time
	data []byte
}

type Feed struct {
	db                 *sqlitex.DB
	auth               *auth.Service
	clock              clock.Clock
	timers             clock.Timers
	log                *slog.Logger
	fullIn             func(hostID, mount string) *int64
	keepalive, observe time.Duration

	mu                 sync.Mutex
	ring               []frame
	first, floor, last int64
	changed            chan struct{}
	open               map[string]int
}

func NewFeed(db *sqlitex.DB, s *auth.Service, c clock.Clock, t clock.Timers, log *slog.Logger) *Feed {
	first := c.Now().UnixMicro()
	return &Feed{db: db, auth: s, clock: c, timers: t, log: log, fullIn: (*alert.Engine)(nil).FullIn, keepalive: keepaliveEvery, observe: observeEvery,
		first: first, floor: first, last: first, changed: make(chan struct{}), open: map[string]int{}}
}

func render(id int64, name string, data []byte) []byte {
	return fmt.Appendf(nil, "id: %d\nevent: %s\ndata: %s\n\n", id, name, data)
}

func (f *Feed) ShowForecasts(fullIn func(hostID, mount string) *int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fullIn = fullIn
}

func (f *Feed) forecasts() func(hostID, mount string) *int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.fullIn
}

func (f *Feed) Publish(name string, data any) {
	body, err := json.Marshal(data)
	if err != nil {
		f.log.Error("event not published", "event", name, "error", err)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.last++
	f.ring = append(f.ring, frame{f.last, f.clock.Now(), render(f.last, name, body)})
	f.evict()
	f.wake()
}

type answer struct {
	http.ResponseWriter
	status int
}

func (a *answer) WriteHeader(status int) {
	a.status = status
	a.ResponseWriter.WriteHeader(status)
}

func (f *Feed) Announce(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := &answer{ResponseWriter: w}
		next.ServeHTTP(got, r)
		if got.status == http.StatusOK {
			f.Publish("hub.status_changed", struct{}{})
		}
	})
}

func (f *Feed) wake() {
	close(f.changed)
	f.changed = make(chan struct{})
}

func (f *Feed) evict() {
	oldest := f.clock.Now().Add(-ringAge)
	keep := max(0, len(f.ring)-ringSize)
	for keep < len(f.ring) && f.ring[keep].at.Before(oldest) {
		keep++
	}
	if keep > 0 {
		f.floor = f.ring[keep-1].id
		f.ring = slices.Delete(f.ring, 0, keep)
	}
}

func (f *Feed) after(cursor int64) (next frame, lost bool, changed <-chan struct{}) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.evict()
	switch {
	case cursor < f.floor || cursor > f.last:
		return frame{id: f.last}, true, f.changed
	case cursor < f.last:
		return f.ring[cursor-f.floor], false, f.changed
	}
	return frame{}, false, f.changed
}

func (f *Feed) join(owner string) (leave func(), ok bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.open[owner] >= streamsPerOwner {
		return nil, false
	}
	f.open[owner]++
	return func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.open[owner]--; f.open[owner] == 0 {
			delete(f.open, owner)
		}
	}, true
}

type standing struct {
	feed      *Feed
	principal auth.Principal
	commits   uint64
	at        time.Time
	unknown   bool
}

func (g *standing) valid(ctx context.Context) bool {
	if ctx.Err() != nil {
		return false
	}
	commits, now := g.feed.db.Hostwatch.Writer.Commits(), g.feed.clock.Now()
	if commits == g.commits && now.Sub(g.at) < recheckEvery {
		return true
	}
	valid, err := g.feed.auth.Valid(ctx, g.principal)
	if g.unknown = err != nil; g.unknown && ctx.Err() == nil && !errors.Is(err, auth.ErrReplaced) {
		g.feed.log.Error("stream closed, its credential could not be checked", "error", err)
	}
	g.commits, g.at = commits, now
	return valid
}

func (f *Feed) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := principalOf(r)
	leave, ok := f.join(p.ID())
	if !ok {
		w.Header().Set("Retry-After", "10")
		httpx.WriteProblem(w, r, httpx.Problem{Status: http.StatusTooManyRequests, Code: "rate_limited"})
		return
	}
	defer leave()
	rc := http.NewResponseController(w)
	deadline := func() { rc.SetWriteDeadline(clock.Real{}.Now().Add(writeLimit)) }
	defer deadline()
	send := func(data []byte) bool {
		deadline()
		if _, err := w.Write(data); err != nil {
			return false
		}
		return rc.Flush() == nil
	}

	cursor, helloID, reason := f.resume(r.Header.Get("Last-Event-ID"))
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodHead {
		return
	}
	hello, _ := json.Marshal(map[string]any{"server_time": stamp(f.clock.Now()), "keepalive_seconds": int(keepaliveEvery / time.Second)})
	opening := append([]byte("retry: 1000\n\n"), render(helloID, "hello", hello)...)
	if reason != "" {
		opening = append(opening, resync(cursor, reason)...)
	}
	beat, recheck := f.timers.After(f.keepalive), f.timers.After(recheckEvery)
	if !send(opening) {
		return
	}

	g := standing{feed: f, principal: p}
	for {
		next, lost, changed := f.after(cursor)
		if !g.valid(r.Context()) {
			if r.Context().Err() == nil && !g.unknown {
				send(render(cursor, "bye", []byte("{}")))
			}
			return
		}
		if lost {
			next.data = resync(next.id, "buffer_overflow")
		}
		if next.data != nil {
			if !send(next.data) {
				return
			}
			cursor = next.id
			continue
		}
		select {
		case <-r.Context().Done():
			return
		case <-changed:
		case <-recheck:
			g.at, recheck = time.Time{}, f.timers.After(recheckEvery)
		case <-beat:
			if !send([]byte(":keepalive\n\n")) {
				return
			}
			beat = f.timers.After(f.keepalive)
		}
	}
}

func (f *Feed) resume(header string) (cursor, helloID int64, reason string) {
	seen, err := strconv.ParseInt(header, 10, 64)
	next, lost, _ := f.after(seen)
	switch {
	case header == "":
		return next.id, next.id, ""
	case !lost:
		return seen, seen, ""
	case err == nil && seen < f.first:
		return next.id, 0, "server_restart"
	}
	return next.id, 0, "replay_unavailable"
}

func resync(id int64, reason string) []byte {
	return render(id, "resync", []byte(`{"reason":"`+reason+`"}`))
}
