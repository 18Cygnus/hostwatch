package clock

import (
	"sync"
	"time"
)

type Clock interface {
	Now() time.Time
}

type Real struct{}

func (Real) Now() time.Time { return time.Now() }

type Fake struct {
	mu  sync.Mutex
	now time.Time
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
}

func After(d time.Duration) <-chan time.Time { return time.After(d) }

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
