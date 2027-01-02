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
	internal + "hub.(*jobs).run":                  true,
	internal + "api.(*Feed).run":                  true,
	internal + "api.(*Feed).ServeHTTP":            false,
	internal + "notify.(*Outbox).Run":             true,
	internal + "notify.(*Outbox).deliver":         false,
	internal + "check.(*Scheduler).Run":           true,
	internal + "check.(*Scheduler).work":          false,
	internal + "alert.(*Engine).Run":              true,
	internal + "alert/dispatch.(*Dispatcher).Run": true,
	internal + "backup.(*Service).Run":            true,
	internal + "backup.(*Service).upload":         true,
	internal + "uplink.(*Uplink).every":           true,
	internal + "heartbeat.(*Sender).Run":          true,
}

type hubTimers struct {
	*clock.Fake
	mu   sync.Mutex
	dues []time.Duration
	owed int
}

func (h *hubTimers) After(d time.Duration) <-chan time.Time {
	pc, _, _, _ := runtime.Caller(1)
	if name := runtime.FuncForPC(pc).Name(); !known(name) {
		panic("add " + name + " to hubWaiters")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.owed--
	h.dues = append(h.dues, h.Elapsed()+d)
	return h.Fake.After(d)
}

func (h *hubTimers) Advance(d time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	armed := len(h.dues)
	h.Fake.Advance(d)
	h.dues = slices.DeleteFunc(h.dues, func(due time.Duration) bool { return due <= h.Elapsed() })
	h.owed = armed - len(h.dues)
}

func (h *hubTimers) rearmed() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.owed <= 0
}

func known(name string) bool {
	_, listed := hubWaiters[name]
	return listed
}

func parked(ready bool) bool {
	missing := maps.Clone(hubWaiters)
	for _, g := range goroutines() {
		state, frames, _ := strings.Cut(g, "\n")
		if strings.HasPrefix(frames, "sync.(*WaitGroup).Go.func1(") {
			return false
		}
		for name := range hubWaiters {
			if !strings.Contains(frames, name+"(") {
				continue
			}
			if !strings.HasPrefix(frames, name+"(") || !strings.Contains(state, "[select") {
				return false
			}
			delete(missing, name)
		}
	}
	for _, loop := range missing {
		if ready && loop {
			return false
		}
	}
	return true
}

func (h *hubTimers) settle(ctx context.Context, ready *readiness) {
	since := clock.Stopwatch()
	await("a hub job never waited again", func() bool {
		return (h.rearmed() || since() > 5*time.Millisecond) && parked(ready.Load() && ctx.Err() == nil)
	})
}

func stopped() {
	await("a hub goroutine outlived the stop", func() bool {
		return !slices.ContainsFunc(goroutines(), func(g string) bool {
			return slices.ContainsFunc([]string{"hub.", "api.", "alert/dispatch.", "backup.", "check.", "heartbeat.", "notify.", "store/"}, func(p string) bool { return strings.Contains(g, "\n"+internal+p) })
		})
	})
}

func await(failure string, done func() bool) {
	pause := 50 * time.Microsecond
	for since := clock.Stopwatch(); !done(); pause = min(2*pause, 500*time.Microsecond) {
		time.Sleep(pause)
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
