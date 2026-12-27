package uplink

import (
	"cmp"
	"context"
	"log/slog"
	"maps"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/netguard"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const (
	budget     = 4 * time.Second
	hedge      = time.Second
	reuse      = 10 * time.Second
	vouchFor   = 30 * time.Second
	tickEvery  = 10 * time.Second
	lookupWait = time.Second
	relearn    = time.Hour
	writeWait  = 5 * time.Second
	doubtAfter = 2 * time.Minute
	remembered = 24 * time.Hour
	proofAge   = 15 * time.Minute
	proofSlack = time.Minute
	most       = 8
)

type Witness struct {
	Host, Port       string
	Primary, Failing bool
	Answered         int64
}

type Options struct {
	DB        *sqlitex.DB
	Clock     clock.Clock
	Timers    clock.Timers
	Witnesses func(context.Context) ([]Witness, error)
	Dial      func(context.Context, string) (net.Conn, error)
	Lookup    func(context.Context, string) ([]netip.Addr, error)
	Routed    func() bool
	Publish   func(string, any)
	Returned  func()
	Log       *slog.Logger
}

type attempt struct {
	at   time.Duration
	done chan struct{}
	ok   bool
}

func (a *attempt) answered() bool {
	select {
	case <-a.done:
		return a.ok
	default:
		return false
	}
}

type witness struct {
	address         string
	named, doubtful bool
	ips             []netip.Addr
}

type question struct {
	byName           bool
	host             string
	target           []netip.Addr
	suspected, after time.Duration
}

type finding int

const (
	cannotTell finding = iota
	reached
	silent
	unread
	busy
)

type gap struct{ from, to time.Duration }

type Uplink struct {
	Options
	ctx context.Context

	mu            sync.Mutex
	known         storemetrics.Witnesses
	learned       time.Duration
	tried         map[string]*attempt
	dials         []time.Duration
	vouched       map[netip.Addr]time.Duration
	asked         map[netip.Addr]bool
	down, byName  bool
	cutAt, backAt time.Duration
	toldAt, lead  time.Duration
	answeredAt    int64
	gaps          []gap
}

func New(ctx context.Context, o Options) (*Uplink, error) {
	u := &Uplink{Options: o, ctx: ctx, tried: map[string]*attempt{}, vouched: map[netip.Addr]time.Duration{}, asked: map[netip.Addr]bool{}}
	return u, o.DB.Metrics.Reader.Do(ctx, func(tx *sqlitex.Tx) error {
		outage, err := storemetrics.ReadOutage(ctx, tx)
		if err != nil {
			return err
		}
		if outage.Cut > 0 {
			u.down, u.byName = true, outage.Names
			u.cutAt, u.toldAt = o.Timers.Elapsed()-max(0, o.Clock.Now().Sub(time.Unix(outage.Cut, 0))), o.Timers.Elapsed()
		}
		u.known, err = storemetrics.ReadWitnesses(ctx, tx)
		return err
	})
}

func (u *Uplink) Run(ctx context.Context) {
	for ctx.Err() == nil {
		u.tick(ctx)
		select {
		case <-ctx.Done():
		case <-u.Timers.After(tickEvery):
		}
	}
}

func (u *Uplink) tick(ctx context.Context) {
	u.mu.Lock()
	down, q := u.down, question{byName: u.byName, suspected: u.cutAt, after: u.toldAt}
	u.mu.Unlock()
	if !down {
		u.learn(ctx)
		return
	}
	if found := u.judge(q); found == reached || found == cannotTell {
		u.restore(true)
	}
}

func (u *Uplink) Unreached(began time.Duration, host string, lookup bool) bool {
	u.mu.Lock()
	over := !u.down && began < u.backAt
	u.mu.Unlock()
	if over || u.ctx.Err() != nil {
		return over
	}
	if lookup && !u.Outside(host) {
		return false
	}
	var ips []netip.Addr
	if ip, err := netip.ParseAddr(host); err == nil {
		ips = []netip.Addr{ip}
	} else if !lookup {
		ips, _ = u.resolve(host, lookupWait)
	}
	if slices.ContainsFunc(ips, func(a netip.Addr) bool { return !netguard.Beyond(a) }) {
		return false
	}
	found := u.judge(question{lookup, host, ips, began, began})
	switch found {
	case silent:
		u.cut(began, lookup)
		return true
	case reached:
		u.restore(lookup)
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	return found != reached && u.down && (!u.byName || lookup) || began < u.backAt
}

func (u *Uplink) Silent(address netip.Addr, since time.Duration, due bool) (lost time.Duration, down, wait bool) {
	now := u.Timers.Elapsed()
	if !u.Routed() {
		u.cut(now, false)
	}
	if !netguard.Public(address) && u.alone() {
		return 0, false, false
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	lost = u.lostSince(since, now)
	at, vouched := u.vouched[address]
	switch {
	case u.down:
		return lost, true, false
	case !due || vouched && now-at < reuse:
		return lost, false, false
	case !u.asked[address] && u.ctx.Err() == nil:
		u.asked[address] = true
		go u.vouch(address, since)
	}
	return lost, false, !vouched || now-at > vouchFor
}

func (u *Uplink) alone() bool {
	u.mu.Lock()
	down := u.down
	u.mu.Unlock()
	if !down {
		return false
	}
	list, _, _, err := u.witnesses(question{})
	return err == nil && len(list) == 0
}

func (u *Uplink) lostSince(since, now time.Duration) (lost time.Duration) {
	for _, g := range u.gaps {
		lost += max(0, g.to-max(g.from, since))
	}
	if u.down {
		lost += max(0, now-max(u.cutAt, since))
	}
	return lost
}

func (u *Uplink) vouch(address netip.Addr, since time.Duration) {
	asked := u.Timers.Elapsed()
	found := u.judge(question{false, address.String(), []netip.Addr{address}, since, asked - reuse})
	if found == silent {
		u.cut(asked, false)
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	delete(u.asked, address)
	if found != busy {
		u.vouched[address] = u.Timers.Elapsed()
	}
}

func (u *Uplink) Outside(target string) bool {
	host := netguard.HostOf(target)
	if ip, err := netip.ParseAddr(host); err == nil {
		return netguard.Beyond(ip)
	}
	u.mu.Lock()
	ips := u.known.Addresses[host]
	u.mu.Unlock()
	if len(ips) > 0 {
		return !slices.ContainsFunc(ips, func(a netip.Addr) bool { return !netguard.Beyond(a) })
	}
	name := strings.TrimSuffix(strings.ToLower(host), ".")
	return strings.Contains(name, ".") && !slices.ContainsFunc([]string{".local", ".lan", ".home", ".internal", ".home.arpa", ".localdomain"},
		func(suffix string) bool { return strings.HasSuffix(name, suffix) })
}

func (u *Uplink) Answered(since int64) bool {
	u.mu.Lock()
	dialled := u.answeredAt
	u.mu.Unlock()
	if dialled >= since-int64(proofSlack/time.Second) {
		return true
	}
	all, err := u.Witnesses(u.ctx)
	return err == nil && slices.ContainsFunc(all, func(w Witness) bool {
		ips, _ := u.addresses(w.Host)
		return w.Port != "" && w.Answered >= since && len(ips) > 0 && !slices.ContainsFunc(ips, func(a netip.Addr) bool { return !netguard.Public(a) })
	})
}

func (u *Uplink) judge(q question) finding {
	if !u.Routed() {
		return silent
	}
	list, known, proven, err := u.witnesses(q)
	if err != nil {
		u.complain("the witnesses of the internet connection were not read", err)
		return unread
	}
	switch {
	case proven:
		return reached
	case known || !slices.ContainsFunc(list, func(w witness) bool { return !w.doubtful }):
		return cannotTell
	}
	return u.ask(list, q.after)
}

func sameMachine(a, b netip.Addr) bool {
	a, b = a.Unmap(), b.Unmap()
	bits := 32
	if a.Is6() {
		bits = 64
	}
	network, err := a.Prefix(bits)
	return err == nil && network.Contains(b)
}

func domain(name string) string {
	labels := strings.Split(strings.ToLower(strings.TrimSuffix(name, ".")), ".")
	return strings.Join(labels[max(0, len(labels)-2):], ".")
}

func (u *Uplink) witnesses(q question) (out []witness, known, proven bool, err error) {
	all, err := u.Witnesses(u.ctx)
	u.mu.Lock()
	if u.down {
		q.suspected = u.cutAt
	}
	started := u.Clock.Now().Add(-u.Timers.Elapsed())
	at, after := started.Add(q.suspected).Unix(), started.Add(q.after).Unix()
	failing := u.known.Failing
	u.mu.Unlock()
	before := func(w Witness, margin time.Duration) bool {
		since, was := failing[net.JoinHostPort(w.Host, w.Port)]
		return was && since+int64(margin/time.Second) < at
	}
	all = slices.DeleteFunc(slices.Clone(all), func(w Witness) bool { return w.Port == "" })
	slices.SortStableFunc(all, func(a, b Witness) int {
		switch x, y := before(a, doubtAfter), before(b, doubtAfter); {
		case x == y:
			return 0
		case y:
			return -1
		}
		return 1
	})
	known = slices.ContainsFunc(all, func(w Witness) bool { return w.Host == q.host }) &&
		!slices.ContainsFunc(all, func(w Witness) bool { return w.Host == q.host && !before(w, 0) })
	primary := false
	var spare []witness
	var taken []netip.Addr
	for _, w := range all {
		ips, named := u.addresses(w.Host)
		if len(ips) == 0 || slices.ContainsFunc(ips, func(a netip.Addr) bool { return !netguard.Public(a) }) {
			continue
		}
		primary = primary || w.Primary
		proven = proven || w.Answered > after && (named || !q.byName)
		if w.Host == q.host || q.byName && (!named || domain(w.Host) == domain(q.host)) || slices.ContainsFunc(q.target, on(ips)) {
			continue
		}
		next := witness{net.JoinHostPort(w.Host, w.Port), named, before(w, doubtAfter), ips}
		switch {
		case slices.ContainsFunc(append(out, spare...), func(o witness) bool { return o.address == next.address }):
		case slices.ContainsFunc(taken, on(ips)):
			spare = append(spare, next)
		default:
			out, taken = append(out, next), append(taken, ips...)
		}
	}
	out = append(out, spare...)
	if !primary {
		return nil, known, false, err
	}
	return out[:min(most, len(out))], known, proven, err
}

func on(ips []netip.Addr) func(netip.Addr) bool {
	return func(b netip.Addr) bool {
		return slices.ContainsFunc(ips, func(a netip.Addr) bool { return sameMachine(a, b) })
	}
}

func (u *Uplink) addresses(host string) (ips []netip.Addr, named bool) {
	if ip, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{ip}, false
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.known.Addresses[host], true
}

func (u *Uplink) resolve(host string, wait time.Duration) ([]netip.Addr, error) {
	ctx, cancel := context.WithTimeout(u.ctx, wait)
	defer cancel()
	return u.Lookup(ctx, host)
}

func (u *Uplink) learn(ctx context.Context) {
	all, err := u.Witnesses(ctx)
	if err != nil {
		u.complain("the witnesses of the internet connection were not read", err)
		return
	}
	now := u.Timers.Elapsed()
	u.mu.Lock()
	before := u.known
	stale := now-u.learned >= relearn
	if stale {
		u.learned = now
	}
	u.mu.Unlock()
	after := storemetrics.Witnesses{Addresses: map[string][]netip.Addr{}, Failing: map[string]int64{}}
	answering := map[string]bool{}
	for _, w := range all {
		if w.Port != "" && !w.Failing {
			answering[net.JoinHostPort(w.Host, w.Port)] = true
		}
	}
	for _, w := range all {
		if address := net.JoinHostPort(w.Host, w.Port); w.Port != "" && !answering[address] {
			after.Failing[address] = cmp.Or(before.Failing[address], u.Clock.Now().Unix())
		}
		if _, err := netip.ParseAddr(w.Host); err == nil || after.Addresses[w.Host] != nil {
			continue
		}
		ips := before.Addresses[w.Host]
		if ips == nil || stale {
			if fresh, err := u.resolve(w.Host, 5*lookupWait); err == nil && len(fresh) > 0 {
				slices.SortFunc(fresh, netip.Addr.Compare)
				ips = fresh
			} else if ips == nil && !w.Primary {
				ips = []netip.Addr{}
			}
		}
		if ips != nil {
			after.Addresses[w.Host] = ips
		}
	}
	if maps.EqualFunc(before.Addresses, after.Addresses, slices.Equal) && maps.Equal(before.Failing, after.Failing) {
		return
	}
	u.mu.Lock()
	u.known = after
	u.mu.Unlock()
	if err := u.DB.Metrics.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		return storemetrics.SaveWitnesses(ctx, tx, after, u.Clock.Now().Unix())
	}); err != nil {
		u.complain("the witnesses of the internet connection were not stored", err)
	}
}

func (u *Uplink) ask(list []witness, after time.Duration) finding {
	answers := make(chan finding, len(list))
	over := clock.After(budget)
	next, pending, unasked := 0, 0, false
	start := func() {
		address := list[next].address
		next, pending = next+1, pending+1
		go func() { answers <- u.answer(address, after) }()
	}
	start()
	for pending > 0 || next < len(list) {
		if pending == 0 {
			start()
			continue
		}
		var slow <-chan time.Time
		if next < len(list) {
			slow = clock.After(hedge)
		}
		select {
		case found := <-answers:
			pending--
			if found == reached {
				return reached
			}
			unasked = unasked || found == busy
			if next < len(list) {
				start()
			}
		case <-slow:
			for next < len(list) {
				start()
			}
		case <-over:
			pending, next = 0, len(list)
		}
	}
	if unasked {
		return busy
	}
	return silent
}

func (u *Uplink) answer(address string, after time.Duration) finding {
	for {
		a := u.attempt(address, after)
		if a == nil {
			return busy
		}
		<-a.done
		switch {
		case !a.ok:
			return silent
		case a.at >= after:
			return reached
		}
	}
}

func (u *Uplink) attempt(address string, after time.Duration) *attempt {
	now := u.Timers.Elapsed()
	u.mu.Lock()
	defer u.mu.Unlock()
	if a := u.tried[address]; a != nil && now-a.at < reuse && (a.at >= after || !a.answered()) {
		return a
	}
	u.dials = slices.DeleteFunc(u.dials, func(at time.Duration) bool { return now-at >= reuse })
	if len(u.dials) >= most {
		return nil
	}
	u.dials = append(u.dials, now)
	a := &attempt{at: now, done: make(chan struct{})}
	u.tried[address] = a
	go func() {
		defer close(a.done)
		ctx, cancel := context.WithTimeout(u.ctx, budget)
		defer cancel()
		conn, err := u.Dial(ctx, address)
		if err != nil {
			return
		}
		defer conn.Close()
		at, err := netip.ParseAddrPort(conn.RemoteAddr().String())
		if a.ok = err == nil && netguard.Public(at.Addr()); a.ok {
			u.mu.Lock()
			defer u.mu.Unlock()
			u.answeredAt = u.Clock.Now().Unix()
		}
	}()
	return a
}

func (u *Uplink) aliveBefore(began time.Duration) time.Duration {
	all, err := u.Witnesses(u.ctx)
	if err != nil {
		return 0
	}
	at := u.Clock.Now().Add(began - u.Timers.Elapsed())
	var last int64
	for _, w := range all {
		if w.Answered > last && w.Answered <= at.Unix() {
			if ips, _ := u.addresses(w.Host); len(ips) > 0 && !slices.ContainsFunc(ips, func(a netip.Addr) bool { return !netguard.Public(a) }) {
				last = w.Answered
			}
		}
	}
	if before := at.Sub(time.Unix(last, 0)); before < proofAge {
		return before
	}
	return 0
}

func (u *Uplink) cut(began time.Duration, byName bool) {
	alive := u.aliveBefore(began)
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.ctx.Err() != nil {
		return
	}
	if u.down {
		u.byName = u.byName && byName
		return
	}
	if began < u.backAt {
		return
	}
	u.down, u.byName, u.cutAt, u.toldAt = true, byName, began, u.Timers.Elapsed()
	u.lead = alive
	if u.backAt > 0 {
		u.lead = min(u.lead, max(0, began-u.backAt))
	}
	at := u.Clock.Now().Add(began - u.lead - u.Timers.Elapsed()).Unix()
	u.record("warn", "hub_offline", at, func(o *storemetrics.Outage) string {
		if o.Times == 0 {
			o.Since = at
		}
		o.Cut, o.Back, o.Times, o.Names = at, 0, o.Times+1, byName
		return "The hub lost its internet connection"
	})
}

func (u *Uplink) restore(byName bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if !u.down || u.byName && !byName {
		return
	}
	u.down, u.byName = false, false
	u.backAt = u.Timers.Elapsed()
	clear(u.tried)
	u.gaps = append(slices.DeleteFunc(u.gaps, func(g gap) bool { return u.backAt-g.to > remembered }), gap{u.cutAt, u.backAt})
	lasted, back := max(0, u.backAt-u.cutAt+u.lead).Truncate(time.Second), u.Clock.Now()
	u.record("ok", "hub_online", back.Unix(), func(o *storemetrics.Outage) string {
		seconds := int64(lasted / time.Second)
		if o.Times == 1 {
			o.Since = back.Unix() - seconds
		}
		o.Cut, o.Back, o.Seconds = 0, back.Unix(), o.Seconds+seconds
		return "The hub is back online after " + clock.Short(lasted)
	})
	if u.Returned != nil {
		u.Returned()
	}
}

func (u *Uplink) record(level, kind string, at int64, change func(*storemetrics.Outage) (line string)) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(u.ctx), writeWait)
	defer cancel()
	err := u.DB.Metrics.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		outage, err := storemetrics.ReadOutage(ctx, tx)
		if err != nil {
			return err
		}
		line := change(&outage)
		if err := storemetrics.SaveOutage(ctx, tx, outage, u.Clock.Now().Unix()); err != nil || kind == "" {
			return err
		}
		return storemetrics.HubEvent(ctx, tx, kind, level, line, at)
	})
	if err != nil {
		u.complain("the state of the internet connection was not stored", err)
	}
	if kind != "" {
		u.Log.Info("internet connection of the hub", "event", kind)
		u.Publish("hub.status_changed", struct{}{})
	}
}

func (u *Uplink) complain(what string, err error) {
	if u.ctx.Err() == nil {
		u.Log.Warn(what, "error", err)
	}
}
