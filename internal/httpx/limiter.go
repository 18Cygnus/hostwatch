package httpx

import (
	"container/list"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
)

const auditedAddresses = 10000

func LoginFailureAudits(c clock.Clock) func(address string) bool {
	each, all := NewLimiter(c, time.Minute, 1, auditedAddresses), NewLimiter(c, time.Minute, 100, 1)
	return func(address string) bool { return each.Take(address).OK && all.Take("").OK }
}

type Limiter struct {
	clock       clock.Clock
	interval    time.Duration
	burst, size int

	mu    sync.Mutex
	keys  map[string]*list.Element
	order *list.List
}

type bucket struct {
	key  string
	full time.Time
}

type Quota struct {
	OK               bool
	Limit, Remaining int
	Reset            time.Duration
	RetryAfter       time.Duration
}

func NewLimiter(c clock.Clock, interval time.Duration, burst, size int) *Limiter {
	return &Limiter{clock: c, interval: interval, burst: burst, size: size, keys: map[string]*list.Element{}, order: list.New()}
}

func (l *Limiter) Take(key string) Quota {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.clock.Now()
	el, ok := l.keys[key]
	if ok {
		l.order.MoveToFront(el)
	} else {
		if len(l.keys) >= l.size {
			delete(l.keys, l.order.Remove(l.order.Back()).(*bucket).key)
		}
		el = l.order.PushFront(&bucket{key: key})
		l.keys[key] = el
	}
	b := el.Value.(*bucket)
	full := b.full
	if full.Before(now) {
		full = now
	}
	next := full.Add(l.interval)
	wait := next.Sub(now) - time.Duration(l.burst)*l.interval
	if wait > 0 {
		return Quota{Limit: l.burst, Reset: full.Sub(now), RetryAfter: wait}
	}
	b.full = next
	return Quota{OK: true, Limit: l.burst, Remaining: int(-wait / l.interval), Reset: next.Sub(now)}
}

func (q Quota) SetHeaders(h http.Header) {
	seconds := func(d time.Duration) string { return strconv.Itoa(int((d + time.Second - 1) / time.Second)) }
	h.Set("RateLimit-Limit", strconv.Itoa(q.Limit))
	h.Set("RateLimit-Remaining", strconv.Itoa(q.Remaining))
	h.Set("RateLimit-Reset", seconds(q.Reset))
	if !q.OK {
		h.Set("Retry-After", seconds(q.RetryAfter))
	}
}
