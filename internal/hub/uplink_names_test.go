package hub

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func oneVPS() cfg {
	return cfg{
		checks:   []string{"http://app0.example.net/", "http://nas.lan/"},
		channels: []string{"http://vps.example.com", "http://ntfy.lan"},
		agents:   []agent{{name: "vps-1", ip: "198.51.100.30"}, {name: "nas", ip: "10.9.1.9"}},
		retries:  2, interval: 60,
	}
}

func (h *house) names(out bool) { h.net.state(func(n *network) { n.noDNS = out }) }
func (h *house) line(out bool)  { h.net.state(func(n *network) { n.down = out }) }
func (h *house) dies(names ...string) {
	h.net.state(func(n *network) {
		for _, name := range names {
			n.dead[name] = true
		}
	})
}

func TestFR_HUB_05_ARY152_TheLineAndTheNamesAreToldApart(t *testing.T) {
	type told struct {
		channel, name string
		after, before time.Duration
	}
	const minute = time.Minute
	for name, c := range map[string]struct {
		cfg       cfg
		dns       dns
		story     func(h *house)
		incidents []string
		told      []told
		history   int
	}{
		"names are out": {usual(), dns{}, func(h *house) {
			h.names(true)
			h.run(10 * minute)
			h.dies("vps-1", "198.51.100.40", "site0.example.net")
			h.run(20 * minute)
			h.names(false)
		}, []string{"http://198.51.100.40/", "http://site0.example.net/", "vps-1"}, []told{{"ntfy.lan", "vps-1", 10 * minute, 15 * minute}, {"ntfy.lan", "198.51.100.40", 10 * minute, 15 * minute}, {mine, "vps-1", 30 * minute, 33 * minute}}, 2},
		"one server outside and the line is out": {oneVPS(), dns{}, func(h *house) {
			h.line(true)
			h.run(10 * minute)
			h.dies("nas")
			h.run(20 * minute)
			h.line(false)
		}, []string{"nas"}, []told{{"ntfy.lan", "nas", 10 * minute, 15 * minute}}, 2},
		"one server outside dies while names are out": {oneVPS(), dns{}, func(h *house) {
			h.names(true)
			h.run(10 * minute)
			h.dies("vps-1", "198.51.100.30")
			h.run(20 * minute)
			h.names(false)
		}, []string{"http://app0.example.net/", "vps-1"}, []told{{"ntfy.lan", "vps-1", 30 * minute, 38 * minute}}, 4},
		"the names at home are out as well": {usual(), dns{home: true}, func(h *house) {
			h.names(true)
			h.run(5 * minute)
			h.dies("nas")
			h.run(2 * time.Hour)
			h.names(false)
		}, []string{"http://nas.lan/", "nas"}, []told{{"ntfy.lan", "nas stopped", 125 * minute, 127 * minute}}, 2},
		"the names at home come back before the line": {usual(), dns{home: true}, func(h *house) {
			h.names(true)
			h.run(10 * minute)
			h.line(true)
			h.run(10 * minute)
			h.names(false)
			h.run(20 * minute)
			h.dies("nas")
			h.run(2 * time.Hour)
			h.line(false)
		}, []string{"http://nas.lan/", "nas"}, []told{{"ntfy.lan", "nas stopped", 40 * minute, 45 * minute}}, -1},
	} {
		for _, quick := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, fails at once %v", name, quick), func(t *testing.T) {
				settledHouse(t, c.cfg, func(h *house) {
					c.dns.quick = quick
					h.net.state(func(n *network) { n.dns = c.dns })
					from := time.Now()
					c.story(h)
					h.run(15 * minute)
					if got := h.rows("SELECT coalesce(check_name, host_name) FROM incidents ORDER BY 1"); !slices.Equal(got, c.incidents) {
						t.Errorf("incidents %q, want %q", got, c.incidents)
					}
					for _, want := range c.told {
						got := h.since(from, want.channel, want.name)
						if len(got) != 1 || got[0].at.Sub(from) < want.after || got[0].at.Sub(from) > want.before {
							t.Errorf("%s hears of %s %+v, want one message from %s to %s", want.channel, want.name, got, want.after, want.before)
						}
					}
					if got := h.history(); c.history >= 0 && len(got) != c.history {
						t.Errorf("history %q", got)
					}
				})
			})
		}
	}
}

func TestFR_NOTIF_04_ARY152_ASlowDNSHoldsNothingBack(t *testing.T) {
	for _, slow := range []time.Duration{4 * time.Second, 5 * time.Second, 8 * time.Second} {
		t.Run(slow.String(), func(t *testing.T) {
			settledHouse(t, usual(), func(h *house) {
				h.net.state(func(n *network) { n.slow = slow })
				from := time.Now()
				h.dies("beat.example.com", mine, "nas")
				h.run(6 * time.Minute)
				h.net.state(func(n *network) { delete(n.dead, mine) })
				h.run(4 * time.Minute)
				h.dies("vps-1", "site0.example.net")
				h.run(2 * time.Hour)
				for _, name := range []string{"vps-1", "site0.example.net"} {
					if got := h.since(from, mine, name); len(got) != 1 || got[0].at.Sub(from) > 15*time.Minute {
						t.Errorf("the phone hears of %s %+v", name, got)
					}
				}
				if got := h.history(); slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, "names") }) {
					t.Errorf("history %q", got)
				}
			})
		})
	}
}
