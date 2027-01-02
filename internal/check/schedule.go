package check

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/netguard"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const (
	retryGap    = 2 * time.Second
	reloadEvery = time.Second
	freshSpread = 5 * time.Second
	lateAfter   = 5 * time.Second
	stuckAfter  = 5 * time.Second
	recheck     = 20 * time.Second
	lookupRest  = 5 * time.Minute
)

var (
	ErrRunning = errors.New("check: a run of this check is in progress")
	ErrPaused  = errors.New("check: the check is paused")
	ErrStopped = errors.New("check: the hub is stopping")
)

type Judge interface{ Checked(hostID string) }

type Options struct {
	DB            *sqlitex.DB
	Probe         func(context.Context, Spec) Result
	Clock         clock.Clock
	Timers        clock.Timers
	Publish       func(string, any)
	Log           *slog.Logger
	Slots         int
	Judge         Judge
	Beat          func()
	InMaintenance func(c storeconfig.Check, at time.Time) bool
	Unreached     func(began time.Duration, host string, lookup bool) (excused, doubtful bool)
	Jitter        func(time.Duration) time.Duration
	Online        func() bool
}

type slot struct {
	check      storeconfig.Check
	due, ready time.Duration
	attempt    int
	lost       bool
	excused    bool
}

type job struct {
	slot    *slot
	check   storeconfig.Check
	attempt int
}

type Scheduler struct {
	Options
	ctx    context.Context
	wake   chan struct{}
	late   clock.Tally
	failed clock.Tally

	mu       sync.Mutex
	plan     map[string]*slot
	probing  map[string]bool
	workers  int
	finished time.Duration
}

func NewScheduler(ctx context.Context, o Options) *Scheduler {
	if o.InMaintenance == nil {
		o.InMaintenance = func(storeconfig.Check, time.Time) bool { return false }
	}
	if o.Beat == nil {
		o.Beat = func() {}
	}
	if o.Jitter == nil {
		o.Jitter = rand.N[time.Duration]
	}
	if o.Online == nil {
		o.Online = func() bool { return true }
	}
	o.Slots = max(o.Slots, 1)
	return &Scheduler{Options: o, ctx: ctx, wake: make(chan struct{}, 1),
		plan: map[string]*slot{}, probing: map[string]bool{}}
}

func SpecOf(c storeconfig.Check) Spec {
	s := Spec{Type: Type(c.Type), Target: c.Target, Timeout: time.Duration(c.TimeoutSeconds) * time.Second, Method: c.Method,
		ExpectedStatus: c.ExpectedStatus, Keyword: c.Keyword, MaxRedirects: c.MaxRedirects, SkipTLSVerify: !c.VerifyTLS}
	if c.SlowMS != nil {
		s.SlowAfter = time.Duration(*c.SlowMS) * time.Millisecond
	}
	return s
}

func every(c storeconfig.Check) time.Duration { return time.Duration(c.IntervalSeconds) * time.Second }

func (s *Scheduler) Run(ctx context.Context) {
	var workers sync.WaitGroup
	defer workers.Wait()
	var seen uint64
	for first := true; ctx.Err() == nil; {
		current := true
		if commits := s.DB.Hostwatch.Writer.Commits(); first || commits != seen {
			if err := s.load(ctx, first); err != nil {
				current = false
				s.report(ctx, "checks were not read", err)
			} else {
				seen, first = commits, false
			}
		}
		for _, j := range s.start() {
			workers.Go(func() { s.work(ctx, j) })
		}
		if current && s.moving() {
			s.Beat()
		}
		select {
		case <-ctx.Done():
		case <-s.wake:
		case <-s.Timers.After(s.idle()):
		}
	}
}

func (s *Scheduler) report(ctx context.Context, what string, err error, args ...any) {
	if n := s.failed.Add(s.Clock.Now(), 1); n > 0 && ctx.Err() == nil {
		s.Log.Error(what, append(args, "failures", n, "error", err)...)
	}
}

func (s *Scheduler) load(ctx context.Context, starting bool) error {
	var checks []storeconfig.Check
	if err := s.DB.Hostwatch.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		checks, err = storeconfig.Checks(ctx, tx, "")
		return err
	}); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now, next := s.Timers.Elapsed(), map[string]*slot{}
	for _, c := range checks {
		if c.PausedAt != nil {
			continue
		}
		if old := s.plan[c.ID]; old != nil && old.check.IntervalSeconds == c.IntervalSeconds && SpecOf(old.check) == SpecOf(c) {
			old.check, next[c.ID] = c, old
			continue
		}
		spread := every(c)
		if !starting {
			spread = min(spread, freshSpread)
		}
		due := now + s.Jitter(spread)
		next[c.ID] = &slot{check: c, due: due, ready: due}
	}
	s.plan = next
	return nil
}

func (s *Scheduler) start() (jobs []job) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.Timers.Elapsed()
	online := s.Online()
	var ready []*slot
	for id, sl := range s.plan {
		if sl.excused && online {
			sl.due, sl.ready, sl.excused = min(sl.due, now+recheck), min(sl.due, now+recheck), false
		}
		if !s.probing[id] && sl.ready <= now {
			ready = append(ready, sl)
		}
	}
	slices.SortFunc(ready, func(a, b *slot) int {
		return cmp.Or(cmp.Compare(a.ready, b.ready), strings.Compare(a.check.ID, b.check.ID))
	})
	late := 0
	for _, sl := range ready[:min(len(ready), s.Slots-s.workers)] {
		s.probing[sl.check.ID], s.workers = true, s.workers+1
		if sl.attempt == 0 && now-sl.due > lateAfter {
			late++
		}
		jobs = append(jobs, job{sl, sl.check, sl.attempt})
	}
	if n := s.late.Add(s.Clock.Now(), late); n > 0 {
		s.Log.Warn("checks start late", "late", n, "in_use", s.workers, "slots", s.Slots)
	}
	return jobs
}

func (s *Scheduler) moving() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.Timers.Elapsed()
	for _, sl := range s.plan {
		if sl.lost || now-max(sl.ready, s.finished) > stuckAfter {
			return false
		}
	}
	return true
}

func (s *Scheduler) idle() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	now, wait := s.Timers.Elapsed(), reloadEvery
	for _, sl := range s.plan {
		if sl.ready > now {
			wait = min(wait, sl.ready-now)
		}
	}
	return wait
}

func (s *Scheduler) probe(ctx context.Context, c storeconfig.Check, last bool) (result Result, excused, doubtful bool) {
	began := s.Timers.Elapsed()
	result = s.Probe(ctx, SpecOf(c))
	last = last || result.Lookup && !s.Online()
	if ctx.Err() != nil || !last || !result.Unanswered || s.Unreached == nil {
		return result, false, false
	}
	if excused, doubtful = s.Unreached(began, netguard.HostOf(c.Target), result.Lookup); excused {
		result.Error, result.LatencyMS = HubOffline, nil
	}
	return result, excused, doubtful && !excused
}

func (s *Scheduler) work(ctx context.Context, j job) {
	last := j.attempt >= j.check.Retries
	result, excused, doubtful := s.probe(ctx, j.check, last)
	again := !excused && !result.OK && result.Error != ICMPNotPermitted && (!last || doubtful && j.attempt == j.check.Retries)
	lost := false
	if ctx.Err() == nil && !again {
		_, err := s.record(ctx, j.check, result, false)
		lost = err != nil && !errors.Is(err, errStale) && !errors.Is(err, storeconfig.ErrNotFound)
		if lost {
			s.report(ctx, "a check result was not stored", err, "check_id", j.check.ID)
		}
	}
	s.finish(j, again, lost, result)
}

func (s *Scheduler) finish(j job, again, lost bool, result Result) {
	s.mu.Lock()
	now := s.Timers.Elapsed()
	s.workers, s.finished = s.workers-1, now
	if sl := s.plan[j.check.ID]; sl == j.slot {
		if again {
			sl.attempt, sl.ready = j.attempt+1, now+retryGap
		} else {
			step := every(sl.check)
			if sl.due += step; sl.due <= now {
				sl.due += (now-sl.due)/step*step + step
			}
			sl.attempt, sl.lost, sl.excused = 0, lost, result.Error == HubOffline
			if sl.excused && result.Lookup {
				sl.due = max(sl.due, now+lookupRest+s.Jitter(lookupRest))
			}
			sl.ready = sl.due
		}
	}
	s.mu.Unlock()
	s.release(j.check.ID)
}

func (s *Scheduler) claim(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sl := s.plan[id]; s.probing[id] || sl != nil && sl.attempt > 0 {
		return false
	}
	s.probing[id] = true
	return true
}

func (s *Scheduler) release(id string) {
	s.mu.Lock()
	delete(s.probing, id)
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Scheduler) RunNow(id string) (row storemetrics.CheckResult, err error) {
	if !s.claim(id) {
		return row, ErrRunning
	}
	defer s.release(id)
	c, err := storeconfig.CheckByID(s.ctx, s.DB.Hostwatch.Reader, id)
	if err != nil {
		return row, err
	}
	if c.PausedAt != nil {
		return row, ErrPaused
	}
	result, _, _ := s.probe(s.ctx, c, true)
	if s.ctx.Err() != nil {
		return row, ErrStopped
	}
	row, err = s.record(s.ctx, c, result, true)
	if errors.Is(err, errStale) {
		err = nil
	}
	if err == nil && (result.Error == ICMPNotPermitted || result.Error == HubOffline) {
		err = result.Error
	}
	return row, err
}
