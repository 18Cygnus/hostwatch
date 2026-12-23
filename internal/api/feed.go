package api

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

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
	log                *slog.Logger
	keepalive, observe time.Duration

	mu                 sync.Mutex
	ring               []frame
	first, floor, last int64
	changed            chan struct{}
	open               map[string]int
}

func NewFeed(db *sqlitex.DB, s *auth.Service, c clock.Clock, log *slog.Logger) *Feed {
	first := c.Now().UnixMicro()
	return &Feed{db: db, auth: s, clock: c, log: log, keepalive: keepaliveEvery, observe: observeEvery,
		first: first, floor: first, last: first, changed: make(chan struct{}), open: map[string]int{}}
}

func render(id int64, name string, data []byte) []byte {
	return fmt.Appendf(nil, "id: %d\nevent: %s\ndata: %s\n\n", id, name, data)
}

func (f *Feed) Publish(name string, data any) {
	body, err := json.Marshal(data, json.Deterministic(true))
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

func (f *Feed) after(cursor int64) (frames []frame, newest int64, lost bool, changed <-chan struct{}) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.evict()
	if cursor < f.floor || cursor > f.last {
		return nil, f.last, true, f.changed
	}
	i := len(f.ring)
	for i > 0 && f.ring[i-1].id > cursor {
		i--
	}
	return slices.Clone(f.ring[i:]), f.last, false, f.changed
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
}

func (g *standing) valid(ctx context.Context) bool {
	commits, now := g.feed.db.Hostwatch.Writer.Commits(), g.feed.clock.Now()
	if commits == g.commits && now.Sub(g.at) < g.feed.keepalive {
		return true
	}
	valid, err := g.feed.auth.Valid(ctx, g.principal)
	if err != nil && ctx.Err() == nil {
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
	hello, _ := json.Marshal(map[string]any{"server_time": stamp(f.clock.Now()), "keepalive_seconds": int(keepaliveEvery / time.Second)})
	opening := append([]byte("retry: 1000\n\n"), render(helloID, "hello", hello)...)
	if reason != "" {
		opening = append(opening, resync(cursor, reason)...)
	}
	if !send(opening) {
		return
	}

	g := standing{feed: f, principal: p}
	beat, idle := clock.After(f.keepalive), false
	for {
		frames, newest, lost, changed := f.after(cursor)
		if !g.valid(r.Context()) {
			if r.Context().Err() == nil {
				send(render(cursor, "bye", []byte("{}")))
			}
			return
		}
		if lost {
			cursor = newest
			if !send(resync(cursor, "buffer_overflow")) {
				return
			}
		}
		for _, frame := range frames {
			if !send(frame.data) {
				return
			}
			cursor = frame.id
		}
		if idle && !send([]byte(":keepalive\n\n")) {
			return
		}
		idle = false
		select {
		case <-r.Context().Done():
			return
		case <-changed:
		case <-beat:
			beat, idle = clock.After(f.keepalive), true
		}
	}
}

func (f *Feed) resume(header string) (cursor, helloID int64, reason string) {
	_, newest, _, _ := f.after(0)
	if header == "" {
		return newest, newest, ""
	}
	seen, err := strconv.ParseInt(header, 10, 64)
	_, _, lost, _ := f.after(seen)
	switch {
	case err != nil:
		return newest, 0, "replay_unavailable"
	case seen < f.first:
		return newest, 0, "server_restart"
	case lost:
		return newest, 0, "replay_unavailable"
	}
	return seen, seen, ""
}

func resync(id int64, reason string) []byte {
	return render(id, "resync", []byte(`{"reason":"`+reason+`"}`))
}
