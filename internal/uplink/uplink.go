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
	lookupWait = 10 * time.Second
	relearn    = time.Hour
	writeWait  = 5 * time.Second
	redial     = 30 * time.Second
	settling   = 2 * time.Minute
	backoff    = 90 * time.Second
	overdue    = 40 * time.Second
	remembered = 24 * time.Hour
	proofAge   = 15 * time.Minute
	most       = 8
	spacing    = 5 * time.Second
	rarely     = 5 * time.Minute
	atOnce     = 16
	few        = 4
)

type Witness struct {
	Host, Port       string
	Primary, Ping    bool
	Answered, Failed int64
}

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

type stamp struct {
	address string
	at      int64
}

type attempt struct {
	at   time.Duration
	done chan struct{}
	ok   bool
}

func (a *attempt) over() bool {
	select {
	case <-a.done:
		return true
	default:
		return false
	}
}

type witness struct {
	Witness
	address            string
	ips                []netip.Addr
	last               int64
	named, dead, proof bool
}

type question struct {
	target []netip.Addr
	after  time.Duration
	old    bool
	beat   bool
}

type look struct {
	asked, since, again time.Duration
	lost                bool
	heard               int64
}

type finding int

const (
	cannotTell finding = iota
	reached
	silent
	unread
	busy
	tooEarly
)

type gap struct{ from, to time.Duration }

type Uplink struct {
	Options
	ctx context.Context

	mu            sync.Mutex
	known         storemetrics.Witnesses
	tried         map[string]*attempt
	naming        *attempt
	settled       *attempt
	paced, proven time.Duration
	dials         []time.Duration
	down          bool
	cutAt, backAt time.Duration
	mute          bool
	muteAt        time.Duration
	nameless      bool
	namedAt       time.Duration
	looked        map[string]look
	turned        map[string]time.Duration
	toldAt, lead  time.Duration
	from          time.Duration
	silent        map[string]time.Duration
	doubted       map[string]time.Duration
	since         map[string]time.Duration
	answered      map[string]time.Duration
	watched       map[string]time.Duration
	asks          map[string]bool
	future        map[stamp]bool
	gaps          []gap
}

func New(ctx context.Context, o Options) (*Uplink, error) {
	if o.Returned == nil {
		o.Returned = func() {}
	}
	u := &Uplink{Options: o, ctx: ctx, tried: map[string]*attempt{}, silent: map[string]time.Duration{}, doubted: map[string]time.Duration{}, since: map[string]time.Duration{}, answered: map[string]time.Duration{}, watched: map[string]time.Duration{}, turned: map[string]time.Duration{}, future: map[stamp]bool{}, looked: map[string]look{}, paced: -spacing}
	return u, o.DB.Metrics.Reader.Do(ctx, func(tx *sqlitex.Tx) error {
		outage, err := storemetrics.ReadOutage(ctx, tx, storemetrics.LineOutage)
		if err != nil {
			return err
		}
		names, err := storemetrics.ReadOutage(ctx, tx, storemetrics.NamesOutage)
		if err != nil {
			return err
		}
		since := func(at int64) time.Duration { return o.Timers.Elapsed() - max(0, o.Clock.Now().Sub(time.Unix(at, 0))) }
		if u.nameless = names.Cut > 0; u.nameless && since(names.Cut) < o.Timers.Elapsed()-remembered {
			now := o.Clock.Now().Unix()
			err = o.DB.Metrics.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
				return storemetrics.SaveOutage(ctx, tx, storemetrics.NamesOutage, storemetrics.Outage{Since: now, Cut: now, Times: 1, Told: names.Told}, now)
			})
			if err != nil {
				return err
			}
		}
		u.mute = u.nameless
		if outage.Cut > 0 {
			u.down, u.cutAt, u.toldAt = true, since(outage.Cut), o.Timers.Elapsed()
			u.from = u.cutAt - time.Duration(outage.Cut-cmp.Or(outage.From, outage.Cut))*time.Second
		}
		u.known, err = storemetrics.ReadWitnesses(ctx, tx)
		return err
	})
}

func (u *Uplink) Run(ctx context.Context) {
	var names sync.WaitGroup
	names.Go(func() { u.every(ctx, u.listen) })
	u.every(ctx, u.tick)
	names.Wait()
}

func (u *Uplink) every(ctx context.Context, work func()) {
	for ctx.Err() == nil {
		work()
		select {
		case <-ctx.Done():
		case <-u.Timers.After(tickEvery):
		}
	}
}

func (u *Uplink) witnesses() ([]witness, error) {
	all, err := u.Witnesses(u.ctx)
	if err != nil {
		u.complain("the witnesses of the internet connection were not read", err)
		return nil, err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	out, now := make([]witness, len(all)), u.Clock.Now().Unix()
	future := map[stamp]bool{}
	u.asks = map[string]bool{}
	for i, w := range all {
		o := witness{Witness: w, address: net.JoinHostPort(w.Host, w.Port)}
		for _, at := range []*int64{&o.Answered, &o.Failed} {
			if s := (stamp{o.address, *at}); *at > now+5 || u.future[s] {
				future[s], *at = true, 0
			}
		}
		o.last = o.Answered
		if ip, err := netip.ParseAddr(w.Host); err == nil {
			o.ips = []netip.Addr{ip}
		} else {
			o.ips, o.named = u.known.Addresses[w.Host], true
		}
		o.dead, o.proof = u.known.Dead[o.address] > 0, public(o.ips)
		if w.Port == "" {
			o.proof = !w.Ping && o.proof && !slices.ContainsFunc(o.ips, u.atHome)
		} else if at, was := u.answered[o.address]; was {
			o.last = max(o.last, u.clockAt(at))
		}
		if w.Primary && w.Port != "" && o.proof {
			u.asks[w.Host] = true
		}
		out[i] = o
	}
	u.future = future
	return out, nil
}

func lastProof(all []witness) (last int64) {
	for _, w := range all {
		if w.proof {
			last = max(last, w.last)
		}
	}
	return last
}

func (u *Uplink) tick() {
	u.mu.Lock()
	down, q := u.down, question{after: u.toldAt, beat: true}
	u.mu.Unlock()
	if !down {
		u.follow()
		u.watch()
		return
	}
	if found := u.judge(q); found == reached || found == cannotTell || u.returned() {
		u.restore()
	}
}

func (u *Uplink) returned() bool {
	all, err := u.witnesses()
	if err != nil || !u.Routed() {
		return false
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	now, told := u.Clock.Now().Unix(), u.clockAt(u.toldAt)
	machines, seen, quiet := 0, []netip.Addr{}, []string{}
	for _, w := range all {
		silent := !w.dead && w.last <= told
		if w.Port == "" {
			silent = w.Ping && w.Answered <= told && w.Answered >= w.Failed || !w.Ping && now-w.Answered > int64(overdue/time.Second) && w.Answered >= u.clockAt(u.from-backoff)
		}
		if !silent || len(w.ips) == 0 || !netguard.Beyond(w.ips[0]) || slices.ContainsFunc(w.ips, u.atHome) {
			continue
		}
		if w.Port != "" {
			quiet = append(quiet, w.address)
		}
		if !slices.ContainsFunc(seen, on(w.ips)) {
			machines++
		}
		seen = append(seen, w.ips...)
	}
	if machines > 1 || u.Timers.Elapsed()-u.toldAt < overdue {
		return false
	}
	if machines == 1 {
		u.mu.Unlock()
		gone, known := u.unnamed(all, 0, true)
		if u.mu.Lock(); gone || !known {
			return false
		}
	}
	u.known.Dead = maps.Clone(u.known.Dead)
	for _, address := range quiet {
		u.known.Dead[address] = now
	}
	u.save(u.known)
	return true
}

func (u *Uplink) watch() {
	all, _ := u.witnesses()
	now := u.Timers.Elapsed()
	for _, w := range all {
		u.mu.Lock()
		back, quiet := u.backAt, now-time.Duration(u.clockAt(now)-w.Answered)*time.Second
		fine, asked := u.watched[w.address]
		_, late := u.silent[w.address]
		late = late || w.Failed > max(w.Answered, u.clockAt(back))
		u.mu.Unlock()
		if w.Port == "" {
			late = !w.Ping && now-quiet > overdue
		}
		if !late || w.dead || len(w.ips) == 0 || !netguard.Beyond(w.ips[0]) || asked && now-fine < vouchFor || back > 0 && now-back < 2*tickEvery {
			continue
		}
		found := cannotTell
		if w.Port != "" || !u.gone(all, quiet) {
			found = u.judge(question{target: w.ips, after: now - 2*tickEvery, beat: true})
		}
		switch found {
		case silent:
			u.cut(now)
			return
		case reached, cannotTell:
			u.mu.Lock()
			u.watched[w.address] = now
			u.mu.Unlock()
		}
	}
}

func (u *Uplink) Unreached(began time.Duration, host string, lookup bool) (excused, doubtful bool) {
	for paced := false; ; paced = true {
		u.mu.Lock()
		over, known := !u.down && began < u.backAt || lookup && began < u.namedAt, lookup && (u.down || u.mute)
		u.mu.Unlock()
		switch {
		case over:
			return true, false
		case u.ctx.Err() != nil, lookup && !u.Outside(host):
			return false, false
		case known:
			return true, false
		}
		if paced {
			break
		}
		u.pace()
	}
	all, _ := u.witnesses()
	var ips []netip.Addr
	old, failing := false, false
	for _, w := range all {
		if w.Host == host {
			ips, old, failing = w.ips, old || w.dead, failing || w.Failed > w.Answered
		}
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		ips = []netip.Addr{ip}
	} else if len(ips) == 0 && !lookup {
		ips, _ = u.resolve(host, time.Second)
	}
	if slices.ContainsFunc(ips, func(a netip.Addr) bool { return !netguard.Beyond(a) }) {
		return false, false
	}
	after, mute := began, false
	if lookup {
		mute, _ = u.unnamed(all, began, false)
	}
	if mute {
		after = u.Timers.Elapsed()
	}
	found := u.judge(question{target: ips, after: after, old: old || len(ips) == 0})
	switch found {
	case silent:
		u.cut(began)
		return true, false
	case tooEarly:
		return true, false
	case reached:
		u.restore()
	}
	if mute {
		u.names(true)
		return true, false
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	unsure := found == busy && (u.down || u.backAt > 0 && u.Timers.Elapsed()-u.backAt < time.Minute)
	return unsure || found != reached && u.down || began < u.backAt, found == reached && (!old && !failing || u.down)
}

func (u *Uplink) pace() {
	u.mu.Lock()
	now := u.Timers.Elapsed()
	if now > u.paced {
		u.paced = max(now, u.paced+spacing)
	}
	wait := u.paced - now
	u.mu.Unlock()
	if wait > 0 {
		select {
		case <-u.ctx.Done():
		case <-u.Timers.After(wait):
		}
	}
}

func (u *Uplink) Silent(address netip.Addr, since time.Duration) (lost time.Duration, down, wait bool) {
	now := u.Timers.Elapsed()
	if !u.Routed() {
		u.cut(now)
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.down && len(u.asks) == 0 && !netguard.Public(address) {
		return 0, false, false
	}
	for _, g := range u.gaps {
		lost += max(0, min(g.to, now)-max(g.from, since))
	}
	if u.down {
		lost += max(0, now-max(u.cutAt, since))
	}
	at, asked := u.watched[net.JoinHostPort(address.String(), "")]
	return lost, u.down, !asked || now-at > 2*vouchFor
}

func (u *Uplink) Online() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return !u.down && !u.mute
}

func (u *Uplink) Reach(target string) (held bool, again time.Duration) {
	host := netguard.HostOf(target)
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.looked[host].lost || u.asks[host] && u.down, u.turned[host]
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

func (u *Uplink) Blind() (failing int) {
	all, _ := u.witnesses()
	for _, w := range all {
		switch {
		case w.Port == "" && !w.Ping || len(w.ips) == 0 || !netguard.Beyond(w.ips[0]):
		case w.last >= w.Failed:
			return 0
		case !w.Primary:
			failing++
		}
	}
	return failing
}

func (u *Uplink) judge(q question) finding {
	if !u.Routed() {
		return silent
	}
	all, err := u.witnesses()
	if err != nil {
		return unread
	}
	for _, w := range all {
		if w.named && slices.ContainsFunc(w.ips, on(q.target)) {
			q.target = slices.Concat(q.target, w.ips)
		}
	}
	u.mu.Lock()
	alone := len(u.asks) == 0
	u.mu.Unlock()
	list, fresh := choose(all, q)
	switch last := lastProof(all); {
	case alone:
		return cannotTell
	case last > u.clockAt(q.after):
		return reached
	case fresh > 1 || fresh == 1 && !q.old:
		return u.ask(list, q.after)
	case fresh == 0 && q.old:
		return cannotTell
	}
	switch gone, known := u.unnamed(all, q.after, q.beat); {
	case !known:
		return tooEarly
	case !gone:
		return cannotTell
	}
	found := u.ask(list, q.after)
	if found == silent && lastProof(all) > u.clockAt(u.Timers.Elapsed()-overdue) {
		return tooEarly
	}
	return found
}

func choose(all []witness, q question) (out []witness, fresh int) {
	var spare []witness
	var taken []netip.Addr
	all = slices.SortedStableFunc(slices.Values(all), func(a, b witness) int { return cmp.Compare(b.last, a.last) })
	seen := map[string]bool{}
	for _, dead := range []bool{false, true} {
		for _, w := range all {
			if w.Port == "" || !w.proof || w.dead != dead {
				continue
			}
			at := net.JoinHostPort(w.ips[0].String(), w.Port)
			if seen[at] {
				continue
			}
			seen[at] = true
			same := slices.ContainsFunc(q.target, on(w.ips))
			w.dead = w.dead || same
			if same || slices.ContainsFunc(taken, on(w.ips)) {
				spare = append(spare, w)
				continue
			}
			out, taken = append(out, w), append(taken, w.ips...)
			if !w.dead {
				fresh++
			}
		}
	}
	out = append(out, spare...)
	return out[:min(most, len(out))], fresh
}

func (u *Uplink) atHome(a netip.Addr) bool { return u.Home != nil && u.Home(a) }
func (u *Uplink) clockAt(d time.Duration) int64 {
	return u.Clock.Now().Add(d - u.Timers.Elapsed()).Unix()
}

func (u *Uplink) gone(all []witness, since time.Duration) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	until := u.Timers.Elapsed() - time.Duration(u.Clock.Now().Unix()-lastProof(all))*time.Second
	for _, g := range u.gaps {
		if g.from < until {
			since = max(since, g.to)
		}
	}
	return until-since > backoff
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

func on(ips []netip.Addr) func(netip.Addr) bool {
	return func(b netip.Addr) bool {
		return slices.ContainsFunc(ips, func(a netip.Addr) bool { return sameMachine(a, b) })
	}
}

func (u *Uplink) dial(ctx context.Context, address string) (net.Conn, error) {
	host, port, _ := net.SplitHostPort(address)
	u.mu.Lock()
	ips := u.known.Addresses[host]
	u.mu.Unlock()
	if len(ips) == 0 {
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

func (u *Uplink) save(known storemetrics.Witnesses) {
	ctx, cancel := context.WithTimeout(u.ctx, writeWait)
	defer cancel()
	if err := u.DB.Metrics.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		return storemetrics.SaveWitnesses(ctx, tx, known, u.Clock.Now().Unix())
	}); err != nil {
		u.complain("the witnesses of the internet connection were not stored", err)
	}
}

func (u *Uplink) follow() {
	all, err := u.witnesses()
	if err != nil {
		return
	}
	u.mu.Lock()
	now, back, pause := u.Timers.Elapsed(), u.clockAt(u.backAt), redial
	if u.backAt > 0 && now-u.backAt < settling {
		pause = tickEvery / 2
	}
	woken, call, doubt := false, []string{}, []string{}
	dead, proof := map[string]int64{}, lastProof(all)
	for _, w := range all {
		if w.Port == "" || len(w.ips) == 0 {
			continue
		}
		seen, silent := u.silent[w.address]
		doubted, twice := u.doubted[w.address]
		at, answered := u.answered[w.address]
		fail := w.Failed
		if silent {
			fail = max(fail, u.clockAt(seen))
		}
		since, open := u.since[w.address]
		if !open && fail >= back {
			since, open = now-time.Duration(u.clockAt(now)-fail)*time.Second, true
			u.since[w.address] = since
		}
		due := w.Primary && w.proof && !(silent && now-seen < pause) && !(answered && now-at < pause)
		switch {
		case w.last >= fail:
			delete(u.doubted, w.address)
			delete(u.since, w.address)
			due = due && u.looked[w.Host].lost
			if silent || w.dead {
				delete(u.silent, w.address)
				u.turned[w.Host], woken = now, true
			}
		case w.dead:
			dead[w.address] = u.known.Dead[w.address]
		case !open || proof <= u.clockAt(since):
		case silent && twice && seen > doubted:
			dead[w.address], due = u.Clock.Now().Unix(), false
		case w.proof && !slices.Contains(doubt, w.address):
			doubt, due = append(doubt, w.address), false
		}
		if due {
			call = append(call, w.address)
		}
	}
	slices.SortStableFunc(doubt, func(a, b string) int { return cmp.Compare(u.since[a], u.since[b]) })
	for _, address := range doubt[:min(few, len(doubt))] {
		u.doubted[address], call = now, append(call, address)
		delete(u.since, address)
	}
	changed := !maps.Equal(u.known.Dead, dead)
	u.known.Dead = dead
	known := u.known
	u.mu.Unlock()
	if changed {
		u.save(known)
	}
	if woken {
		u.Returned()
	}
	u.call(call)
}

func (u *Uplink) call(addresses []string) {
	var calls sync.WaitGroup
	for _, address := range addresses {
		calls.Go(func() {
			if u.answer(address, u.Timers.Elapsed()) == reached {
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

func (u *Uplink) ask(list []witness, after time.Duration) finding {
	return inTurn(list, budget, func(w witness) finding {
		found := u.answer(w.address, after)
		if found == silent && w.dead {
			return cannotTell
		}
		return found
	})
}

func inTurn[T any](list []T, limit time.Duration, try func(T) finding) finding {
	answers := make(chan finding, len(list))
	start := func(one T) { answers <- try(one) }
	slow, over := clock.After(hedge), clock.After(limit)
	seen := map[finding]bool{}
	go start(list[0])
	for pending, rest := 1, list[1:]; pending > 0; {
		select {
		case found := <-answers:
			if found == reached {
				return reached
			}
			seen[found] = true
			pending--
		case <-slow:
		case <-over:
			return silent
		}
		for _, one := range rest {
			go start(one)
		}
		pending, rest = pending+len(rest), nil
	}
	if seen[busy] && !seen[silent] {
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
		u.mu.Lock()
		dead := a.at < u.proven
		u.mu.Unlock()
		switch {
		case !a.ok && dead:
			return busy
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
	if a := u.tried[address]; a != nil && now-a.at < reuse && (a.at >= after || !(a.over() && a.ok)) {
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
		conn, err := u.dial(ctx, address)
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
			u.answered[address], u.proven = u.Timers.Elapsed(), max(u.proven, a.at)
			delete(u.silent, address)
		} else if a.at >= u.backAt {
			u.silent[address] = u.Timers.Elapsed()
		}
	}()
	return a
}

func (u *Uplink) cut(began time.Duration) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.down {
		return
	}
	u.mu.Unlock()
	all, err := u.witnesses()
	last := lastProof(all)
	u.mu.Lock()
	if u.down || u.ctx.Err() != nil || began < u.backAt {
		return
	}
	u.down, u.cutAt, u.toldAt, u.lead = true, began, u.Timers.Elapsed(), 0
	at := u.Clock.Now().Add(began - u.Timers.Elapsed())
	if alive := at.Sub(time.Unix(last, 0)); err == nil && alive < proofAge {
		u.lead = max(0, alive)
	}
	if u.backAt > 0 {
		u.lead = min(u.lead, max(0, began-u.backAt))
	}
	if u.backAt == 0 || began-u.lead-u.backAt >= backoff {
		u.from = began - u.lead
	}
	since := at.Add(-u.lead).Unix()
	u.record(storemetrics.LineOutage, true, func(o *storemetrics.Outage) string {
		begin(o, since)
		o.From = u.clockAt(u.from)
		return "The hub lost its internet connection"
	})
}

func (u *Uplink) restore() {
	u.mu.Lock()
	defer u.mu.Unlock()
	if !u.down {
		return
	}
	u.down = false
	u.backAt = u.Timers.Elapsed()
	clear(u.tried)
	clear(u.since)
	quiet := slices.Collect(maps.Keys(u.silent))
	clear(u.silent)
	u.askAgain()
	u.gaps = append(slices.DeleteFunc(u.gaps, func(g gap) bool { return u.backAt-g.to > remembered }), gap{u.cutAt, u.backAt})
	lasted, back := max(0, u.backAt-u.cutAt+u.lead).Truncate(time.Second), u.Clock.Now()
	u.record(storemetrics.LineOutage, false, func(o *storemetrics.Outage) string {
		end(o, back, lasted)
		return "The hub is back online after " + clock.Short(lasted)
	})
	u.Returned()
	go u.call(quiet)
}

func begin(o *storemetrics.Outage, since int64) {
	if o.Times == 0 {
		o.Since = since
	}
	o.Cut, o.Back, o.Times = since, 0, o.Times+1
}

func end(o *storemetrics.Outage, back time.Time, lasted time.Duration) {
	seconds := int64(lasted / time.Second)
	if o.Times == 1 {
		o.Since = back.Unix() - seconds
	}
	o.Cut, o.Back, o.Seconds = 0, back.Unix(), o.Seconds+seconds
}

func (u *Uplink) ring(hosts []string) (found map[string][]netip.Addr, lost map[string]bool) {
	var asked sync.WaitGroup
	var mu sync.Mutex
	found, lost = map[string][]netip.Addr{}, map[string]bool{}
	for _, host := range hosts {
		asked.Go(func() {
			ips, err := u.resolve(host, lookupWait)
			slices.SortFunc(ips, netip.Addr.Compare)
			mu.Lock()
			defer mu.Unlock()
			if found[host] = ips; errors.Is(err, netguard.ErrLookup) {
				lost[host] = true
			}
		})
	}
	asked.Wait()
	return found, lost
}

func (u *Uplink) unnamed(all []witness, since time.Duration, beat bool) (gone, known bool) {
	u.mu.Lock()
	now, domains, hosts := u.Timers.Elapsed(), map[string]bool{}, []string{}
	all = slices.SortedStableFunc(slices.Values(all), func(a, b witness) int { return cmp.Compare(b.last, a.last) })
	for _, w := range all {
		l, at := u.looked[w.Host], domain(w.Host)
		if w.named && w.proof && !domains[at] && !(l.lost && now-l.since > proofAge) {
			domains[at], hosts = true, append(hosts, w.Host)
		}
	}
	a := u.naming
	if beat {
		since = now - 3*tickEvery
		if u.settled != nil && u.settled.at >= since {
			a = u.settled
		}
	}
	switch {
	case u.mute || len(hosts) < 2:
		defer u.mu.Unlock()
		return u.mute, true
	case a == nil || a.at < since && a.over():
		a = &attempt{at: now, done: make(chan struct{})}
		u.naming = a
		go u.lookFor(a, hosts[:min(atOnce, len(hosts))])
	}
	u.mu.Unlock()
	if beat && !a.over() {
		return false, false
	}
	<-a.done
	u.mu.Lock()
	defer u.mu.Unlock()
	return !a.ok && a.at >= u.namedAt, true
}

func (u *Uplink) lookFor(a *attempt, hosts []string) {
	defer close(a.done)
	a.ok = inTurn(hosts, 2*lookupWait, func(host string) finding {
		if _, err := u.resolve(host, lookupWait); errors.Is(err, netguard.ErrLookup) {
			return silent
		}
		return reached
	}) == reached
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.settled = a; !a.ok && a.at >= u.namedAt {
		u.mute, u.muteAt = true, a.at
	}
}

func (u *Uplink) askAgain() {
	for host, l := range u.looked {
		if l.lost {
			l.asked, l.again = 0, u.Timers.Elapsed()
			u.looked[host] = l
		}
	}
}

func (u *Uplink) due(all []witness, now time.Duration) map[string]bool {
	all = slices.SortedStableFunc(slices.Values(all), func(a, b witness) int {
		return cmp.Compare(u.looked[a.Host].asked, u.looked[b.Host].asked)
	})
	ask, domains := map[string]bool{}, map[string]bool{}
	for _, w := range all {
		l, at, wait := u.looked[w.Host], domain(w.Host), relearn
		witnesses := w.Primary || w.proof
		switch {
		case !w.named:
			continue
		case u.mute && w.proof && !domains[at] && len(domains) < few:
			domains[at], wait = true, 0
		case u.mute && (w.proof || w.ips == nil):
			continue
		case len(ask) >= atOnce-few:
			continue
		case l.lost && witnesses, w.ips == nil:
			wait = min(rarely, l.asked-l.again)
		case witnesses && w.Failed > max(w.Answered, l.heard):
			wait = 0
		case u.down || u.mute:
			continue
		}
		if now-l.asked >= wait {
			ask[w.Host] = w.proof
		}
	}
	return ask
}

func (u *Uplink) listen() {
	all, err := u.witnesses()
	if err != nil {
		return
	}
	u.mu.Lock()
	began, mute := u.Timers.Elapsed(), u.mute
	maps.DeleteFunc(u.looked, func(host string, _ look) bool {
		return !slices.ContainsFunc(all, func(w witness) bool { return w.Host == host })
	})
	ask := u.due(all, began)
	u.mu.Unlock()
	found, lost := u.ring(slices.Collect(maps.Keys(ask)))
	u.mu.Lock()
	now, back, unheard, heard := u.Timers.Elapsed(), false, false, false
	for host, outside := range ask {
		l := u.looked[host]
		if l.lost && !lost[host] {
			u.turned[host], back = now, true
		}
		if l.asked, l.lost = now, lost[host]; !l.lost {
			l.heard = u.Clock.Now().Unix()
		}
		if len(found[host]) > 0 {
			l.since = 0
		} else if l.since == 0 {
			l.since, l.again = now, now
		}
		u.looked[host] = l
		unheard, heard = unheard || outside && l.lost, heard || outside && !l.lost
	}
	if back {
		u.askAgain()
		defer u.Returned()
	}
	if u.mute && unheard && !heard {
		u.muteAt = began
	}
	known, turned := u.down || u.nameless, u.mute && !mute
	u.mu.Unlock()
	switch {
	case turned:
	case heard || !unheard:
		u.names(false)
	default:
		if gone, _ := u.unnamed(all, began, false); gone && !known {
			switch u.judge(question{after: now, old: true}) {
			case silent:
				u.cut(now)
			case reached, cannotTell:
				u.names(true)
			}
		}
	}
	u.learn(all, ask, found)
}

func (u *Uplink) learn(all []witness, asked map[string]bool, found map[string][]netip.Addr) {
	u.mu.Lock()
	defer u.mu.Unlock()
	after := map[string][]netip.Addr{}
	for _, w := range all {
		_, tried := asked[w.Host]
		switch ips := found[w.Host]; {
		case !w.named:
		case len(ips) > 0:
			after[w.Host] = ips
		case w.ips != nil:
			after[w.Host] = w.ips
		case tried && !w.Primary && !u.down && !u.mute:
			after[w.Host] = []netip.Addr{}
		}
	}
	if !maps.EqualFunc(u.known.Addresses, after, slices.Equal) {
		u.known.Addresses = after
		u.save(u.known)
	}
}

func (u *Uplink) names(gone bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if !gone && u.mute {
		u.mute, u.namedAt = false, u.Timers.Elapsed()
	}
	if u.nameless == gone || gone && (!u.mute || u.muteAt < u.backAt) || u.ctx.Err() != nil {
		return
	}
	u.nameless = gone
	now := u.Clock.Now()
	u.record(storemetrics.NamesOutage, gone, func(o *storemetrics.Outage) string {
		if gone {
			begin(o, now.Unix())
			return "The hub cannot look up names"
		}
		lasted := max(0, now.Sub(time.Unix(o.Cut, 0))).Truncate(time.Second)
		end(o, now, lasted)
		return "The hub can look up names again after " + clock.Short(lasted)
	})
}

func (u *Uplink) record(key string, gone bool, change func(*storemetrics.Outage) (line string)) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(u.ctx), writeWait)
	defer cancel()
	kind, level := "hub_online", "ok"
	if gone {
		kind, level = "hub_offline", "warn"
	}
	err := u.DB.Metrics.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		outage, err := storemetrics.ReadOutage(ctx, tx, key)
		if err != nil {
			return err
		}
		line := change(&outage)
		if err := storemetrics.SaveOutage(ctx, tx, key, outage, u.Clock.Now().Unix()); err != nil {
			return err
		}
		return storemetrics.HubEvent(ctx, tx, kind, level, line, max(outage.Cut, outage.Back))
	})
	if err != nil {
		u.complain("the state of the internet connection was not stored", err)
	}
	u.Log.Info("internet connection of the hub", "event", kind, "about", key)
	u.Publish("hub.status_changed", struct{}{})
}

func (u *Uplink) complain(what string, err error) {
	if u.ctx.Err() == nil {
		u.Log.Warn(what, "error", err)
	}
}
