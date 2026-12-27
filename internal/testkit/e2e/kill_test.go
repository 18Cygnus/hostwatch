package e2e

import (
	"context"
	"fmt"
	"io"
	"math/rand/v2"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
)

type scenario struct {
	w       *world
	b       *browser
	agents  []*agent
	tags    []string
	busyFor time.Duration
}

func busy(t *testing.T) *scenario {
	t.Helper()
	w := newWorld(t)
	w.start()
	s := &scenario{w: w, b: w.admin(), busyFor: 30 * time.Millisecond}
	token := s.b.token()
	for _, name := range []string{"app", "db", "edge"} {
		a := w.agent(name, token).start()
		a.reports(time.Minute)
		s.agents = append(s.agents, a)
	}
	return s
}

func (s *scenario) load(round int) (done func()) {
	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan []string, 1)
	requests := []struct{ method, path, body string }{
		{"GET", "/api/v1/hosts", ""},
		{"GET", "/api/v1/hosts/summary", ""},
		{"GET", "/api/v1/hosts/" + s.agents[0].credentials().HostID + "/series?metric=cpu_pct&range=1h", ""},
	}
	name := func(i int) string { return fmt.Sprintf("r%d-%d", round, i) }
	writes := make([]func() (string, bool), 4)
	for i := range writes {
		req := s.b.request("POST", "/api/v1/tags", `{"name":"`+name(i)+`"}`, nil).WithContext(ctx)
		writes[i] = func() (string, bool) {
			res, err := s.b.client.Do(req)
			if err != nil {
				return "", false
			}
			defer res.Body.Close()
			return name(i), res.StatusCode == 201
		}
	}
	for _, r := range requests {
		req := s.b.request(r.method, r.path, r.body, nil).WithContext(ctx)
		go func() {
			if res, err := s.b.client.Do(req); err == nil {
				io.Copy(io.Discard, res.Body)
				res.Body.Close()
			}
		}()
	}
	go func() {
		var made []string
		for _, write := range writes {
			if tag, ok := write(); ok {
				made = append(made, tag)
			}
		}
		finished <- made
	}()
	return func() {
		s.tags = append(s.tags, <-finished...)
		cancel()
	}
}

func (s *scenario) interrupt(signal syscall.Signal, round int) {
	w := s.w
	w.t.Helper()
	w.pass(time.Duration(rand.IntN(30)+1) * time.Second)
	s.b.stream()
	victim := w.current()
	wait := rand.N(max(s.busyFor, time.Millisecond))
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		time.Sleep(wait)
		victim.cmd.Process.Signal(signal)
	}()
	defer func() { <-sent }()
	since := clock.Stopwatch()
	done := s.load(round)
	for range 3 {
		w.advance(15 * time.Second)
	}
	done()
	s.busyFor = since()
}

func (s *scenario) killWhileServing() {
	w := s.w
	w.t.Helper()
	victim, killed := w.current(), make(chan struct{})
	s.agents[0].wire.whileServed(func() {
		victim.cmd.Process.Kill()
		<-victim.exited
		close(killed)
	})
	w.until("a push is served", 5*time.Minute, func() bool {
		select {
		case <-killed:
			return true
		default:
			return false
		}
	})
	w.kill()
	w.intact()
}

func (s *scenario) recovers(after string) time.Duration {
	w := s.w
	w.t.Helper()
	before := make([]int, len(s.agents))
	for i, a := range s.agents {
		before[i] = a.wire.accepted()
	}
	w.start()
	took := w.until(after+": every agent reports again", time.Minute, func() bool {
		for i, a := range s.agents {
			if a.wire.accepted() == before[i] {
				return false
			}
		}
		return true
	})
	if got := s.b.call("GET", "/api/v1/me", ""); got.status != 200 {
		w.t.Fatalf("%s: the session is gone: %d %s", after, got.status, got.raw)
	}
	return took
}

func (s *scenario) cutRequests() (n int) {
	for _, a := range s.agents {
		for _, e := range a.wire.pushes() {
			if e.err != nil && !strings.Contains(e.err.Error(), "connection refused") {
				n++
			}
		}
	}
	return n
}

func (s *scenario) whole() {
	w := s.w
	w.t.Helper()
	have := map[string]bool{}
	for _, tag := range strings.Split(w.database(false, "SELECT name FROM tags"), "\n") {
		have[tag] = true
	}
	for _, tag := range s.tags {
		if !have[tag] {
			w.t.Fatal("answered 201 and lost: tag", tag)
		}
	}
	stored(w.t, w, s.agents...)
	w.rolledUp()
}

func (s *scenario) tag(kind string, round, i int) {
	req := s.b.request("POST", "/api/v1/tags", fmt.Sprintf(`{"name":"%s-%d-%d"}`, kind, round, i), nil)
	if res, err := s.b.client.Do(req); err == nil {
		res.Body.Close()
		if res.StatusCode == 201 {
			s.tags = append(s.tags, fmt.Sprintf("%s-%d-%d", kind, round, i))
		}
	}
}

func TestNFR_10_H6_04_KilledAHundredTimesAtRandomMoments(t *testing.T) {
	rounds := 100
	if testing.Short() {
		rounds = 5
	}
	s := busy(t)
	w := s.w
	slowest := time.Duration(0)
	for round := range rounds {
		s.interrupt(syscall.SIGKILL, round)
		w.kill()
		w.intact()
		slowest = max(slowest, s.recovers(fmt.Sprintf("round %d", round)))
	}
	before := s.cutRequests()
	s.killWhileServing()
	slowest = max(slowest, s.recovers("a kill while a push is served"))
	if s.cutRequests() == before {
		t.Error("a kill while a push was being served cut no push")
	}
	for _, a := range s.agents {
		a.stop()
	}
	w.terminate()
	s.whole()
	t.Logf("%d pushes cut off in the middle", s.cutRequests())
	t.Logf("%d kills, slowest reconnect %v of fake time, %d acknowledged writes by the admin, %v of fake time in all",
		rounds+1, slowest, len(s.tags), w.clock.Elapsed())
}
