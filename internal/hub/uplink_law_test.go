package hub

import (
	"cmp"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/18cygnus/hostwatch/internal/netguard"
)

type mortal struct {
	key    string
	names  []string
	host   bool
	deaths []span
}

type street struct {
	cfg
	fails    int
	alone    bool
	live     string
	houses   []*mortal
	cuts     []span
	restarts []time.Duration
	dns      []blackout
	how      dns
	end      time.Duration
}

const forever = time.Duration(1 << 60)

func newStreet(seed uint64) *street {
	r := rand.New(rand.NewPCG(seed, 82))
	s := &street{fails: pick(r, 1, 2, 2), alone: r.IntN(2) == 0}
	s.interval, s.retries, s.channels = pick(r, 30, 60, 60, 60, 300), r.IntN(3), []string{"http://ntfy.lan"}
	dies := func(m *mortal) { s.houses = append(s.houses, m) }
	if s.alone {
		s.heartbeat = "http://beat.example.com/ping/TESTTESTTEST"
		dies(&mortal{key: "beat.example.com"})
	} else {
		s.live = pick(r, "beat.example.com", "ntfy.example.com", "push.example.org")
		for _, name := range []string{"beat.example.com", "ntfy.example.com", "push.example.org"} {
			switch {
			case name != s.live && r.IntN(3) == 0:
				continue
			case name == "beat.example.com":
				s.heartbeat = "http://" + name + "/ping/TESTTESTTEST"
			default:
				s.channels = append(s.channels, "http://"+name)
			}
			if name != s.live {
				dies(&mortal{key: name})
			}
		}
	}
	var sites []*mortal
	for _, url := range []string{"http://site0.example.net/", "http://site1.example.net/", "http://site2.example.net/", "http://198.51.100.40/", "198.51.100.41:80", "http://nas.lan/"} {
		sites = append(sites, &mortal{key: netguard.HostOf(url), names: []string{url}})
	}
	vps := &mortal{key: "198.51.100.30"}
	for i := range 9 {
		vps.names = append(vps.names, fmt.Sprintf("http://app%d.example.net/", i))
	}
	if !s.alone {
		sites = append(sites, &mortal{key: "198.51.100.42", names: []string{"ping 198.51.100.42"}})
		vps = pick(r, vps, &mortal{key: "app0.example.net", names: vps.names[:1]})
	}
	sites = append(sites, vps)
	r.Shuffle(len(sites), func(i, j int) { sites[i], sites[j] = sites[j], sites[i] })
	for _, site := range sites[:3+r.IntN(3)] {
		s.checks = append(s.checks, site.names...)
		dies(site)
	}
	for i, ip := range []string{"198.51.100.50", "100.64.0.7"} {
		if !s.alone && r.IntN(3) == 0 {
			name := "server" + strconv.Itoa(i)
			s.agents = append(s.agents, agent{name: name, ip: ip, queued: true})
			dies(&mortal{key: name, names: []string{name}, host: true})
		}
	}
	r.Shuffle(len(s.houses), func(i, j int) { s.houses[i], s.houses[j] = s.houses[j], s.houses[i] })
	at := time.Duration(max(120, s.interval+50))*time.Second + between(r, 0, time.Minute)
	if !s.alone && r.IntN(3) == 0 {
		for range 1 + r.IntN(2) {
			lasts := between(r, 20*time.Second, 5*time.Minute)
			s.cuts = append(s.cuts, span{at, at + lasts})
			at += lasts + between(r, 5*time.Second, 2*time.Minute)
		}
		at += 5 * time.Minute
	}
	for _, m := range s.houses {
		m.deaths = []span{{at, forever}}
		if s.alone {
			at += time.Duration(2*max(60, s.interval)+60)*time.Second + between(r, 0, time.Minute)
			continue
		}
		if r.IntN(5) == 0 {
			back := at + between(r, 30*time.Second, 6*time.Minute)
			m.deaths = []span{{at, back}, {back + time.Duration(2*s.interval+90)*time.Second, forever}}
		}
		if r.IntN(12) == 0 {
			s.restarts = append(s.restarts, at+between(r, -2*time.Minute, 2*time.Minute))
		}
		at += pick(r, between(r, 0, 20*time.Second), between(r, 0, 3*time.Minute))
	}
	slices.Sort(s.restarts)
	for _, m := range s.houses {
		for _, d := range m.deaths {
			s.end = max(s.end, s.due(m, d)+4*time.Minute)
		}
	}
	s.jitter = func(d time.Duration) time.Duration { return time.Duration(r.Int64N(int64(d))) }
	return s
}

func (m *mortal) named() string {
	if m.host || len(m.names) == 0 {
		return m.key
	}
	return netguard.HostOf(strings.TrimPrefix(m.names[0], "ping "))
}

func (s *street) withoutNames(seed uint64) *street {
	if s.alone {
		return s
	}
	last := time.Duration(0)
	r := rand.New(rand.NewPCG(seed, 152))
	s.how = someDNS(r)
	s.dns, last = blackouts(r, 2*time.Minute, s.cuts)
	s.how.takeHome(s.dns)
	s.end = max(s.end, last+5*time.Minute)
	for _, m := range s.houses {
		for _, d := range m.deaths {
			s.end = max(s.end, s.due(m, d)+4*time.Minute)
		}
	}
	return s
}

func (s *street) oneDomain() bool {
	seen := map[string]bool{}
	for _, name := range append(slices.Clone(s.channels), s.checks...) {
		if host := netguard.HostOf(name); strings.Contains(host, ".example") {
			seen[domainOf(host)] = true
		}
	}
	if s.heartbeat != "" {
		seen["example.com"] = true
	}
	return len(seen) < 2
}

func (s *street) due(m *mortal, d span) time.Duration {
	from, limit := d.from, 225*time.Second
	if !m.host {
		limit = time.Duration(s.fails*s.interval+(s.retries+1)*10+s.retries*2+20) * time.Second
	}
	for _, at := range s.restarts {
		if at > d.from-4*time.Minute && at < from+limit+time.Minute {
			from = max(from, at)
			limit = max(limit, 225*time.Second) + time.Duration(s.interval+90)*time.Second
		}
	}
	due := from + limit + time.Minute
	if dark := union(nil, s.dns, m.named()); len(dark) > 0 {
		for range 500 {
			grace := time.Duration(0)
			for _, b := range dark {
				if b.to > from-2*time.Minute && b.from < due {
					grace += 2 * time.Minute
				}
			}
			due = from + limit + time.Minute + grace + overlap(dark, from, due)
		}
	}
	return due
}

func (s *street) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "every %d s, %d retries, %d failures, alive to the end %q", s.interval, s.retries, s.fails, s.live)
	for _, m := range s.houses {
		for _, d := range m.deaths {
			fmt.Fprintf(&b, "\n  %s dies at %d", m.key, int(d.from.Seconds()))
			if d.to != forever {
				fmt.Fprintf(&b, ", is back at %d", int(d.to.Seconds()))
			}
		}
	}
	fmt.Fprintf(&b, "\n  line out %v, DNS %+v, names out %v, hub restarts %v", s.cuts, s.how, s.dns, s.restarts)
	return b.String()
}

func (s *street) broken(h *house, base time.Time) (wrong []string) {
	type alert struct {
		id, name string
		from, to time.Duration
	}
	var alerts []alert
	for _, line := range h.rows("SELECT id || '|' || coalesce(check_name, host_name) || '|' || (opened_at - ?1) || '|' || (coalesce(resolved_at, ?1 + 1000000) - ?1) FROM incidents ORDER BY opened_at", base.Unix()) {
		f := strings.Split(line, "|")
		from, _ := strconv.Atoi(f[2])
		to, _ := strconv.Atoi(f[3])
		alerts = append(alerts, alert{f[0], f[1], time.Duration(from) * time.Second, time.Duration(to) * time.Second})
	}
	say := func(f string, a ...any) { wrong = append(wrong, fmt.Sprintf(f, a...)) }
	var offline []time.Duration
	for _, line := range h.metric(fmt.Sprintf("SELECT ts - %d FROM hub_events WHERE kind = 'hub_offline' AND text LIKE '%%internet%%'", base.Unix())) {
		at, _ := strconv.Atoi(line)
		offline = append(offline, time.Duration(at)*time.Second)
	}
	channels := []string{"ntfy.lan"}
	if s.live != "" && s.live != "beat.example.com" {
		channels = append(channels, s.live)
	}
	for _, m := range s.houses {
		for _, d := range m.deaths {
			due := s.due(m, d)
			if slices.ContainsFunc(offline, func(at time.Duration) bool { return at > d.from-time.Minute && at < due }) {
				due += 2 * time.Minute
			}
			if d.to < due {
				continue
			}
			for _, name := range m.names {
				name = strings.TrimPrefix(name, "ping ")
				i := slices.IndexFunc(alerts, func(a alert) bool { return a.name == name && (a.from >= d.from-time.Second || a.to > due) })
				if i < 0 || alerts[i].from > due {
					say("%s died at %d, no alert by %d", name, int(d.from.Seconds()), int(due.Seconds()))
					continue
				}
				for _, channel := range channels {
					opened := max(alerts[i].from, d.from)
					told := opened + 65*time.Second
					for dark := opened; dark < told && told < s.end; dark += 5 * time.Second {
						if muted(s.dns, channel, dark) || stillWaits(s.dns, channel, dark, s.oneDomain() || len(s.dns) > 0 && s.dns[0].from < time.Duration(s.interval)*time.Second) {
							told = dark + 100*time.Second
						}
					}
					if told >= s.end || told > opened+65*time.Second && alerts[i].to < told {
						continue
					}
					if !slices.ContainsFunc(h.phone.on(channel), func(p message) bool {
						return strings.Contains(p.body, alerts[i].id) && p.at.Sub(base) <= told
					}) {
						say("%s has an alert since %d, and %s was not told", name, int(alerts[i].from.Seconds()), channel)
					}
				}
			}
		}
	}
	return wrong
}

func TestFR_HUB_05_ARY110_DeathsOneByOneLoseNoAlert(t *testing.T) {
	deathsOneByOne(t, 150, newStreet, 2120000618)
}

func TestFR_HUB_05_ARY152_DeathsOneByOneWithoutNamesLoseNoAlert(t *testing.T) {
	deathsOneByOne(t, 60, func(seed uint64) *street { return newStreet(seed).withoutNames(seed) }, 1530000133, 1580000381, 1810000010, 1810000068, 1810000069)
}

func deathsOneByOne(t *testing.T, runs int, newStreet func(seed uint64) *street, known ...uint64) {
	t.Helper()
	withoutRace(t)
	first, longest, seeds := uint64(1), 25*time.Minute, append(known, 128, 166, 298)
	if s := os.Getenv("WORLD_SEED"); s != "" {
		first, _ = strconv.ParseUint(s, 10, 64)
	}
	if s := os.Getenv("WORLD_RUNS"); s != "" {
		runs, _ = strconv.Atoi(s)
		longest, seeds = forever, nil
	}
	for seed := first; len(seeds) < runs; seed++ {
		if !slices.Contains(seeds, seed) && newStreet(seed).end <= longest {
			seeds = append(seeds, seed)
		}
	}
	for _, seed := range seeds {
		s := newStreet(seed)
		t.Run(strconv.FormatUint(seed, 10), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				base := time.Now()
				h := newHouse(t, s.cfg)
				defer h.close()
				h.config("UPDATE alert_rules SET params_json = ?, remind_every_seconds = 0 WHERE kind = 'check_failing'", fmt.Sprintf(`{"fail_count":%d,"recover_count":1}`, s.fails))
				h.config("UPDATE alert_rules SET remind_every_seconds = 0 WHERE kind = 'host_offline'")
				h.config("UPDATE hub_settings SET group_interval_seconds = 0")
				h.net.state(func(n *network) { n.dns = s.how })
				type step struct {
					at time.Duration
					do func()
				}
				var steps []step
				set := func(at time.Duration, f func(n *network)) { steps = append(steps, step{at, func() { h.net.state(f) }}) }
				for _, m := range s.houses {
					for _, d := range m.deaths {
						set(d.from, func(n *network) { n.dead[m.key] = true })
						set(d.to, func(n *network) { delete(n.dead, m.key) })
					}
				}
				for _, c := range s.cuts {
					set(c.from, func(n *network) { n.down = true })
					set(c.to, func(n *network) { n.down = false })
				}
				for _, b := range s.dns {
					set(b.from, func(n *network) { n.mute = append(n.mute, b.domain) })
					set(b.to, func(n *network) {
						i := slices.Index(n.mute, b.domain)
						n.mute = slices.Delete(slices.Clone(n.mute), i, i+1)
					})
				}
				for _, at := range s.restarts {
					steps = append(steps, step{at, func() { h.halt(); h.start() }})
				}
				slices.SortStableFunc(steps, func(a, b step) int { return cmp.Compare(a.at, b.at) })
				for _, s := range append(steps, step{at: s.end}) {
					if s.at == forever {
						continue
					}
					time.Sleep(time.Until(base.Add(s.at)))
					synctest.Wait()
					if s.do != nil {
						s.do()
					}
				}
				if wrong := s.broken(h, base); len(wrong) > 0 {
					t.Errorf("%s\n  %s\n  history %q", s, strings.Join(wrong, "\n  "), h.history())
				}
			})
		})
	}
}
