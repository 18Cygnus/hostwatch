package alert

import (
	"cmp"
	"context"
	"log/slog"
	"maps"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/proto"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/readmodel"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const (
	tickEvery     = 15 * time.Second
	gapLimit      = 30 * time.Second
	pairGap       = 37 * time.Second
	sampleMaxAge  = 10 * time.Minute
	graceFloor    = 60 * time.Second
	steadyLeast   = 5 * time.Minute
	steadyMost    = 7 * time.Minute
	upsetsMost    = 3
	maxAwaited    = 300 * time.Second
	reconnectTime = 2 * time.Minute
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
	noData, off, muted bool
	pending            []waiting
	silent             []readmodel.Silent
}

func (c condition) equal(o condition) bool {
	return c.noData == o.noData && c.off == o.off && c.muted == o.muted && slices.Equal(c.pending, o.pending) && slices.Equal(c.silent, o.silent)
}

type waiting struct {
	name  string
	due   time.Duration
	timed bool
}

func soonest(a, b waiting) int {
	switch {
	case a.timed != b.timed && a.timed:
		return -1
	case a.timed != b.timed:
		return 1
	}
	return cmp.Or(cmp.Compare(a.due, b.due), cmp.Compare(a.name, b.name))
}

type hostMemory struct {
	at, resumed, received time.Duration
	eval                  uint64
	latest                *readmodel.Latest
	disks                 []proto.Disk
}

type pairKey struct{ rule, subject, mount string }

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
	pending, noData, timed               bool
	name, why                            string
	due                                  time.Duration
	dedup, host                          string
	judged                               time.Duration
	breach, calm, gone                   span
	breachEval                           uint64
	countedAt                            time.Duration
	reports                              int
	failBase, passBase                   int
	check, baselined, held, awaitingHost bool
	raised                               bool
	countedEval                          uint64
	fill                                 Fill
}

type Engine struct {
	Notify, Beat func()
	Silent       func(address netip.Addr, since time.Duration) (lost time.Duration, down, wait bool)

	db     *sqlitex.DB
	clock  clock.Clock
	timers clock.Timers
	send   func(string, any)
	log    *slog.Logger
	wake   chan struct{}

	mu         sync.Mutex
	poked      map[string]*proto.Sample
	checked    map[string]bool
	reset      map[string]bool
	resumed    map[string]time.Duration
	conditions map[string]condition
	touched    map[string]bool
	firing     map[string]time.Time
	forecasts  map[string]forecasted

	unseen      map[string]time.Duration
	unseenSaved time.Duration

	startAt, tickAt, graceEnd time.Duration
	before                    time.Duration
	tickWall, startWall       time.Time
	graceDue, restarted       bool
	upsets, counted           int
	steady                    time.Duration
	calming                   atomic.Int64
	eval                      uint64
	hosts                     map[string]hostMemory
	pairs                     map[pairKey]pair
	rules                     []Rule
	rulesAt                   uint64
	failures                  clock.Tally
	faults                    atomic.Uint64
}

func New(db *sqlitex.DB, c clock.Clock, t clock.Timers, publish func(string, any), log *slog.Logger) *Engine {
	e := &Engine{Notify: func() {}, Beat: func() {}, db: db, clock: c, timers: t, send: publish, log: log, wake: make(chan struct{}, 1),
		poked: map[string]*proto.Sample{}, checked: map[string]bool{}, reset: map[string]bool{}, resumed: map[string]time.Duration{}, conditions: map[string]condition{}, touched: map[string]bool{}, firing: map[string]time.Time{},
		hosts: map[string]hostMemory{}, pairs: map[pairKey]pair{}, forecasts: map[string]forecasted{}}
	e.steady = steadyLeast
	e.restart(t.Elapsed(), c.Now().Round(0))
	return e
}

func (e *Engine) begin(ctx context.Context) {
	if err := e.db.Metrics.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		e.counted, err = storemetrics.Upsets(ctx, tx)
		return err
	}); err != nil {
		e.failed(ctx, "earlier starts and stalls not read", err)
	}
	e.upsets = e.counted + 1
	e.count(ctx)
}

func (e *Engine) Run(ctx context.Context) {
	e.begin(ctx)
	var next <-chan time.Time
	for tick := true; ctx.Err() == nil; {
		began := e.timers.Elapsed()
		e.round(ctx, tick)
		if tick {
			next = e.timers.After(e.untilNext(began))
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

func (e *Engine) untilNext(began time.Duration) time.Duration {
	next, now := tickEvery, e.timers.Elapsed()
	for _, m := range e.pairs {
		if m.pending && m.timed && m.due > began {
			next = min(next, max(m.due-now, now-began))
		}
	}
	return next
}

func (e *Engine) round(ctx context.Context, tick bool) {
	faults := e.faults.Load()
	if err := e.Evaluate(ctx, tick); err != nil {
		e.failed(ctx, "alerts were not evaluated", err)
	}
	e.count(ctx)
	if !tick {
		return
	}
	var need time.Duration
	switch calm := e.tickAt-e.startAt >= e.steady; {
	case calm && e.upsets > 0:
		e.upsets = 0
		e.count(ctx)
	case !calm && e.upsets >= upsetsMost:
		need = e.steady
	}
	if need == 0 && e.faults.Load() == faults && !e.restarted {
		e.Beat()
	}
	if was := e.calming.Swap(int64(need)); (was == 0) != (need == 0) {
		e.send("hub.status_changed", struct{}{})
	}
	e.restarted = false
}

func (e *Engine) Calming() time.Duration { return time.Duration(e.calming.Load()) }

func (e *Engine) count(ctx context.Context) {
	if e.upsets == e.counted {
		return
	}
	if err := storemetrics.SetUpsets(ctx, e.db.Metrics.Writer, e.upsets, e.clock.Now().Unix()); err != nil {
		e.failed(ctx, "starts and stalls not counted", err)
		return
	}
	e.counted = e.upsets
}

func (e *Engine) failed(ctx context.Context, what string, err error, args ...any) {
	e.faults.Add(1)
	if n := e.failures.Add(e.clock.Now(), 1); n > 0 && ctx.Err() == nil {
		e.log.Error(what, append(args, "failures", n, "error", err)...)
	}
}

func (e *Engine) Poke(hostID string, newest *proto.Sample) {
	e.mu.Lock()
	if newest != nil || e.poked[hostID] == nil {
		e.poked[hostID] = newest
	}
	e.mu.Unlock()
	e.Wake()
}

func (e *Engine) Checked(hostID string) {
	e.mu.Lock()
	e.checked[hostID] = true
	e.mu.Unlock()
	e.Wake()
}

func (e *Engine) Wake() {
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
	return len(c.pending) > 0, c.noData
}

func (e *Engine) Firing(incidentID string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	judged, ok := e.firing[incidentID]
	return ok && e.clock.Now().Sub(judged).Abs() <= pairGap
}

func (e *Engine) Describe(ruleID string, s *readmodel.RuleStatus) {
	e.mu.Lock()
	defer e.mu.Unlock()
	c := e.conditions[ruleID]
	if len(c.pending) > 0 && s.State == "ok" {
		s.State = "pending"
	}
	if c.noData && s.Health == "ok" {
		s.Health = "no_data"
	}
	s.NoData = c.silent
	now, elapsed := e.clock.Now(), e.timers.Elapsed()
	for _, w := range c.pending {
		out := readmodel.Waiting{SubjectName: w.name}
		if w.timed {
			at := now.Add(w.due - elapsed).Truncate(time.Second).UTC()
			out.AlertsAt = &at
		}
		s.Pending = append(s.Pending, out)
	}
}

func (e *Engine) judged(incidentID string, firing bool, at time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if firing {
		e.firing[incidentID] = at
	} else {
		delete(e.firing, incidentID)
	}
}

func (e *Engine) cancelled(key pairKey) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.wasReset(key)
}

func (e *Engine) wasReset(key pairKey) bool {
	return e.reset[key.rule] || e.reset[key.subject] || e.reset[key.subject+mountKey+key.mount]
}

func (e *Engine) settle(ctx context.Context) error {
	e.mu.Lock()
	waiting := len(e.reset) > 0
	e.mu.Unlock()
	if !waiting {
		return nil
	}
	return e.db.Hostwatch.Writer.Do(ctx, func(*sqlitex.Tx) error { e.forgetReset(); return nil })
}

func (e *Engine) forgetReset() {
	e.mu.Lock()
	defer e.mu.Unlock()
	for key := range e.pairs {
		if e.wasReset(key) {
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
}

func (e *Engine) drain() (poked map[string]*proto.Sample, checked map[string]bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	poked, e.poked = e.poked, map[string]*proto.Sample{}
	checked, e.checked = e.checked, map[string]bool{}
	return poked, checked
}

type pass struct {
	ctx     context.Context
	now     time.Duration
	wall    time.Time
	zone    *time.Location
	all     bool
	poked   map[string]*proto.Sample
	checked map[string]bool
	rules   []Rule
	view    readmodel.EngineView
	covered map[string]string
	longest time.Duration

	byKey, offline map[string][]*readmodel.EngineIncident
	mounts         map[string][]string
}

func (p *pass) includes(hostID string, check bool) bool {
	_, poked := p.poked[hostID]
	return p.all || poked || check && p.checked[hostID]
}

func (e *Engine) Evaluate(ctx context.Context, tick bool) error {
	if err := e.settle(ctx); err != nil {
		return err
	}
	now, wall := e.timers.Elapsed(), e.clock.Now().Round(0)
	e.eval++
	p := &pass{ctx: ctx, now: now, wall: wall, all: tick, covered: map[string]string{}}
	p.poked, p.checked = e.drain()
	for id, newest := range p.poked {
		h := e.hosts[id]
		h.at, h.eval = now, e.eval
		if newest != nil {
			h.latest, h.disks, h.received = reading(newest), newest.Disks, now
		}
		e.hosts[id] = h
	}
	if gap, moved := now-e.tickAt, wall.Sub(e.tickWall); gap > gapLimit || moved.Abs() > gapLimit {
		e.upsets++
		said := "the hub stalled or its clock jumped, so waiting alerts start counting again"
		if e.upsets >= upsetsMost {
			said = "the hub keeps stalling or restarting, or its clock keeps jumping, so alerts that wait may not be raised until it runs long enough without either"
		}
		e.log.Warn(said, "not_judged_for", gap.Round(time.Second), "clock_jumped", (moved - gap).Round(time.Second), "needed_without_a_stall", e.steady)
		e.restart(now, wall)
	}
	e.before = e.tickAt
	if tick {
		e.tickAt, e.tickWall = now, wall
	}
	if e.unseen == nil {
		if err := e.db.Metrics.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
			e.unseen, err = storemetrics.DisksUnseen(ctx, tx)
			return err
		}); err != nil {
			e.failed(ctx, "time without a disk not read", err)
		}
	}
	if e.graceDue {
		if err := e.db.Hostwatch.Writer.Do(ctx, func(tx *sqlitex.Tx) error { return storeconfig.KeyIncidentsByMount(ctx, tx) }); err != nil {
			return err
		}
	}
	for _, offline := range []bool{true, false} {
		if err := e.read(p); err != nil {
			return err
		}
		if e.graceDue {
			e.graceEnd, e.graceDue = e.startAt+grace(p.view, wall), false
			if err := storemetrics.SetStartupGrace(ctx, e.db.Metrics.Writer, wall.Add(e.graceEnd-now).Unix(), wall.Unix()); err != nil {
				e.failed(ctx, "the startup grace is not shown", err)
			}
		}
		for _, r := range p.rules {
			if (r.Kind == string(HostOffline)) == offline {
				e.judgeRule(p, r)
			}
		}
		e.closeUncovered(p, offline)
	}
	if tick {
		e.steady = min(steadyMost, max(steadyLeast, e.graceEnd-e.startAt+p.longest))
		e.expireDisks(p)
	}
	e.forget(p)
	return e.report(p)
}

func (e *Engine) restart(now time.Duration, wall time.Time) {
	e.startAt, e.tickAt, e.startWall, e.tickWall, e.graceDue, e.restarted = now, now, wall, wall, true, true
	clear(e.pairs)
	e.mu.Lock()
	clear(e.firing)
	clear(e.forecasts)
	e.mu.Unlock()
	for id, h := range e.hosts {
		h.eval, h.latest, h.disks = 0, nil, nil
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
	uptimes, latest := map[string]int64{}, map[string]*readmodel.Latest{}
	for id, h := range e.hosts {
		if h.latest == nil || p.now-h.received > sampleMaxAge {
			continue
		}
		latest[id] = h.latest
		if up := h.latest.UptimeSeconds; up != nil && *up <= int64(readmodel.RebootWindow/time.Second) {
			uptimes[id] = *up
		}
	}
	committed := e.db.Hostwatch.Writer.Commits() + 1
	err := e.db.Hostwatch.Reader.Do(p.ctx, func(tx *sqlitex.Tx) (err error) {
		if p.rules = e.rules; e.rulesAt != committed {
			if p.rules, err = Rules(p.ctx, tx, ""); err != nil {
				return err
			}
			e.rules, e.rulesAt = p.rules, committed
		}
		p.view, err = readmodel.ReadEngine(p.ctx, tx, p.wall, uptimes)
		return err
	})
	p.index()
	p.zone = zoneOf(p.view.Timezone)
	for i := range p.view.Hosts {
		p.view.Hosts[i].Latest = latest[p.view.Hosts[i].ID]
	}
	return err
}

func (p *pass) index() {
	p.byKey, p.offline, p.mounts = map[string][]*readmodel.EngineIncident{}, map[string][]*readmodel.EngineIncident{}, map[string][]string{}
	for i := range p.view.Incidents {
		o := &p.view.Incidents[i]
		p.byKey[o.Key] = append(p.byKey[o.Key], o)
		if o.Kind == string(HostOffline) && o.HostID != "" {
			p.offline[o.HostID] = append(p.offline[o.HostID], o)
		}
		if whole, mount, found := strings.Cut(o.Key, mountKey); found {
			p.mounts[whole] = append(p.mounts[whole], mount)
		}
	}
}

func reading(s *proto.Sample) *readmodel.Latest {
	out := &readmodel.Latest{SampledAt: s.TS, CPUPct: s.CPUPct, UptimeSeconds: s.UptimeSeconds}
	if s.MemTotalBytes != nil && *s.MemTotalBytes > 0 && s.MemAvailableBytes != nil {
		available := 100 * float64(*s.MemAvailableBytes) / float64(*s.MemTotalBytes)
		out.MemAvailPct = &available
	}
	if disk, used := storemetrics.Fullest(s.Disks); disk != nil {
		out.DiskUsedPct, out.DiskWorstMount = &used, &disk.Mount
	}
	return out
}

func (e *Engine) closeUncovered(p *pass, offline bool) {
	checkHosts := map[string]string{}
	for _, c := range p.view.Checks {
		checkHosts[c.ID] = c.HostID
	}
	for _, i := range p.view.Incidents {
		metric, covered := p.covered[i.Key]
		if (i.Kind == string(HostOffline)) != offline || covered && (i.Kind != string(MetricThreshold) || i.Metric == metric) {
			continue
		}
		_, subject, _ := strings.Cut(i.Key, "|")
		subject, mount, _ := strings.Cut(subject, mountKey)
		kind, id, _ := strings.Cut(subject, ":")
		if id == "" {
			id = subject
		}
		key, host := pairKey{i.RuleID, id, mount}, id
		if kind == "check" {
			host = checkHosts[id]
		}
		if !p.includes(host, kind == "check") || !p.judges(i.RuleID) {
			continue
		}
		var err error
		switch {
		case i.Status == "resolved":
			err = e.write(p.ctx, key, func(tx *sqlitex.Tx) error { return storeconfig.ClearLatch(p.ctx, tx, i.Key) })
		case proto.FromFileManager(mount):
			err = e.letGo(p, key, i, notAlerted)
		default:
			var said string
			if said, err = e.whyUncovered(p, i.RuleID, kind, id); err == nil {
				err = e.close(p, key, i.ID, "out_of_scope", "resolved", said)
			}
		}
		if err != nil {
			e.failed(p.ctx, "incident outside its rule not closed", err, "incident_id", i.ID)
		}
	}
}

func (e *Engine) whyUncovered(p *pass, ruleID, kind, id string) (said string, err error) {
	var subject, group string
	for _, h := range p.view.Hosts {
		if kind == "host" && h.ID == id {
			subject, group = h.Name, h.GroupID
		}
	}
	for _, c := range p.view.Checks {
		if kind == "check" && c.ID == id {
			subject, group = "the check "+c.Name, c.GroupID
		}
	}
	for _, r := range p.rules {
		if r.ID == ruleID && r.ScopeType == "group" && r.ScopeID != group && subject != "" {
			err = e.db.Hostwatch.Reader.Do(p.ctx, func(tx *sqlitex.Tx) (err error) {
				said, err = storeconfig.OutsideGroup(p.ctx, tx, r.ScopeID, subject, group)
				return err
			})
			return said, err
		}
	}
	return "Closed because the rule no longer covers it", nil
}

func (p *pass) judges(ruleID string) bool {
	return slices.ContainsFunc(p.rules, func(r Rule) bool { return r.ID == ruleID && r.Enabled && r.Params != nil })
}

func (e *Engine) forget(p *pass) {
	for key, m := range e.pairs {
		if _, ok := p.covered[m.dedup]; !ok && p.includes(m.host, m.check) {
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
	e.mu.Lock()
	defer e.mu.Unlock()
	maps.DeleteFunc(e.firing, func(_ string, judged time.Time) bool { return p.wall.Sub(judged).Abs() > pairGap })
}

func (e *Engine) report(p *pass) error {
	next, judged := map[string]condition{}, map[string][]pairKey{}
	for key := range e.pairs {
		judged[key.rule] = append(judged[key.rule], key)
	}
	for _, r := range p.rules {
		c := condition{off: !r.Enabled, muted: p.view.MutedRules[r.ID]}
		if r.Enabled && r.Params != nil {
			c.pending, c.noData, c.silent = e.summed(r, judged[r.ID])
		}
		next[r.ID] = c
	}
	e.mu.Lock()
	var changed []string
	for _, r := range p.rules {
		old, known := e.conditions[r.ID]
		if !known {
			old = condition{off: next[r.ID].off, muted: next[r.ID].muted}
		}
		if !e.reset[r.ID] {
			if !next[r.ID].equal(old) || e.touched[r.ID] {
				changed = append(changed, r.ID)
			}
			e.conditions[r.ID] = next[r.ID]
		}
	}
	clear(e.touched)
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

func (e *Engine) summed(r Rule, keys []pairKey) (pending []waiting, noData bool, silent []readmodel.Silent) {
	judged, any := map[string]bool{}, false
	for _, key := range keys {
		heard := !e.pairs[key].noData
		judged[key.subject] = judged[key.subject] || heard
		any = any || heard
	}
	named := map[string]readmodel.Silent{}
	for _, key := range keys {
		m := e.pairs[key]
		if m.pending {
			w := waiting{name: called(m.name, key.mount), timed: m.timed}
			if m.timed {
				w.due = m.due
			}
			pending = append(pending, w)
		}
		if !m.noData || r.IgnoreNoData || !m.raised && judged[key.subject] {
			continue
		}
		name, id := m.name, key.subject
		if judged[key.subject] {
			name, id = called(m.name, key.mount), key.subject+key.mount
		}
		if was, known := named[id]; !known || m.why < was.Reason {
			named[id] = readmodel.Silent{SubjectName: name, Reason: m.why}
		}
	}
	slices.SortFunc(pending, soonest)
	silent = slices.SortedFunc(maps.Values(named), func(a, b readmodel.Silent) int { return cmp.Compare(a.SubjectName, b.SubjectName) })
	if !any {
		return pending, len(silent) > 0, nil
	}
	return pending, false, silent
}

func called(name, mount string) string {
	if mount != "" && mount != "/" {
		name += " " + mount
	}
	return name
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
	var closed []storeconfig.IncidentRef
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

func (e *Engine) touch(ruleID string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.touched[ruleID] = true
}

type logged struct {
	kind, level, text string
	incident          storeconfig.IncidentRef
	checkSaid         string
}

func (e *Engine) Closed(ctx context.Context, closed []storeconfig.IncidentRef) {
	var lines []logged
	for _, i := range closed {
		e.touch(i.RuleID)
		e.Changed("resolved", "resolved", i)
		line := logged{kind: "incident_resolved", level: "ok", text: cmp.Or(i.Said, "Resolved: "+i.Title), incident: i}
		switch {
		case i.Reason != "recovered":
		case i.Kind == string(HostOffline):
			line.kind = "host_online"
		case i.Kind == string(CheckFailing):
			line.checkSaid = "ok"
		}
		lines = append(lines, line)
	}
	e.record(ctx, lines)
	e.Notify()
}

func (e *Engine) opened(ctx context.Context, i storeconfig.IncidentRef) {
	e.touch(i.RuleID)
	e.Changed("opened", "open", i)
	line := logged{kind: "incident_opened", level: i.Severity, text: i.Title, incident: i}
	switch i.Kind {
	case string(HostOffline):
		line.kind = "host_offline"
	case string(CheckFailing):
		line.checkSaid = "crit"
	}
	e.record(ctx, []logged{line})
	e.Notify()
}

func (e *Engine) Changed(change, status string, i storeconfig.IncidentRef) {
	e.send("incident.changed", IncidentChanged{i.ID, change, status, i.Severity, i.HostID, i.CheckID})
}

func (e *Engine) Reopened(ctx context.Context, i storeconfig.IncidentRef) {
	e.touch(i.RuleID)
	e.Changed("reopened", "open", i)
	e.record(ctx, []logged{{kind: "incident_opened", level: i.Severity, text: "Reopened: " + i.Title, incident: i}})
}

func (e *Engine) record(ctx context.Context, lines []logged) {
	if len(lines) == 0 {
		return
	}
	ctx = context.WithoutCancel(ctx)
	if err := e.db.Metrics.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		for _, l := range lines {
			i := l.incident
			if l.checkSaid != "" {
				joined, err := storemetrics.JoinCheckEvent(ctx, tx, i.CheckID, i.ID, l.checkSaid)
				if err != nil {
					return err
				}
				if joined {
					continue
				}
			}
			if err := storemetrics.AlertEvent(ctx, tx, l.kind, l.level, i.HostID, i.CheckID, i.ID, l.text, e.clock.Now().Unix()); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		e.failed(ctx, "alerts not added to the event stream", err, "incidents", len(lines))
	}
}
