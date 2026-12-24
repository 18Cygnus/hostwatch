package e2e

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
)

const internal = "github.com/18cygnus/hostwatch/internal/"

var hubWaiters = map[string]bool{
	internal + "hub.(*jobs).run":       true,
	internal + "api.(*Feed).run":       true,
	internal + "api.(*Feed).ServeHTTP": false,
}

type wait struct {
	in  string
	due time.Duration
}

type hubTimers struct {
	*clock.Fake
	mu    sync.Mutex
	waits map[string]wait
}

func (h *hubTimers) After(d time.Duration) <-chan time.Time {
	pc, _, _, _ := runtime.Caller(1)
	name := runtime.FuncForPC(pc).Name()
	if _, known := hubWaiters[name]; !known {
		panic("add " + name + " to hubWaiters")
	}
	header := make([]byte, 32)
	runtime.Stack(header, false)
	id, _, _ := bytes.Cut(header, []byte("["))
	fire := h.Fake.After(d)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.waits[string(id)] = wait{name, h.Elapsed() + d}
	return fire
}

func (h *hubTimers) parked(ready, lookForExits bool) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	missing := maps.Clone(hubWaiters)
	var fired []string
	for id, w := range h.waits {
		switch {
		case w.due > h.Elapsed():
			delete(missing, w.in)
		case lookForExits:
			fired = append(fired, id)
		default:
			return false
		}
	}
	for _, loop := range missing {
		if ready && loop {
			return false
		}
	}
	for _, g := range goroutines() {
		state, frames, _ := strings.Cut(g, "\n")
		for name := range hubWaiters {
			if !strings.Contains(frames, name+"(") {
				continue
			}
			selecting := strings.HasPrefix(frames, name+"(") && strings.Contains(state, "[select")
			if !selecting || slices.ContainsFunc(fired, func(id string) bool { return strings.HasPrefix(g, id) }) {
				return false
			}
		}
	}
	for _, id := range fired {
		delete(h.waits, id)
	}
	return true
}

func (h *hubTimers) settle(ctx context.Context, ready *readiness) {
	since := clock.Stopwatch()
	await("a hub job never waited again", func() bool { return h.parked(ready.Load() && ctx.Err() == nil, since() > 100*time.Millisecond) })
}

func stopped() {
	await("a hub goroutine outlived the stop", func() bool {
		return !slices.ContainsFunc(goroutines(), func(g string) bool {
			return slices.ContainsFunc([]string{"hub.", "api.", "store/"}, func(p string) bool { return strings.Contains(g, "\n"+internal+p) })
		})
	})
}

func await(failure string, done func() bool) {
	for since := clock.Stopwatch(); !done(); time.Sleep(50 * time.Microsecond) {
		if since() > 20*time.Second {
			fmt.Fprintln(os.Stderr, strings.Join(goroutines(), "\n\n"))
			panic(failure)
		}
	}
}

type readiness struct{ atomic.Bool }

func (r *readiness) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte("msg=ready")) {
		r.Store(true)
	}
	return os.Stderr.Write(p)
}
