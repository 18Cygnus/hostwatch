package uplink

import (
	"cmp"
	"context"
	"errors"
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
	redial     = 30 * time.Second
	settling   = 2 * time.Minute
	backoff    = 90 * time.Second
	overdue    = 40 * time.Second
	remembered = 24 * time.Hour
	proofAge   = 15 * time.Minute
	most       = 8
)

// Witness is an address outside that an admin entered, or, without a port, one that a server reports from.
type Witness struct {
	Host, Port       string
	Primary, Ping    bool
	Answered, Failed int64
}

func (w Witness) address() string { return net.JoinHostPort(w.Host, w.Port) }

type Options struct {
	DB        *sqlitex.DB
	Clock     clock.Clock
	Timers    clock.Timers
	Witnesses func(context.Context) ([]Witness, error)
	Dial      func(context.Context, string) (net.Conn, error)
	Lookup    func(context.Context, string) ([]netip.Addr, error)
	Routed    func() bool
	Home      func(netip.Addr) bool
	Publish   func(string, any)
	Returned  func()
	Log       *slog.Logger
}

type attempt struct {
	at   time.Duration
	done chan struct{}
	ok   bool
	call
}

func (a *attempt) answered() bool {
	select {
	case <-a.done:
		return a.ok
	default:
		return false
	}
}

type call struct {
	address string
	byName  bool
}

type witness struct {
	address     string
	named, dead bool
	ips         []netip.Addr
}

type question struct {
	byName bool
	host   string
	target []netip.Addr
	after  time.Duration
	old    bool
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
	tried         map[call]*attempt
	dials         []time.Duration
	down, byName  bool
	cutAt, backAt time.Duration
	turned        map[string]time.Duration
	fell          map[string]int64
	outside       map[string]bool
	toldAt, lead  time.Duration
	silent        map[string]time.Duration
	doubted       map[string]time.Duration
	answered      map[string]time.Duration
	watched       map[string]time.Duration
	asks          map[string]bool
	gaps          []gap
}

func New(ctx context.Context, o Options) (*Uplink, error) {
	if o.Returned == nil {
		o.Returned = func() {}
	}
	read := o.Witnesses
	o.Witnesses = func(ctx context.Context) ([]Witness, error) {
		all, err := read(ctx)
		all = slices.Clone(all)
		for i, now := 0, o.Clock.Now().Unix(); i < len(all); i++ {
			if w := &all[i]; max(w.Answered, w.Failed) > now+60 {
				w.Answered, w.Failed = 0, 0
			}
		}
		return all, err
	}
	u := &Uplink{Options: o, ctx: ctx, tried: map[call]*attempt{}, silent: map[string]time.Duration{}, doubted: map[string]time.Duration{}, answered: map[string]time.Duration{}, watched: map[string]time.Duration{}, turned: map[string]time.Duration{}, fell: map[string]int64{}, outside: map[string]bool{}}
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
	down, q := u.down, question{byName: u.byName, after: u.toldAt}
	u.mu.Unlock()
	if !down {
		u.learn(ctx)
		u.watch()
		return
	}
	if u.returned() {
		u.restore(true)
	} else if found := u.judge(q); found == reached || found == cannotTell {
		u.restore(true)
	}
}

// returned looks at what is no proof by itself: a ping, or a server that may be at home, such as one on a tailnet.
// When it fell silent with the line and answers again, the line is back, and it is outside for good.
func (u *Uplink) returned() (back bool) {
	all, err := u.Witnesses(u.ctx)
	if err != nil {
		return false
	}
	u.mu.Lock()
	now, told := u.Clock.Now().Unix(), u.clockAt(u.toldAt)
	u.mu.Unlock()
	for _, w := range all {
		ips, _ := u.addresses(w.Host)
		if w.Port != "" && len(ips) == 0 && w.Answered > told {
			fresh, _ := u.resolve(w.Host, lookupWait)
			back = back || public(fresh)
		}
		if w.Port != "" || len(ips) == 0 || !netguard.Beyond(ips[0]) || u.atHome(ips[0]) {
			continue
		}
		u.mu.Lock()
		at, silent := u.fell[w.Host]
		switch {
		case silent && w.Answered > at:
			u.outside[w.Host], back = true, true
		case !silent && !w.Ping && now-w.Answered > int64(overdue/time.Second):
			u.fell[w.Host] = now
		}
		u.mu.Unlock()
	}
	return back
}

// watch asks as soon as something outside is late, so that an outage is known before a rule is due.
func (u *Uplink) watch() {
	all, err := u.Witnesses(u.ctx)
	if err != nil {
		return
	}
	now := u.Timers.Elapsed()
	u.mu.Lock()
	early := u.backAt > 0 && now-u.backAt < 2*tickEvery
	u.mu.Unlock()
	for _, w := range all {
		if w.Ping || early {
			continue
		}
		ips, _ := u.addresses(w.Host)
		u.mu.Lock()
		fine, asked := u.watched[w.address()]
		_, mute := u.silent[w.address()]
		dead := u.known.Dead[w.address()] > 0
		back := u.clockAt(u.backAt)
		u.mu.Unlock()
		late := w.Port == "" && u.clockAt(now)-w.Answered > int64(overdue/time.Second) || w.Port != "" && (w.Failed > max(w.Answered, back) || mute)
		if !late || dead || len(ips) == 0 || !netguard.Beyond(ips[0]) || asked && now-fine < vouchFor {
			continue
		}
		found := cannotTell
		if w.Port != "" || !u.gone(all, now-time.Duration(u.clockAt(now)-w.Answered)*time.Second) {
			found = u.judge(question{host: w.Host, target: ips, after: now - reuse})
		}
		switch found {
		case silent:
			u.cut(now, false)
			return
		case reached, cannotTell:
			u.mu.Lock()
			u.watched[w.address()] = now
			u.mu.Unlock()
		}
	}
}

// Unreached judges a probe that was not answered. Excused, the hub has no internet and the target is not judged;
// doubtful, the internet is there now but may have been out during the probe, so it is worth one more try.
func (u *Uplink) Unreached(began time.Duration, host string, lookup bool) (excused, doubtful bool) {
	u.mu.Lock()
	over := !u.down && began < u.backAt
	u.mu.Unlock()
	switch {
	case over:
		return true, false
	case u.ctx.Err() != nil, lookup && !u.Outside(host):
		return false, false
	}
	var ips []netip.Addr
	if ip, err := netip.ParseAddr(host); err == nil {
		ips = []netip.Addr{ip}
	} else if !lookup {
		ips, _ = u.resolve(host, lookupWait)
	}
	if slices.ContainsFunc(ips, func(a netip.Addr) bool { return !netguard.Beyond(a) }) {
		return false, false
	}
	all, _ := u.Witnesses(u.ctx)
	failing := slices.ContainsFunc(all, func(w Witness) bool { return w.Host == host && w.Failed > w.Answered })
	old := u.dead(host)
	found := u.judge(question{lookup, host, ips, began, old})
	switch found {
	case silent:
		u.cut(began, lookup)
		u.mu.Lock()
		defer u.mu.Unlock()
		u.fell[host] = u.Clock.Now().Unix()
		return true, false
	case reached:
		u.restore(lookup)
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.down {
		u.fell[host] = u.Clock.Now().Unix()
	}
	unsure := found == busy && (u.down || u.backAt > 0 && u.Timers.Elapsed()-u.backAt < time.Minute)
	return unsure || found != reached && u.down && (!u.byName || lookup) || began < u.backAt, found == reached && (!old && !failing || u.down)
}

// Silent says how long the hub had no internet since a server last reported, whether it has none now,
// and whether it still has to find out.
func (u *Uplink) Silent(address netip.Addr, since time.Duration) (lost time.Duration, down, wait bool) {
	now := u.Timers.Elapsed()
	if !u.Routed() {
		u.cut(now, false)
	}
	if !netguard.Public(address) && u.alone() {
		return 0, false, false
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	at, asked := u.watched[net.JoinHostPort(address.String(), "")]
	return u.lostSince(since, now), u.down, !asked || now-at > 2*vouchFor
}

// Online says that the hub has internet, as far as it knows.
func (u *Uplink) Online() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return !u.down
}

// Reach says whether a message to that address has to wait for the internet, and when the address last answered again.
func (u *Uplink) Reach(target string) (held bool, again time.Duration) {
	host := netguard.HostOf(target)
	_, unnamed := netip.ParseAddr(host)
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.down && u.asks[host] && (!u.byName || unnamed != nil), u.turned[host]
}

func (u *Uplink) alone() bool {
	u.mu.Lock()
	down := u.down
	u.mu.Unlock()
	if !down {
		return false
	}
	list, _, err := u.witnesses(question{})
	return err == nil && len(list) == 0
}

func (u *Uplink) lostSince(since, now time.Duration) (lost time.Duration) {
	for _, g := range u.gaps {
		lost += max(0, min(g.to, now)-max(g.from, since))
	}
	if u.down {
		lost += max(0, now-max(u.cutAt, since))
	}
	return lost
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

// Blind says that the hub cannot tell its own outage from one of the others.
func (u *Uplink) Blind() bool {
	list, _, err := u.witnesses(question{})
	return err == nil && !slices.ContainsFunc(list, func(w witness) bool { return !w.dead })
}

// judge decides between "it is down" and "the hub has no internet". The second needs two machines outside that
// answered until now and fell silent together: the target and a witness, or two witnesses when the target was silent before.
func (u *Uplink) judge(q question) finding {
	if !u.Routed() {
		return silent
	}
	q.target = u.wholeMachine(q.target)
	list, proven, err := u.witnesses(q)
	if err != nil {
		u.complain("the witnesses of the internet connection were not read", err)
		return unread
	}
	var fresh []witness
	for _, w := range list {
		if !w.dead && !slices.ContainsFunc(fresh, func(o witness) bool { return slices.ContainsFunc(o.ips, on(w.ips)) }) {
			fresh = append(fresh, w)
		}
	}
	switch {
	case proven:
		return reached
	case len(fresh) == 0 || q.old && len(fresh) == 1:
		return cannotTell
	}
	return u.ask(list, q.after, q.byName)
}

func (u *Uplink) isOutside(w Witness, ips []netip.Addr) bool {
	u.mu.Lock()
	known := u.outside[w.Host]
	u.mu.Unlock()
	return known || !w.Ping && public(ips) && !slices.ContainsFunc(ips, u.atHome)
}

func (u *Uplink) atHome(a netip.Addr) bool { return u.Home != nil && u.Home(a) }

// wholeMachine adds the other addresses of a machine, as far as the names of the witnesses tell them.
func (u *Uplink) wholeMachine(ips []netip.Addr) []netip.Addr {
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, known := range u.known.Addresses {
		if slices.ContainsFunc(known, on(ips)) {
			ips = slices.Concat(ips, known)
		}
	}
	return ips
}

func (u *Uplink) dead(host string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	for address := range u.known.Dead {
		if netguard.HostOf(address) == host {
			return true
		}
	}
	return false
}

func (u *Uplink) clockAt(d time.Duration) int64 {
	return u.Clock.Now().Add(d - u.Timers.Elapsed()).Unix()
}

// gone says that a server stayed silent while the internet was there, longer than a healthy agent needs to connect again.
func (u *Uplink) gone(all []Witness, since time.Duration) bool {
	until := u.Timers.Elapsed() - time.Duration(u.Clock.Now().Unix()-u.lastProof(all, false))*time.Second
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, g := range u.gaps {
		if g.from < until {
			since = max(since, g.to)
		}
	}
	return until-since > backoff
}

func (u *Uplink) lastProof(all []Witness, byName bool) (last int64) {
	for _, w := range all {
		ips, named := u.addresses(w.Host)
		if byName && !named || w.Port == "" && !u.isOutside(w, ips) || w.Port != "" && !public(ips) {
			continue
		}
		last = max(last, w.Answered)
		u.mu.Lock()
		if at, was := u.answered[w.address()]; was && w.Port != "" {
			last = max(last, u.Clock.Now().Add(at-u.Timers.Elapsed()).Unix())
		}
		u.mu.Unlock()
	}
	return last
}

func public(ips []netip.Addr) bool {
	return len(ips) > 0 && !slices.ContainsFunc(ips, func(a netip.Addr) bool { return !netguard.Public(a) })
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

func (u *Uplink) witnesses(q question) (out []witness, proven bool, err error) {
	all, err := u.Witnesses(u.ctx)
	proven = u.lastProof(all, q.byName) > u.clockAt(q.after)
	u.mu.Lock()
	dead := u.known.Dead
	u.mu.Unlock()
	all = slices.DeleteFunc(all, func(w Witness) bool { return w.Port == "" })
	slices.SortStableFunc(all, func(a, b Witness) int {
		return cmp.Compare(dead[a.address()], dead[b.address()])
	})
	asks := map[string]bool{}
	var spare []witness
	var taken []netip.Addr
	for _, w := range all {
		ips, named := u.addresses(w.Host)
		if !public(ips) {
			continue
		}
		if w.Primary {
			asks[w.Host] = true
		}
		if w.Host == q.host || q.byName && (!named || domain(w.Host) == domain(q.host)) {
			continue
		}
		// What is on the machine in question says nothing by its silence, but its answer counts.
		same := slices.ContainsFunc(q.target, on(ips))
		next := witness{w.address(), named, same || dead[w.address()] > 0, ips}
		switch {
		case slices.ContainsFunc(append(out, spare...), func(o witness) bool { return o.address == next.address }):
		case same || slices.ContainsFunc(taken, on(ips)):
			spare = append(spare, next)
		default:
			out, taken = append(out, next), append(taken, ips...)
		}
	}
	out = append(out, spare...)
	u.mu.Lock()
	u.asks = asks
	u.mu.Unlock()
	if len(asks) == 0 {
		return nil, false, err
	}
	return out[:min(most, len(out))], proven, err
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

// dial uses the address the name had, unless the question is about names, and looks again when that one is silent.
func (u *Uplink) dial(ctx context.Context, address string, byName bool) (net.Conn, error) {
	host, port, _ := net.SplitHostPort(address)
	ips, named := u.addresses(host)
	if byName || !named || len(ips) == 0 {
		return u.Dial(ctx, address)
	}
	first, cancel := context.WithTimeout(ctx, budget/2)
	defer cancel()
	conn, err := u.Dial(first, net.JoinHostPort(ips[0].String(), port))
	if err != nil && ctx.Err() == nil {
		if fresh, lost := u.Lookup(ctx, host); lost == nil && len(fresh) > 0 && !slices.ContainsFunc(fresh, func(a netip.Addr) bool { return slices.Contains(ips, a) }) {
			return u.Dial(ctx, address)
		}
	}
	return conn, err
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
	after := storemetrics.Witnesses{Addresses: map[string][]netip.Addr{}, Dead: u.follow(all)}
	for _, w := range all {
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
	if maps.EqualFunc(before.Addresses, after.Addresses, slices.Equal) && maps.Equal(before.Dead, after.Dead) {
		return
	}
	u.mu.Lock()
	u.known.Addresses = after.Addresses
	u.mu.Unlock()
	if err := u.DB.Metrics.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		return storemetrics.SaveWitnesses(ctx, tx, after, u.Clock.Now().Unix())
	}); err != nil {
		u.complain("the witnesses of the internet connection were not stored", err)
	}
}

// follow keeps the list of addresses that do not answer although the internet does. An address is on it when something
// else outside answered after its silence, it was asked again, and the same happened once more: once can be an outage
// the hub did not notice. It leaves the list with its first answer.
func (u *Uplink) follow(all []Witness) map[string]int64 {
	now, call := u.Timers.Elapsed(), []string{}
	dead := map[string]int64{}
	for _, w := range all {
		ips, _ := u.addresses(w.Host)
		if w.Port == "" || len(ips) == 0 {
			continue
		}
		address, proof := w.address(), u.lastProof(all, false)
		u.mu.Lock()
		since, was := u.known.Dead[address]
		at, answered := u.answered[address]
		ok := w.Answered
		if answered {
			ok = max(ok, u.clockAt(at))
		}
		seen, silent := u.silent[address]
		doubted, twice := u.doubted[address]
		fail := w.Failed
		if silent {
			fail = max(fail, u.clockAt(seen))
		}
		back := u.clockAt(u.backAt)
		pause := redial
		if u.backAt > 0 && now-u.backAt < settling {
			pause = tickEvery / 2
		}
		due := !(silent && now-seen < pause) && !(answered && now-at < pause)
		u.mu.Unlock()
		switch {
		case ok >= fail:
			u.mu.Lock()
			delete(u.doubted, address)
			u.mu.Unlock()
			if silent || was {
				u.mu.Lock()
				delete(u.silent, address)
				u.turned[w.Host] = now
				u.mu.Unlock()
				u.Returned()
			}
		case was:
			dead[address] = since
			if w.Primary && due {
				call = append(call, address)
			}
		case fail < back || proof <= fail:
			if w.Primary && due {
				call = append(call, address)
			}
		case silent && twice && seen > doubted:
			dead[address] = u.Clock.Now().Unix()
		default:
			u.mu.Lock()
			u.doubted[address] = now
			u.mu.Unlock()
			call = append(call, address)
		}
	}
	u.mu.Lock()
	u.known.Dead = dead
	u.mu.Unlock()
	u.call(call)
	return maps.Clone(dead)
}

func (u *Uplink) call(addresses []string) {
	var calls sync.WaitGroup
	for _, address := range addresses {
		calls.Go(func() {
			if u.answer(address, u.Timers.Elapsed(), false) == reached {
				u.mu.Lock()
				u.turned[netguard.HostOf(address)] = u.Timers.Elapsed()
				u.mu.Unlock()
			}
		})
	}
	if calls.Wait(); len(addresses) > 0 && u.ctx.Err() == nil {
		u.Returned()
	}
}

func (u *Uplink) ask(list []witness, after time.Duration, byName bool) finding {
	answers := make(chan finding, len(list))
	over := clock.After(budget)
	next, pending, unasked, fell := 0, 0, false, false
	start := func() {
		w := list[next]
		next, pending = next+1, pending+1
		go func() {
			found := u.answer(w.address, after, byName)
			if found == silent && w.dead {
				found = cannotTell
			}
			answers <- found
		}()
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
			unasked, fell = unasked || found == busy, fell || found == silent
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
	if unasked && !fell {
		return busy
	}
	return silent
}

func (u *Uplink) answer(address string, after time.Duration, byName bool) finding {
	for {
		a := u.attempt(address, after, byName)
		if a == nil {
			return busy
		}
		<-a.done
		switch {
		case !a.ok:
			return silent
		case a.at >= after && a.byName == byName:
			return reached
		}
	}
}

func (u *Uplink) attempt(address string, after time.Duration, byName bool) *attempt {
	now := u.Timers.Elapsed()
	u.mu.Lock()
	defer u.mu.Unlock()
	key := call{address, byName}
	for _, k := range []call{key, {address, false}} {
		if a := u.tried[k]; a != nil && now-a.at < reuse && (k == key && a.at >= after || !a.answered()) {
			return a
		}
	}
	u.dials = slices.DeleteFunc(u.dials, func(at time.Duration) bool { return now-at >= reuse })
	if len(u.dials) >= most {
		return nil
	}
	u.dials = append(u.dials, now)
	a := &attempt{at: now, done: make(chan struct{}), call: key}
	u.tried[key] = a
	go func() {
		defer close(a.done)
		ctx, cancel := context.WithTimeout(u.ctx, budget)
		defer cancel()
		conn, err := u.dial(ctx, address, byName)
		if err == nil {
			at, err := netip.ParseAddrPort(conn.RemoteAddr().String())
			a.ok = err == nil && netguard.Public(at.Addr())
			conn.Close()
		}
		u.mu.Lock()
		defer u.mu.Unlock()
		if a.ok {
			if _, silent := u.silent[address]; silent {
				u.turned[netguard.HostOf(address)] = u.Timers.Elapsed()
				defer u.Returned()
			}
			u.answered[address] = u.Timers.Elapsed()
			delete(u.silent, address)
		} else if a.at >= u.backAt && (!byName || !errors.Is(err, netguard.ErrLookup) && !errors.Is(err, netguard.ErrNoSuchName)) {
			u.silent[address] = u.Timers.Elapsed()
		}
	}()
	return a
}

func (u *Uplink) cut(began time.Duration, byName bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.down {
		u.byName = u.byName && byName
		return
	}
	u.mu.Unlock()
	all, err := u.Witnesses(u.ctx)
	last := u.lastProof(all, false)
	u.mu.Lock()
	if u.down || u.ctx.Err() != nil || began < u.backAt {
		return
	}
	u.down, u.byName, u.cutAt, u.toldAt, u.lead = true, byName, began, u.Timers.Elapsed(), 0
	at := u.Clock.Now().Add(began - u.Timers.Elapsed())
	if alive := at.Sub(time.Unix(last, 0)); err == nil && alive < proofAge {
		u.lead = max(0, alive)
	}
	if u.backAt > 0 {
		u.lead = min(u.lead, max(0, began-u.backAt))
	}
	since := at.Add(-u.lead).Unix()
	u.record("warn", "hub_offline", since, func(o *storemetrics.Outage) string {
		if o.Times == 0 {
			o.Since = since
		}
		o.Cut, o.Back, o.Times, o.Names = since, 0, o.Times+1, byName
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
	quiet := slices.Collect(maps.Keys(u.silent))
	clear(u.silent)
	clear(u.doubted)
	for _, address := range quiet {
		u.doubted[address] = u.backAt
	}
	clear(u.fell)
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
	u.Returned()
	go u.call(quiet)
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
