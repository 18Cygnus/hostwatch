package auth

import (
	"crypto/sha256"
	"maps"
	"slices"
	"sync"
	"time"
)

const (
	failureWindow = 15 * time.Minute
	pairLimit     = 5
	addressLimit  = 30
	firstDelay    = 30 * time.Second
	maxDelay      = 15 * time.Minute
	maxSources    = 10000
)

type Quota struct {
	Limit, Remaining int
	Reset, Wait      time.Duration
}

type outcome int

const (
	succeeded outcome = iota
	abandoned
)

type pair struct {
	failures     int
	since, until time.Time
}

type source struct {
	failures []time.Time
	pairs    map[[sha256.Size]byte]*pair
	audited  time.Time
}

func (s *source) prune(now time.Time) {
	s.failures = slices.DeleteFunc(s.failures, func(at time.Time) bool { return now.Sub(at) >= failureWindow })
	maps.DeleteFunc(s.pairs, func(_ [sha256.Size]byte, p *pair) bool {
		if p.failures < pairLimit {
			return now.Sub(p.since) >= failureWindow
		}
		return now.Sub(p.until) >= failureWindow
	})
}

func (s *source) locked(now time.Time) bool {
	for _, p := range s.pairs {
		if p.until.After(now) {
			return true
		}
	}
	return len(s.failures) >= addressLimit
}

type throttle struct {
	mu      sync.Mutex
	size    int
	sources map[string]*source
}

func newThrottle(size int) *throttle {
	return &throttle{size: size, sources: map[string]*source{}}
}

func (t *throttle) source(now time.Time, address string) *source {
	if s := t.sources[address]; s != nil {
		s.prune(now)
		return s
	}
	if len(t.sources) >= t.size {
		t.makeRoom(now)
	}
	s := &source{pairs: map[[sha256.Size]byte]*pair{}}
	if len(t.sources) < t.size {
		t.sources[address] = s
	}
	return s
}

func (t *throttle) makeRoom(now time.Time) {
	for address, s := range t.sources {
		s.prune(now)
		idle := len(s.failures) == 0 && len(s.pairs) == 0
		if idle || !s.locked(now) && len(t.sources) > t.size*9/10 {
			delete(t.sources, address)
		}
	}
}

func (t *throttle) attempt(now time.Time, address, email string) (Quota, func(outcome)) {
	t.mu.Lock()
	defer t.mu.Unlock()
	s, id := t.source(now, address), sha256.Sum256([]byte(email))
	p := s.pairs[id]
	q := Quota{Limit: pairLimit}
	if n := len(s.failures); n >= addressLimit {
		q.Wait = s.failures[n-addressLimit].Add(failureWindow).Sub(now)
	}
	if p != nil {
		q.Wait = max(q.Wait, p.until.Sub(now))
	}
	if q.Wait > 0 {
		q.Reset = q.Wait
		return q, nil
	}
	if p == nil {
		p = &pair{since: now}
		s.pairs[id] = p
	}
	previous := p.until
	p.failures++
	if p.failures >= pairLimit {
		p.until = now.Add(min(firstDelay<<min(p.failures-pairLimit, 10), maxDelay))
	}
	s.failures = append(s.failures, now)
	q.Remaining = max(0, min(pairLimit-p.failures, addressLimit-len(s.failures)))
	q.Reset = failureWindow
	return q, func(o outcome) {
		t.mu.Lock()
		defer t.mu.Unlock()
		if i := slices.Index(s.failures, now); i >= 0 {
			s.failures = slices.Delete(s.failures, i, i+1)
		}
		p.failures--
		p.until = previous
		if o == succeeded || p.failures == 0 && s.pairs[id] == p {
			delete(s.pairs, id)
		}
	}
}

func (t *throttle) auditDue(now time.Time, address string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.sources[address]
	if s == nil {
		return true
	}
	if now.Sub(s.audited) < time.Minute {
		return false
	}
	s.audited = now
	return true
}
