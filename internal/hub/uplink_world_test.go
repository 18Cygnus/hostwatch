package hub

import (
	"cmp"
	"fmt"
	"maps"
	"math/rand/v2"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/18cygnus/hostwatch/internal/netguard"
)

type target struct {
	name, machine string
	host, ping    bool
	named         bool
	key           string
	died          time.Duration
}

type world struct {
	cfg
	seed     uint64
	fails    int
	offline  time.Duration
	targets  []*target
	primary  []*target
	cuts     []span
	router   bool
	late     time.Duration
	lateness string
	restart  time.Duration
	off      time.Duration
	away     []span
	dns      []blackout
	how      dns
	missed   bool
	single   bool
	crowd    int
	end      time.Duration
	warm     time.Duration
}

type span struct{ from, to time.Duration }

type blackout struct {
	span
	domain string
	home   bool
}

type told struct {
	at    time.Duration
	title string
	ids   []string
	more  bool
}

type incident struct {
	id, name         string
	opened, resolved time.Duration
}

type outcomeOf struct {
	incidents []incident
	told      map[string][]told
	history   []string
	dials     []time.Duration
	asked     []time.Duration
}

var machines = map[string][]string{
	"a": {"198.51.100.30", "2a01:4f8:1:30::1"}, "b": {"198.51.100.50", "2a01:4f8:2:50::1"}, "tail": {"100.64.0.7"},
	"beat": {"198.51.100.21"}, "ntfy": {"198.51.100.20"}, "push": {"198.51.100.22"}, "site0": {"198.51.100.10"}, "site1": {"198.51.100.11"},
	"forty": {"198.51.100.40"}, "one": {"198.51.100.41"}, "two": {"198.51.100.42"}, "nas": {"10.9.1.9"}, "den": {tailscaleAtHome},
}

func pick[T any](r *rand.Rand, of ...T) T { return of[r.IntN(len(of))] }

func between(r *rand.Rand, low, high time.Duration) time.Duration {
	return low + time.Duration(r.Int64N(int64(high-low)))
}

func newWorld(seed uint64) *world {
	r := rand.New(rand.NewPCG(seed, 110))
	w := &world{seed: seed, router: r.IntN(2) == 0, fails: pick(r, 1, 2, 2), offline: time.Duration(pick(r, 180, 180, 180, 600)) * time.Second}
	w.interval, w.retries = pick(r, 30, 60, 60, 300), r.IntN(3)
	w.warm = time.Duration(max(120, w.interval+50)) * time.Second
	primary := func(name, machine, url, key string, named bool) {
		w.primary = append(w.primary, &target{name: name, machine: machine, key: key, named: named})
		if name == "heartbeat" {
			w.heartbeat = url
		} else {
			w.channels = append(w.channels, url)
		}
	}
	switch r.IntN(8) {
	case 0:
	case 1, 2:
		primary("heartbeat", "beat", "http://beat.example.com/ping/TESTTESTTEST", "beat.example.com", true)
	case 3:
		primary("channel", "ntfy", pick(r, "http://ntfy.example.com", "http://198.51.100.20"), "", true)
	case 4:
		primary("heartbeat", "beat", "http://beat.example.com/ping/TESTTESTTEST", "beat.example.com", true)
		primary("channel", "ntfy", "http://ntfy.example.com", "", true)
	case 5:
		primary("heartbeat", "beat", "http://beat.example.com/ping/TESTTESTTEST", "beat.example.com", true)
		primary("channel", "ntfy", "http://ntfy.example.com", "", true)
		primary("channel", "push", "http://push.example.org", "", true)
	case 6:
		primary("heartbeat", "a", "http://alias.example.net/ping/TESTTESTTEST", "alias.example.net", true)
		primary("channel", "a", "http://app8.example.net", "", true)
	case 7:
		primary("heartbeat", "beat", "http://beat.example.com/ping/TESTTESTTEST", "beat.example.com", true)
		primary("channel", "a", "http://app8.example.net", "", true)
	}
	for i, p := range w.primary {
		if p.name == "channel" {
			at := w.channels[len(w.channels)-1]
			if i+1 < len(w.primary) {
				at = w.channels[0]
			}
			p.key = netguard.HostOf(at)
			_, err := netip.ParseAddr(p.key)
			p.named = err != nil
		}
	}
	w.channels = append(w.channels, "http://ntfy.lan")
	host := func(machine string, v int) {
		ip := machines[machine][min(v, len(machines[machine])-1)]
		w.agents = append(w.agents, agent{name: "agent-" + machine, ip: ip, queued: true})
		w.targets = append(w.targets, &target{name: "agent-" + machine, machine: machine, host: true, key: "agent-" + machine})
	}
	checked := func(machine, address string) {
		key := netguard.HostOf(strings.TrimPrefix(address, "ping "))
		_, err := netip.ParseAddr(key)
		w.checks = append(w.checks, address)
		w.targets = append(w.targets, &target{name: strings.TrimPrefix(address, "ping "), machine: machine, key: key, named: err != nil, ping: strings.HasPrefix(address, "ping ")})
	}
	serversOnly := r.IntN(10) < 3
	for _, m := range []string{"a", "b", "tail"} {
		if r.IntN(2) == 0 || serversOnly && m == "a" {
			host(m, r.IntN(4)/3)
		}
	}
	if r.IntN(3) == 0 {
		host("nas", 0)
	}
	if !serversOnly {
		all := []func(){
			func() { checked("a", "http://app0.example.net/") }, func() { checked("a", "http://app1.example.net/") }, func() { checked("a", "198.51.100.30:22") },
			func() { checked("site0", "http://site0.example.net/") }, func() { checked("site1", "http://site1.example.net/") },
			func() { checked("forty", "http://198.51.100.40/") }, func() { checked("one", "198.51.100.41:80") }, func() { checked("two", "ping 198.51.100.42") },
			func() { checked("nas", "http://nas.lan/") }, func() { checked("nas", "ping 10.9.1.9") }, func() { checked("nas", "10.9.1.9:9000") },
		}
		r.Shuffle(len(all), func(i, j int) { all[i], all[j] = all[j], all[i] })
		for _, add := range all[:1+r.IntN(6)] {
			add()
		}
	}
	at := w.warm + between(r, 0, 3*time.Minute)
	switch r.IntN(8) {
	case 0:
	case 1:
		for range 4 + r.IntN(9) {
			d := between(r, 5*time.Second, 90*time.Second)
			w.cuts = append(w.cuts, span{at, at + d})
			at += d + between(r, 3*time.Second, 90*time.Second)
		}
	default:
		for range 1 + r.IntN(3) {
			d := pick(r, between(r, 5*time.Second, time.Minute), between(r, time.Minute, 5*time.Minute), between(r, 5*time.Minute, 16*time.Minute))
			w.cuts = append(w.cuts, span{at, at + d})
			at += d + pick(r, between(r, 2*time.Second, 50*time.Second), between(r, time.Minute, 4*time.Minute))
		}
	}
	last := at
	kill := func(t *target, at time.Duration) {
		if t.died == 0 || at < t.died {
			t.died = at
		}
	}
	everyone := slices.Concat(w.targets, w.primary)
	machineDies := func(m string, at time.Duration) {
		for _, t := range everyone {
			if t.machine == m {
				kill(t, at)
			}
		}
	}
	if len(w.primary) > 0 && r.IntN(4) == 0 {
		machineDies(pick(r, w.primary...).machine, between(r, w.warm, w.warm+3*time.Minute))
	}
	for range r.IntN(3) {
		t, when := pick(r, w.targets...), between(r, w.warm, last+2*time.Minute)
		if _, err := netip.ParseAddr(t.key); r.IntN(3) > 0 || err == nil {
			machineDies(t.machine, when)
		} else {
			kill(t, when)
		}
	}
	if len(w.cuts) > 0 && r.IntN(3) == 0 {
		for _, p := range w.primary {
			if p.name == "channel" && p.machine != "a" {
				w.late, w.lateness = between(r, time.Second, 170*time.Second), p.key
			}
		}
	}
	if r.IntN(5) == 0 {
		w.restart = between(r, w.warm, last)
	}
	w.atHome(rand.New(rand.NewPCG(seed, 432)), host, checked)
	w.jitter = func() func(time.Duration) time.Duration {
		var mu sync.Mutex
		j := rand.New(rand.NewPCG(seed, 9))
		return func(d time.Duration) time.Duration {
			mu.Lock()
			defer mu.Unlock()
			return time.Duration(j.Int64N(int64(d)))
		}
	}()
	w.end = last + 5*time.Minute
	for _, t := range w.targets {
		if t.died > 0 {
			w.end = max(w.end, w.bound(t)+3*time.Minute)
		}
	}
	return w
}

func (w *world) atHome(r *rand.Rand, host func(string, int), checked func(string, string)) {
	if len(w.cuts) == 0 || r.IntN(2) == 0 {
		return
	}
	near := func() time.Duration {
		c := pick(r, w.cuts...)
		return max(w.warm, between(r, c.from-time.Minute, c.to))
	}
	host("den", 0)
	if r.IntN(3) == 0 {
		checked("den", "ping "+tailscaleAtHome)
	}
	if r.IntN(3) > 0 {
		at := near()
		w.away = append(w.away, span{at, at + between(r, 20*time.Second, 110*time.Second)})
	}
	if r.IntN(2) == 0 {
		w.restart, w.off = near(), pick(r, 0, between(r, 5*time.Second, 3*time.Minute))
	}
}

func blackouts(r *rand.Rand, warm time.Duration, cuts []span) (out []blackout, last time.Duration) {
	lasts := func() time.Duration {
		return pick(r, between(r, 2*time.Minute, 10*time.Minute), between(r, 2*time.Minute, 10*time.Minute), between(r, 10*time.Minute, time.Hour), between(r, time.Hour, 6*time.Hour))
	}
	at := warm
	for range 1 + r.IntN(2) {
		at += between(r, 0, 4*time.Minute)
		b := blackout{span: span{at, at + lasts()}, domain: pick(r, "", "", ".example.com", ".example.net")}
		if len(cuts) > 0 && r.IntN(2) == 0 {
			c := pick(r, cuts...)
			b.from = max(warm, c.from+pick(r, 0, between(r, -2*time.Minute, 2*time.Minute)))
			b.to = max(b.from+10*time.Second, c.to+pick(r, between(r, -5*time.Minute, 0), between(r, 0, time.Minute), lasts()))
		}
		out, at = append(out, b), max(at, b.to)
	}
	return out, at
}

func (w *world) withoutNames(crowded bool) *world {
	if len(w.primary) == 0 {
		return w
	}
	r := rand.New(rand.NewPCG(w.seed, 152))
	last := time.Duration(0)
	w.how = someDNS(r)
	if w.single = r.IntN(6) == 0; w.single {
		w.oneServerOutside()
	}
	first := w.warm
	if w.missed = r.IntN(4) == 0; w.missed {
		first += 17 * time.Minute
	}
	w.dns, last = blackouts(r, first, w.cuts)
	if many := rand.New(rand.NewPCG(w.seed, 200)); many.IntN(10) == 0 || crowded {
		last = w.manyChecks(many)
	}
	w.how.takeHome(w.dns)
	w.end = max(w.end, last+5*time.Minute)
	if w.crowd > 0 {
		w.end = last + 5*time.Minute
	}
	if t, b := pick(r, w.targets...), pick(r, w.dns...); t.machine != "den" && r.IntN(3) > 0 {
		at := between(r, b.from, b.to)
		for _, o := range slices.Concat(w.targets, w.primary) {
			if o.machine == t.machine && (o.died == 0 || o.died > at) {
				o.died = at
			}
		}
	}
	for _, t := range w.targets {
		if t.died > 0 {
			w.end = max(w.end, w.bound(t)+3*time.Minute)
		}
	}
	return w
}

func (w *world) manyChecks(r *rand.Rand) (last time.Duration) {
	w.crowd = 20 + r.IntN(181)
	names, domains := "m%d.c%d.example", pick(r, 4, 20)
	if w.single {
		names = "a%d.c%d.example"
	}
	fate := between(r, w.warm, w.warm+10*time.Minute)
	for i := range w.crowd {
		key := fmt.Sprintf(names, i, i%domains)
		t := &target{name: "http://" + key + "/", machine: key, key: key, named: true}
		if w.single {
			t.machine = "a"
		} else if r.IntN(50) == 0 {
			t.died = fate + between(r, 0, 5*time.Minute)
		}
		w.checks, w.targets = append(w.checks, t.name), append(w.targets, t)
	}
	w.dns = slices.DeleteFunc(w.dns, func(b blackout) bool { return b.from > w.warm+30*time.Minute })
	for i := range w.dns {
		w.dns[i].to = min(w.dns[i].to, w.dns[i].from+20*time.Minute)
		last = max(last, w.dns[i].to)
	}
	if r.IntN(2) == 0 {
		from := between(r, w.warm, w.warm+5*time.Minute)
		w.dns = append(w.dns, blackout{span: span{from, from + between(r, 2*time.Minute, 25*time.Minute)}, domain: ".c0.example"})
		last = max(last, w.dns[len(w.dns)-1].to)
	}
	for _, c := range w.cuts {
		last = max(last, c.to)
	}
	if len(w.cuts) > 0 && r.IntN(2) == 0 {
		c := pick(r, w.cuts...)
		w.restart, w.off = between(r, c.from, c.to), pick(r, 0, between(r, 5*time.Second, time.Minute))
	}
	return max(last, w.restart+w.off)
}

func crowdAddress(host string) (ip netip.Addr, ok bool) {
	var i, domain int
	if n, _ := fmt.Sscanf(host, "a%d.c%d.example", &i, &domain); n == 2 && strings.HasSuffix(host, ".example") {
		return netip.MustParseAddr(machines["a"][0]), true
	}
	n, _ := fmt.Sscanf(host, "m%d.c%d.example", &i, &domain)
	return netip.AddrFrom4([4]byte{198, 51, 101, byte(i + 1)}), n == 2 && strings.HasSuffix(host, ".example")
}

func someDNS(r *rand.Rand) dns {
	return dns{quick: r.IntN(2) == 0, home: r.IntN(4) == 0, slow: pick(r, 0, 0, 0, 4*time.Second, 5050*time.Millisecond, 8*time.Second)}
}

func (d dns) takeHome(out []blackout) {
	for i := range out {
		out[i].home = d.home && out[i].domain == ""
	}
}

func (w *world) oneServerOutside() {
	outside := func(machine string) bool { return machine != "a" && machine != "nas" }
	w.heartbeat, w.channels, w.lateness, w.late = "", []string{"http://vps.example.com", "http://ntfy.lan"}, "", 0
	w.primary = []*target{{name: "channel", machine: "a", key: "vps.example.com", named: true}}
	w.targets = slices.DeleteFunc(w.targets, func(t *target) bool { return outside(t.machine) })
	w.checks = slices.DeleteFunc(w.checks, func(c string) bool {
		return !slices.ContainsFunc(w.targets, func(t *target) bool { return !t.host && t.name == strings.TrimPrefix(c, "ping ") })
	})
	w.agents = slices.DeleteFunc(w.agents, func(a agent) bool {
		return !slices.ContainsFunc(w.targets, func(t *target) bool { return t.name == a.name })
	})
	if !slices.ContainsFunc(w.targets, func(t *target) bool { return t.key == "app0.example.net" }) {
		w.checks = append(w.checks, "http://app0.example.net/")
		w.targets = append(w.targets, &target{name: "http://app0.example.net/", machine: "a", key: "app0.example.net", named: true})
	}
	if !slices.ContainsFunc(w.targets, func(t *target) bool { return t.name == "agent-a" }) {
		w.agents = append(w.agents, agent{name: "agent-a", ip: machines["a"][0], queued: true})
		w.targets = append(w.targets, &target{name: "agent-a", machine: "a", host: true, key: "agent-a"})
	}
	w.away = nil
	for i, a := range w.agents {
		if a.name == "agent-a" {
			w.agents[i].ip = machines["a"][0]
		}
	}
	for _, t := range w.targets {
		if t.machine == "a" {
			t.died = 0
		}
	}
}

func muted(dns []blackout, key string, at time.Duration) bool {
	_, err := netip.ParseAddr(key)
	return err != nil && slices.ContainsFunc(dns, func(b blackout) bool {
		return b.from <= at && at < b.to && strings.HasSuffix(key, b.domain) && (b.home || !strings.HasSuffix(key, ".lan"))
	})
}

func stillWaits(dns []blackout, host string, at time.Duration, oneDomain bool) bool {
	return slices.ContainsFunc(dns, func(b blackout) bool {
		return (b.domain != "" || oneDomain) && muted(dns, host, b.from) && strings.HasSuffix(host, b.domain) && at >= b.to && at < b.to+min(5*time.Minute, b.to-b.from)+20*time.Second
	})
}

func union(cuts []span, dns []blackout, key string) []span {
	all := slices.Clone(cuts)
	for _, b := range dns {
		if muted(dns, key, b.from) && strings.HasSuffix(key, b.domain) {
			all = append(all, b.span)
		}
	}
	slices.SortFunc(all, func(a, b span) int { return cmp.Compare(a.from, b.from) })
	out := all[:0]
	for _, c := range all {
		if n := len(out); n > 0 && c.from <= out[n-1].to {
			out[n-1].to = max(out[n-1].to, c.to)
		} else {
			out = append(out, c)
		}
	}
	return out
}

func overlap(spans []span, from, to time.Duration) (d time.Duration) {
	for _, c := range spans {
		d += max(0, min(c.to, to)-max(c.from, from))
	}
	return d
}

func (w *world) downDuring(from, to time.Duration) time.Duration { return overlap(w.cuts, from, to) }

func (w *world) usually(t *target) time.Duration {
	if t.host {
		return w.offline + 45*time.Second
	}
	attempts := time.Duration(w.retries+2)*10*time.Second + time.Duration(w.retries+1)*2*time.Second
	queue := time.Duration(w.crowd) * attempts / 64
	if w.crowd > 0 {
		queue += 5 * time.Second
	}
	return time.Duration(w.fails*w.interval)*time.Second + attempts + 20*time.Second + queue
}

func (w *world) bound(t *target) time.Duration {
	from, limit := t.died, w.usually(t)
	if w.restart > 0 && w.restart+w.off > t.died {
		from = w.restart + w.off
	}
	if w.restart > 0 && w.restart+w.off+4*time.Minute > t.died {
		limit += time.Duration(w.interval)*time.Second + 90*time.Second
	}
	limit += w.confusion(t)
	out := w.cuts
	switch {
	case w.single && t.machine == "a":
		out = union(w.cuts, slices.DeleteFunc(slices.Clone(w.dns), func(b blackout) bool { return b.domain != "" && !strings.HasSuffix(t.key, b.domain) }), "any.example.net")
	case !t.host:
		out = union(w.cuts, w.dns, t.key)
	}
	to := from + limit
	for range 500 {
		drops := len(slices.DeleteFunc(slices.Clone(out), func(c span) bool { return c.to <= from-90*time.Second || c.from >= to }))
		grace := time.Duration(max(0, drops-1)) * 20 * time.Second
		if drops > 0 {
			grace += 2 * time.Minute
		}
		to = from + limit + grace + overlap(out, from, to) + w.late
	}
	return to
}

func (w *world) hitTwice(at time.Duration) bool {
	drops := len(slices.DeleteFunc(slices.Clone(w.cuts), func(c span) bool { return c.to <= at-time.Duration(30+12*w.retries)*time.Second || c.from >= at }))
	return w.fails == 1 && drops >= 2
}

func (w *world) noTimeToConnect(at time.Duration) bool {
	online := time.Duration(0)
	for _, c := range slices.Backward(w.cuts) {
		if c.from < at {
			up := max(0, at-c.to)
			if up > 75*time.Second {
				break
			}
			online, at = online+up, c.from
		}
	}
	return online >= w.offline+100*time.Second
}

func (w *world) confusion(t *target) (d time.Duration) {
	together, nobodyToAsk := false, len(w.cuts) > 0
	for _, o := range slices.Concat(w.targets, w.primary) {
		switch {
		case o.machine == "nas" || o.machine == "den" || o.machine == t.machine:
		case o.died > 0:
			together = together || (t.died-o.died).Abs() < 3*time.Minute
		case !o.ping && !o.host:
			nobodyToAsk = false
		}
	}
	if together {
		d += 2*time.Minute + 20*time.Second
	}
	if nobodyToAsk {
		d += time.Duration(max(60, w.interval)) * time.Second
	}
	return d
}

func (w *world) independent(p, t *target) bool {
	return p.machine != t.machine && !(t.named && (!p.named || domainOf(p.key) == domainOf(t.key)))
}

func (w *world) guarded(t *target, at time.Duration) bool {
	start := time.Duration(0)
	for _, c := range w.cuts {
		if c.from <= at {
			start = c.from
		}
	}
	if w.single {
		short := slices.ContainsFunc(w.cuts, func(c span) bool { return c.from == start && c.to-c.from < 45*time.Second })
		oneDomain := slices.ContainsFunc(w.dns, func(b blackout) bool { return b.domain != "" && b.from < start && b.to > start })
		return t.machine == "a" && !short && !oneDomain
	}
	return slices.ContainsFunc(w.primary, func(p *target) bool { return w.independent(p, t) && (p.died == 0 || p.died > start) })
}

func (w *world) onlyItsNameFails(t *target, at time.Duration) bool {
	since := at - time.Duration(w.fails*w.interval+12*w.retries+60)*time.Second
	out := func(whole bool) bool {
		return t.named && slices.ContainsFunc(w.dns, func(b blackout) bool {
			return (b.domain == "") == whole && strings.HasSuffix(t.key, b.domain) && b.from < at && b.to > since
		})
	}
	return out(false) || out(true) &&
		!slices.ContainsFunc(slices.Concat(w.targets, w.primary), func(o *target) bool {
			return o.named && o.key != "nas.lan" && domainOf(o.key) != domainOf(t.key) && (o.died == 0 || o.died > at) &&
				!slices.ContainsFunc(w.dns, func(b blackout) bool { return b.domain != "" && strings.HasSuffix(o.key, b.domain) && b.from < at })
		})
}

func (w *world) recentlyMuted(t *target, at time.Duration) bool {
	return overlap(union(nil, w.dns, t.key), at-time.Duration(w.fails*w.interval+12*w.retries+60)*time.Second, at) > 0
}

func domainOf(name string) string {
	labels := strings.Split(name, ".")
	return strings.Join(labels[max(0, len(labels)-2):], ".")
}

func (w *world) undecidable(t *target) bool {
	died, unseen := map[string]time.Duration{t.machine: t.died}, false
	for _, o := range slices.Concat(w.targets, w.primary) {
		weak := o.ping || o.machine == "tail"
		switch {
		case o.machine == "nas" || o.machine == "den" || o.machine == t.machine:
		case o.died > 0:
			died[o.machine] = max(died[o.machine], o.died)
			unseen = unseen || o.name == "channel" && !slices.ContainsFunc(w.targets, func(t *target) bool { return t.machine == o.machine })
		case !weak:
			return false
		}
	}
	if unseen || t.ping || t.machine == "tail" {
		return true
	}
	confirm := time.Duration(max(60, w.interval))*time.Second*2 + time.Minute + time.Duration(len(w.cuts))*20*time.Second
	deaths := slices.Sorted(maps.Values(died))
	for i := 1; i < len(deaths); i++ {
		from := deaths[i-1]
		if again := w.restart + w.off; w.restart > 0 && again < deaths[i] {
			from = max(from, again)
		}
		if deaths[i]-from-w.downDuring(from, deaths[i]) < confirm {
			return true
		}
	}
	return false
}

func (w *world) story() string {
	var s strings.Builder
	sec := func(d time.Duration) string { return strconv.Itoa(int(d.Seconds())) }
	fmt.Fprintf(&s, "seed %d: %d checks more, every %ds, %d retries, %d failures, offline after %s, router answers %v, heartbeat %q, channels %q\n", w.seed, w.crowd, w.interval, w.retries, w.fails, w.offline, w.router, w.heartbeat, w.channels)
	for _, t := range slices.Concat(w.primary, w.targets) {
		if _, one := crowdAddress(t.key); one && t.died == 0 {
			continue
		}
		fmt.Fprintf(&s, "  %s on %s", cmp.Or(t.key, t.name), t.machine)
		if t.died > 0 {
			fmt.Fprintf(&s, ", dies at %s", sec(t.died))
		}
	}
	for _, a := range w.agents {
		fmt.Fprintf(&s, "\n  %s reports from %s", a.name, a.ip)
	}
	fmt.Fprintf(&s, "\n  DNS %+v, missed a message %v, one server outside %v, names out", w.how, w.missed, w.single)
	for _, b := range w.dns {
		fmt.Fprintf(&s, " %s-%s%s", sec(b.from), sec(b.to), b.domain)
	}
	s.WriteString("\n  line out")
	for _, c := range w.cuts {
		fmt.Fprintf(&s, " %s-%s", sec(c.from), sec(c.to))
	}
	fmt.Fprintf(&s, "; %s answers %s late; restart at %s for %s; den away", w.lateness, sec(w.late), sec(w.restart), sec(w.off))
	for _, a := range w.away {
		fmt.Fprintf(&s, " %s-%s", sec(a.from), sec(a.to))
	}
	fmt.Fprintf(&s, "; end %s", sec(w.end))
	return s.String()
}

func (w *world) play(t *testing.T, blind bool) (out outcomeOf) {
	synctest.Test(t, func(t *testing.T) {
		c := w.cfg
		c.blind = blind
		j := rand.New(rand.NewPCG(w.seed, 9))
		var mu sync.Mutex
		c.jitter = func(d time.Duration) time.Duration {
			mu.Lock()
			defer mu.Unlock()
			return time.Duration(j.Int64N(int64(d)))
		}
		base := time.Now()
		h := newHouse(t, c)
		defer h.close()
		h.config("UPDATE alert_rules SET params_json = ?, remind_every_seconds = 0 WHERE kind = 'check_failing'", fmt.Sprintf(`{"fail_count":%d,"recover_count":1}`, w.fails))
		h.config("UPDATE alert_rules SET for_seconds = ?, remind_every_seconds = 0 WHERE kind = 'host_offline'", int(w.offline.Seconds()))
		h.config("UPDATE hub_settings SET group_interval_seconds = 0")
		type step struct {
			at time.Duration
			do func()
		}
		var steps []step
		set := func(at time.Duration, f func(n *network)) { steps = append(steps, step{at, func() { h.net.state(f) }}) }
		h.net.state(func(n *network) { n.router, n.dns, n.quick = w.router, w.how, w.how.quick || len(w.primary) == 0 })
		if w.missed {
			h.config("UPDATE notification_channels SET last_error = 'connect_failed', last_error_at = last_success_at + 1")
		}
		for _, c := range w.cuts {
			set(c.from, func(n *network) { n.down = true })
			set(c.to, func(n *network) { n.down = false })
		}
		for _, b := range w.dns {
			set(b.from, func(n *network) { n.mute = append(n.mute, b.domain) })
			set(b.to, func(n *network) {
				i := slices.Index(n.mute, b.domain)
				n.mute = slices.Delete(slices.Clone(n.mute), i, i+1)
			})
		}
		if w.late > 0 {
			set(w.cuts[len(w.cuts)-1].from, func(n *network) { n.dead[w.lateness] = true })
			set(w.cuts[len(w.cuts)-1].to+w.late, func(n *network) { delete(n.dead, w.lateness) })
		}
		for _, t := range slices.Concat(w.targets, w.primary) {
			if t.died > 0 {
				set(t.died, func(n *network) {
					n.dead[t.key] = true
					if ip, ok := crowdAddress(t.key); ok {
						n.dead[ip.String()] = true
					}
				})
			}
		}
		for _, a := range w.away {
			set(a.from, func(n *network) { n.dead[tailscaleAtHome] = true })
			set(a.to, func(n *network) { delete(n.dead, tailscaleAtHome) })
		}
		if w.restart > 0 {
			steps = append(steps, step{w.restart, func() { h.halt() }}, step{w.restart + w.off, func() { h.start() }})
		}
		slices.SortStableFunc(steps, func(a, b step) int { return cmp.Compare(a.at, b.at) })
		for _, s := range steps {
			time.Sleep(time.Until(base.Add(s.at)))
			synctest.Wait()
			s.do()
		}
		time.Sleep(time.Until(base.Add(w.end)))
		synctest.Wait()
		for _, line := range h.rows("SELECT id || '|' || coalesce(check_name, host_name, title) || '|' || opened_at || '|' || coalesce(resolved_at, 0) FROM incidents ORDER BY opened_at, title") {
			f := strings.Split(line, "|")
			at := func(s string) time.Duration {
				n, _ := strconv.ParseInt(s, 10, 64)
				return max(0, time.Unix(n, 0).Sub(base))
			}
			out.incidents = append(out.incidents, incident{f[0], f[1], at(f[2]), at(f[3])})
		}
		h.net.state(func(n *network) {
			for _, d := range n.dials {
				out.dials = append(out.dials, d.at.Sub(base))
			}
			for _, at := range n.asked {
				out.asked = append(out.asked, at.Sub(base))
			}
		})
		out.told = map[string][]told{}
		for _, m := range h.phone.messages {
			one := told{at: m.at.Sub(base), title: m.title, more: strings.Contains(m.title+m.body, " more ")}
			for _, word := range strings.Fields(m.body) {
				if i := strings.Index(word, "inc_"); i >= 0 && !slices.Contains(one.ids, word[i:]) {
					one.ids = append(one.ids, word[i:])
				}
			}
			out.told[m.channel] = append(out.told[m.channel], one)
		}
		if os.Getenv("WORLD_ROWS") != "" {
			for _, line := range h.metric(fmt.Sprintf("SELECT (r.ts - %d) || ' ' || c.target || ' ' || r.ok || ' ' || coalesce(r.error, '') FROM check_results r JOIN main.checks c ON c.id = r.check_id ORDER BY r.ts", base.Unix())) {
				t.Log(line)
			}
			h.net.state(func(n *network) {
				for _, d := range n.dials {
					t.Logf("%.1f dial %s", d.at.Sub(base).Seconds(), d.address)
				}
			})
		}
		out.history = h.metric(fmt.Sprintf("SELECT (ts - %d) || ' ' || kind || ' ' || text FROM hub_events WHERE kind LIKE 'hub_%%' ORDER BY id", base.Unix()))
	})
	return out
}

func (w *world) judge(o outcomeOf) (wrong []string) {
	say := func(f string, a ...any) { wrong = append(wrong, fmt.Sprintf(f, a...)) }
	sec := func(d time.Duration) int { return int(d.Seconds()) }
	for _, t := range w.targets {
		reported := false
		for _, i := range o.incidents {
			if i.name != t.name {
				continue
			}
			if t.died > 0 && i.opened >= t.died {
				if i.resolved == 0 {
					reported = true
					if i.opened > w.bound(t) && !w.undecidable(t) {
						say("b: %s died at %d, reported at %d, limit %d", t.name, sec(t.died), sec(i.opened), sec(w.bound(t)))
					}
				}
				continue
			}
			reported = reported || i.resolved == 0 || i.resolved > t.died && t.died > 0
			if t.machine == "den" && slices.ContainsFunc(w.away, func(a span) bool { return a.from < i.opened && i.opened < a.to+w.offline+2*time.Minute }) {
				continue
			}
			if w.onlyItsNameFails(t, i.opened) || t.key == "nas.lan" && w.how.home && w.recentlyMuted(t, i.opened) {
				continue
			}
			if t.machine == "nas" || w.guarded(t, i.opened) && !w.hitTwice(i.opened) && !(t.host && w.noTimeToConnect(i.opened)) {
				say("a: %s is healthy, alert at %d", t.name, sec(i.opened))
			}
		}
		if t.died > 0 && !reported {
			if w.undecidable(t) {
				say("limit: %s died at %d with everything else outside", t.name, sec(t.died))
			} else {
				say("b: %s died at %d, never reported by %d", t.name, sec(t.died), sec(w.end))
			}
		}
	}
	for _, url := range w.channels {
		host := netguard.HostOf(url)
		var self target
		for _, p := range w.primary {
			if p.key == host {
				self = *p
			}
		}
		var cuts []blackout
		for _, c := range w.cuts {
			cuts = append(cuts, blackout{span: c})
		}
		reachable := func(at time.Duration) bool {
			if at >= w.restart && at < w.restart+w.off {
				return false
			}
			if stillWaits(w.dns, host, at, w.domains(at) < 2) || host != "ntfy.lan" && stillWaits(cuts, host, at, w.domains(at) < 2) {
				return false
			}
			if host == "ntfy.lan" {
				return !muted(w.dns, host, at)
			}
			late := w.late > 0 && w.lateness == host && at >= w.cuts[len(w.cuts)-1].from && at < w.cuts[len(w.cuts)-1].to+w.late
			return !late && !muted(w.dns, host, at) && (self.died == 0 || at < self.died) && w.downDuring(at, at+time.Second) == 0
		}
		for _, i := range o.incidents {
			firing, recovered, first, hidden := 0, 0, time.Duration(0), time.Duration(0)
			for _, m := range o.told[host] {
				switch {
				case m.more && m.at >= i.opened && firing == 0 && !slices.Contains(m.ids, i.id):
					hidden = cmp.Or(hidden, m.at)
				case !slices.Contains(m.ids, i.id):
				case strings.HasPrefix(m.title, "Recovered"):
					recovered++
				default:
					firing++
					first = cmp.Or(first, m.at)
				}
			}
			due, open := time.Duration(0), time.Duration(0)
			for at := i.opened + 31*time.Second; at < w.end && due == 0; at += time.Second {
				if !reachable(at) || i.resolved > 0 && at > i.resolved {
					open = 0
				} else if open++; open >= 90 {
					due = at
				}
			}
			if firing > 1 || recovered > 1 {
				say("c: %s at %d is told %d times and recovered %d times on %s", i.name, sec(i.opened), firing, recovered, host)
			}
			if first = cmp.Or(first, hidden); due > 0 && (first == 0 || first > due+2*time.Second) {
				say("c: %s at %d is told at %d on %s, due by %d", i.name, sec(i.opened), sec(first), host, sec(due))
			}
		}
	}
	return wrong
}

func TestFR_HUB_05_ARY110_RandomHomes(t *testing.T) { randomHomes(t, 200, newWorld, 2120000180) }

func TestFR_HUB_05_ARY152_RandomHomesWithoutNames(t *testing.T) {
	withoutRace(t)
	randomHomes(t, 60, func(seed uint64) *world { return newWorld(seed).withoutNames(false) },
		7, 192, 208, 388, 506, 1710000501, 1710000574, 1720000146, 1720000489, 1730000363, 2010000055, 2010000092, 2210000137, 2210000249, 2210000497, 2310000420)
}

func TestFR_HUB_05_ARY152_RandomHomesWithManyChecks(t *testing.T) {
	withoutRace(t)
	randomHomes(t, 8, func(seed uint64) *world { return newWorld(seed).withoutNames(true) }, 1800000029, 1800000045, 3300000002, 3400000041)
}

func randomHomes(t *testing.T, runs int, newWorld func(seed uint64) *world, known ...uint64) {
	t.Helper()
	first, longest := uint64(1), 14*time.Minute
	if raceEnabled {
		runs = 15
	}
	if s := os.Getenv("WORLD_SEED"); s != "" {
		first, _ = strconv.ParseUint(s, 10, 64)
	}
	if s := os.Getenv("WORLD_RUNS"); s != "" {
		runs, _ = strconv.Atoi(s)
		longest = 24 * time.Hour
	}
	seeds := []uint64{110113, 111123, 120256, 130239, 140033, 140517, 220140, 230090, 304217, 403219, 403402, 700144, 702123, 21567, 1527, 2019, 3396, 31209, 61120, 63505, 63775, 72134, 123000319}
	if longest > time.Hour || raceEnabled {
		seeds = nil
	}
	seeds = slices.DeleteFunc(seeds, func(seed uint64) bool { return newWorld(seed).end > 2*time.Hour || newWorld(seed).crowd > 0 })
	if seeds = append(seeds, known...); os.Getenv("WORLD_RUNS") != "" || raceEnabled {
		seeds = nil
	}
	for seed := first; runs > 0; seed++ {
		if w := newWorld(seed); w.crowd > 0 || w.end <= longest {
			seeds, runs = append(seeds, seed), runs-1
		}
	}
	for _, seed := range seeds {
		t.Run(strconv.FormatUint(seed, 10), func(t *testing.T) {
			t.Parallel()
			w := newWorld(seed)
			o := w.play(t, false)
			var wrong []string
			if len(w.primary) == 0 {
				if before := w.play(t, true); !sameOutcome(o, before) {
					wrong = append(wrong, fmt.Sprintf("d: without a witness %v %v, without the guard %v %v", o.incidents, o.told, before.incidents, before.told))
				}
			} else {
				wrong = slices.Concat(w.judge(o), w.strict(o), w.budget(o))
			}
			limits := 0
			for _, s := range wrong {
				if strings.HasPrefix(s, "limit") {
					limits++
				}
			}
			if limits < len(wrong) {
				t.Errorf("%s\n  %s\n  history %q", w.story(), strings.Join(wrong, "\n  "), o.history)
			} else if limits > 0 && os.Getenv("WORLD_RUNS") != "" {
				t.Logf("limit seed %d: %v", seed, wrong)
			}
		})
	}
}

func summary(o outcomeOf) (out []string, at []time.Duration) {
	incidents := slices.Clone(o.incidents)
	slices.SortStableFunc(incidents, func(a, b incident) int {
		return cmp.Or(strings.Compare(a.name, b.name), cmp.Compare(a.opened, b.opened))
	})
	for _, i := range incidents {
		out, at = append(out, i.name), append(at, i.opened, i.resolved)
	}
	for _, m := range o.told["ntfy.lan"] {
		out, at = append(out, fmt.Sprintf("told of %d", len(m.ids))), append(at, m.at)
	}
	return out, at
}

func sameOutcome(a, b outcomeOf) bool {
	names, at := summary(a)
	others, when := summary(b)
	for i := range min(len(at), len(when)) {
		if (at[i] - when[i]).Abs() > 7*time.Second {
			return false
		}
	}
	return slices.Equal(names, others) && len(at) == len(when)
}
