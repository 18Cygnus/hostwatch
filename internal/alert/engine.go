package alert

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/readmodel"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const (
	tickEvery  = 15 * time.Second
	gapLimit   = 30 * time.Second
	graceFloor = 60 * time.Second
	gateLimit  = 300 * time.Second
)

type IncidentChanged struct {
	IncidentID string  `json:"incident_id"`
	Change     string  `json:"change"`
	Status     string  `json:"status"`
	Severity   string  `json:"severity"`
	HostID     *string `json:"host_id"`
	CheckID    *string `json:"check_id"`
}

type RuleStateChanged struct {
	RuleID string `json:"rule_id"`
	State  string `json:"state"`
}

type condition struct {
	firing, pending, noData bool
}

func (c condition) state() string {
	switch {
	case c.firing:
		return "firing"
	case c.pending:
		return "pending"
	}
	return "ok"
}

type hostMemory struct {
	at, resumed time.Duration
	eval        uint64
}

type pairKey struct{ rule, subject string }

type span struct {
	on   bool
	from time.Duration
}

func (s *span) mark(on bool, now time.Duration) {
	if !on {
		*s = span{}
	} else if !s.on {
		*s = span{true, now}
	}
}

func (s span) lasted(now, long time.Duration) bool { return s.on && now-s.from >= long }

type pair struct {
	judged, opened         time.Duration
	breach, calm           span
	breachEval             uint64
	reports                int
	failBase, passBase     int
	fails, passes          int
	counted, waiting, held bool
}

type Engine struct {
	db     *sqlitex.DB
	clock  clock.Clock
	timers clock.Timers
	send   func(string, any)
	log    *slog.Logger
	wake   chan struct{}

	mu         sync.Mutex
	poked      map[string]bool
	reset      map[string]bool
	resumed    map[string]time.Duration
	conditions map[string]condition

	tickAt, graceEnd time.Duration
	tickWall         time.Time
	graceDue         bool
	eval             uint64
	hosts            map[string]hostMemory
	pairs            map[pairKey]pair
	failures         clock.Tally
}

func New(db *sqlitex.DB, c clock.Clock, t clock.Timers, publish func(string, any), log *slog.Logger) *Engine {
	return &Engine{db: db, clock: c, timers: t, send: publish, log: log, wake: make(chan struct{}, 1),
		poked: map[string]bool{}, reset: map[string]bool{}, resumed: map[string]time.Duration{}, conditions: map[string]condition{},
		tickAt: t.Elapsed(), tickWall: c.Now().Round(0), graceDue: true, hosts: map[string]hostMemory{}, pairs: map[pairKey]pair{}}
}

func (e *Engine) Run(ctx context.Context) {
	var next <-chan time.Time
	for tick := true; ctx.Err() == nil; {
		if err := e.Evaluate(ctx, tick); err != nil {
			e.failed(ctx, "alerts were not evaluated", err)
		}
		if tick {
			next = e.timers.After(tickEvery)
		}
		select {
		case <-ctx.Done():
		case <-next:
			tick = true
		case <-e.wake:
			tick = false
		}
	}
}

func (e *Engine) failed(ctx context.Context, what string, err error, args ...any) {
	if n := e.failures.Add(e.clock.Now(), 1); n > 0 && ctx.Err() == nil {
		e.log.Error(what, append(args, "failures", n, "error", err)...)
	}
}

func (e *Engine) Poke(hostID string) {
	e.mu.Lock()
	e.poked[hostID] = true
	e.mu.Unlock()
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

func (e *Engine) Reset(ids ...string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, id := range ids {
		e.reset[id] = true
		delete(e.conditions, id)
	}
}

func (e *Engine) Resume(hostID string) {
	e.Reset(hostID)
	at := e.timers.Elapsed()
	e.mu.Lock()
	defer e.mu.Unlock()
	e.resumed[hostID] = at
}

func (e *Engine) Condition(ruleID string) (pending, noData bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	c := e.conditions[ruleID]
	return c.pending, c.noData
}

func (e *Engine) cancelled(key pairKey) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.reset[key.rule] || e.reset[key.subject]
}

func (e *Engine) take() (poked map[string]bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for key := range e.pairs {
		if e.reset[key.rule] || e.reset[key.subject] {
			delete(e.pairs, key)
		}
	}
	clear(e.reset)
	for id, at := range e.resumed {
		h := e.hosts[id]
		h.resumed = at
		e.hosts[id] = h
	}
	clear(e.resumed)
	poked, e.poked = e.poked, map[string]bool{}
	return poked
}

type pass struct {
	ctx        context.Context
	now        time.Duration
	wall       time.Time
	rules      []Rule
	view       readmodel.EngineView
	covered    map[string]string
	conditions map[string]condition
}

func (e *Engine) Evaluate(ctx context.Context, tick bool) error {
	now, wall := e.timers.Elapsed(), e.clock.Now().Round(0)
	if now-e.tickAt > gapLimit || wall.Sub(e.tickWall).Abs() > gapLimit {
		e.restart()
		e.tickAt, e.tickWall = now, wall
	}
	if tick {
		e.tickAt, e.tickWall = now, wall
	}
	e.eval++
	for id := range e.take() {
		h := e.hosts[id]
		h.at, h.eval = now, e.eval
		e.hosts[id] = h
	}
	p := &pass{ctx: ctx, now: now, wall: wall, covered: map[string]string{}, conditions: map[string]condition{}}
	for _, offline := range []bool{true, false} {
		if err := e.read(p); err != nil {
			return err
		}
		if e.graceDue {
			e.graceEnd, e.graceDue = now+grace(p.view, wall), false
		}
		for _, r := range p.rules {
			if (r.Kind == string(HostOffline)) == offline {
				e.judgeRule(p, r)
			}
		}
	}
	e.sweep(p)
	e.forget(p)
	return e.report(p)
}

func (e *Engine) restart() {
	e.graceDue = true
	clear(e.pairs)
	for id, h := range e.hosts {
		h.eval = 0
		e.hosts[id] = h
	}
}

func grace(v readmodel.EngineView, wall time.Time) time.Duration {
	largest := 0
	for _, h := range v.Hosts {
		largest = max(largest, h.IntervalSeconds)
	}
	if largest == 0 {
		largest = v.IntervalSeconds
	}
	out := max(graceFloor, time.Duration(v.GraceFactor*largest)*time.Second)
	if v.RestoredAt > 0 {
		out = max(out, time.Duration(min(v.RestoredAt+v.RestoreGrace-wall.Unix(), v.RestoreGrace))*time.Second)
	}
	return out
}

func (e *Engine) read(p *pass) error {
	return e.db.Hostwatch.Reader.Do(p.ctx, func(tx *sqlitex.Tx) (err error) {
		if p.rules, err = Rules(p.ctx, tx, ""); err != nil {
			return err
		}
		p.view, err = readmodel.ReadEngine(p.ctx, tx, p.wall)
		return err
	})
}

func (e *Engine) sweep(p *pass) {
	for _, i := range p.view.Incidents {
		metric, covered := p.covered[i.Key]
		if covered && (i.Kind != string(MetricThreshold) || i.Metric == metric) {
			continue
		}
		_, subject, _ := strings.Cut(i.Key, "|")
		_, subject, found := strings.Cut(subject, ":")
		if !found {
			subject = "hub"
		}
		key := pairKey{i.RuleID, subject}
		if !p.judges(i.RuleID) || e.cancelled(key) {
			continue
		}
		var err error
		if i.Status == "resolved" {
			err = e.write(p.ctx, key, func(tx *sqlitex.Tx) error { return storeconfig.ClearLatch(p.ctx, tx, i.Key) })
		} else {
			err = e.close(p, key, i.ID, "out_of_scope", "resolved", "Closed because the rule no longer covers it")
		}
		if err != nil {
			e.failed(p.ctx, "incident outside its rule not closed", err, "incident_id", i.ID)
		}
	}
}

func (p *pass) judges(ruleID string) bool {
	for _, r := range p.rules {
		if r.ID == ruleID {
			return r.Enabled && r.Params != nil
		}
	}
	return false
}

func (e *Engine) forget(p *pass) {
	for key := range e.pairs {
		if _, ok := p.conditions[key.rule]; !ok {
			delete(e.pairs, key)
		}
	}
	present := map[string]bool{}
	for _, h := range p.view.Hosts {
		present[h.ID] = true
	}
	for id := range e.hosts {
		if !present[id] {
			delete(e.hosts, id)
		}
	}
}

func (e *Engine) report(p *pass) error {
	e.mu.Lock()
	var changed []string
	for _, r := range p.rules {
		next, judged := p.conditions[r.ID]
		old := e.conditions[r.ID]
		if judged && !e.reset[r.ID] && (next.state() != old.state() || next.noData != old.noData) {
			changed = append(changed, r.ID)
		}
		if !e.reset[r.ID] {
			e.conditions[r.ID] = next
		}
	}
	e.mu.Unlock()
	if len(changed) == 0 {
		return nil
	}
	var statuses map[string]*readmodel.RuleStatus
	if err := e.db.Hostwatch.Reader.Do(p.ctx, func(tx *sqlitex.Tx) (err error) {
		statuses, err = readmodel.RuleStatuses(p.ctx, tx, "", p.wall)
		return err
	}); err != nil {
		return err
	}
	for _, id := range changed {
		if s := statuses[id]; s != nil {
			state := s.State
			if pending, _ := e.Condition(id); pending && state == "ok" {
				state = "pending"
			}
			e.send("rule.state_changed", RuleStateChanged{id, state})
		}
	}
	return nil
}

func (e *Engine) write(ctx context.Context, key pairKey, fn func(*sqlitex.Tx) error) error {
	return e.db.Hostwatch.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		if e.cancelled(key) {
			return nil
		}
		return fn(tx)
	})
}

func (e *Engine) close(p *pass, key pairKey, id, reason, event, text string) error {
	var closed []storeconfig.ClosedIncident
	err := e.write(p.ctx, key, func(tx *sqlitex.Tx) (err error) {
		closed, err = storeconfig.CloseIncident(p.ctx, tx, id, storeconfig.Closing{Reason: reason, Event: event, Text: text,
			ActorLabel: "system", At: p.wall})
		return err
	})
	if err == nil {
		e.Closed(p.ctx, closed)
	}
	return err
}

func (e *Engine) Closed(ctx context.Context, closed []storeconfig.ClosedIncident) {
	for _, i := range closed {
		e.send("incident.changed", IncidentChanged{i.ID, "resolved", "resolved", i.Severity, i.HostID, i.CheckID})
		e.event(ctx, "incident_resolved", "ok", "Resolved: "+i.Title, i)
		if i.Kind == string(HostOffline) {
			e.event(ctx, "host_online", "ok", "Resolved: "+i.Title, i)
		}
	}
}

func (e *Engine) opened(ctx context.Context, i storeconfig.ClosedIncident) {
	e.send("incident.changed", IncidentChanged{i.ID, "opened", "open", i.Severity, i.HostID, i.CheckID})
	e.event(ctx, "incident_opened", i.Severity, i.Title, i)
	if i.Kind == string(HostOffline) {
		e.event(ctx, "host_offline", i.Severity, i.Title, i)
	}
}

func (e *Engine) event(ctx context.Context, kind, level, text string, i storeconfig.ClosedIncident) {
	ctx = context.WithoutCancel(ctx)
	if err := e.db.Metrics.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		return storemetrics.AlertEvent(ctx, tx, kind, level, i.HostID, i.CheckID, i.ID, text, e.clock.Now().Unix())
	}); err != nil {
		e.failed(ctx, "alert not added to the event stream", err, "incident_id", i.ID)
	}
}
