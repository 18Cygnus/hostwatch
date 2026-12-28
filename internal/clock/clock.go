package clock

import (
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Clock interface {
	Now() time.Time
}

type Timers interface {
	Elapsed() time.Duration
	After(time.Duration) <-chan time.Time
}

type Real struct{}

func (Real) Now() time.Time { return time.Now() }

type Fake struct {
	mu      sync.Mutex
	now     time.Time
	elapsed time.Duration
	waiting []waiter
}

type waiter struct {
	due  time.Duration
	fire chan time.Time
}

func NewFake(now time.Time) *Fake { return &Fake{now: now} }

func (f *Fake) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *Fake) Advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
	f.elapsed += max(d, 0)
	f.waiting = slices.DeleteFunc(f.waiting, func(w waiter) bool {
		if w.due > f.elapsed {
			return false
		}
		w.fire <- f.now
		return true
	})
}

func (f *Fake) Jump(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
}

func (f *Fake) Elapsed() time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.elapsed
}

func (f *Fake) After(d time.Duration) <-chan time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	fire := make(chan time.Time, 1)
	if d <= 0 {
		fire <- f.now
	} else {
		f.waiting = append(f.waiting, waiter{f.elapsed + d, fire})
	}
	return fire
}

func After(d time.Duration) <-chan time.Time { return time.After(d) }

type realTimers struct{ elapsed func() time.Duration }

func RealTimers() Timers { return realTimers{Stopwatch()} }

func (r realTimers) Elapsed() time.Duration { return r.elapsed() }

func (realTimers) After(d time.Duration) <-chan time.Time { return time.After(d) }

func Stopwatch() func() time.Duration {
	start := time.Now()
	return func() time.Duration { return time.Since(start) }
}

type Tally struct {
	mu   sync.Mutex
	next time.Time
	n    int
}

func (t *Tally) Add(now time.Time, events int) (report int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.n += events; t.n == 0 || now.Before(t.next) {
		return 0
	}
	report, t.n, t.next = t.n, 0, now.Add(time.Minute)
	return report
}

func Short(d time.Duration) string {
	d = max(d.Round(time.Second), 0)
	var parts []string
	for _, unit := range []struct {
		size time.Duration
		name string
	}{{time.Hour, "h"}, {time.Minute, "m"}, {time.Second, "s"}} {
		if n := d / unit.size; n > 0 {
			parts = append(parts, strconv.Itoa(int(n))+unit.name)
			d -= n * unit.size
		}
	}
	if parts == nil {
		return "0s"
	}
	return strings.Join(parts, " ")
}
