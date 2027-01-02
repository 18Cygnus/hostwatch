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

func manyChecks(n int) cfg {
	c := usual()
	for i := range n {
		c.checks = append(c.checks, fmt.Sprintf("http://m%d.c%d.example/", i, i%2))
	}
	return c
}

func TestFR_HUB_05_ARY152_ManyChecksOfNamesHideNoDeath(t *testing.T) {
	for _, quick := range []bool{false, true} {
		for name, out := range map[string]string{"no name can be looked up": "", "one domain is broken": ".c0.example"} {
			t.Run(fmt.Sprintf("%s, fails at once %v", name, quick), func(t *testing.T) {
				t.Parallel()
				settledHouse(t, manyChecks(100), func(h *house) {
					h.net.state(func(n *network) { n.quick, n.mute = quick, []string{out} })
					h.run(10 * time.Minute)
					from := time.Now()
					h.dies("198.51.100.40", "vps-1")
					h.run(10 * time.Minute)
					for name, before := range map[string]time.Duration{"198.51.100.40": 4 * time.Minute, "vps-1": 5 * time.Minute} {
						if got := h.since(from, "ntfy.lan", name); len(got) == 0 || got[0].at.Sub(from) > before {
							t.Errorf("heard of %s %+v, want one message within %s", name, got, before)
						}
					}
					if got := strings.Join(h.history(), " "); strings.Contains(got, "lost its internet") {
						t.Errorf("the line is there, history %s", got)
					}
					before := len(h.incidents())
					h.line(true)
					h.run(10 * time.Minute)
					if got := h.incidents(); len(got) != before || !strings.Contains(strings.Join(h.history(), " "), "lost its internet") {
						t.Errorf("the line is out, %d incidents after %d, history %q", len(got), before, h.history())
					}
				})
			})
		}
	}
}

func TestFR_HUB_05_ARY152_ARestartWhileTheLineIsOutIsNoReturn(t *testing.T) {
	for _, quick := range []bool{false, true} {
		for _, interval := range []int{60, 300} {
			t.Run(fmt.Sprintf("fails at once %v, every %d s", quick, interval), func(t *testing.T) {
				t.Parallel()
				c := oneVPS()
				c.interval, c.checks = interval, append(c.checks, "http://198.51.100.30/")
				settledHouse(t, c, func(h *house) {
					h.config("UPDATE alert_rules SET params_json = json_set(params_json, '$.fail_count', 1) WHERE kind = 'check_failing'")
					h.net.state(func(n *network) { n.quick = quick })
					from := time.Now()
					h.line(true)
					h.run(12 * time.Minute)
					h.halt()
					h.start()
					h.run(40 * time.Minute)
					h.line(false)
					h.run(10 * time.Minute)
					if got := h.history(); len(h.incidents()) > 0 || len(got) != 2 || len(h.since(from, "ntfy.lan", "")) != 1 {
						t.Errorf("incidents %q, history %q, told %+v", h.incidents(), got, h.since(from, "ntfy.lan", ""))
					}
				})
			})
		}
	}
}

func TestFR_NOTIF_04_ARY155_TheIncidentSaysItsMessageWaitsForTheDNS(t *testing.T) {
	settledHouse(t, usual(), func(h *house) {
		h.net.state(func(n *network) { n.noDNS = true })
		h.run(20 * time.Minute)
		h.net.state(func(n *network) { n.dead["198.51.100.40"] = true })
		h.run(2 * time.Hour)
		said := func() []string {
			return h.rows("SELECT text FROM incident_events WHERE text LIKE '%waits for the DNS of%'")
		}
		want := []string{"Alert to " + mine + " waits for the DNS of " + mine}
		if got := said(); !slices.Equal(got, want) {
			t.Errorf("while the names are out %q", got)
		}
		h.net.state(func(n *network) { n.noDNS = false })
		h.run(20 * time.Minute)
		if got := said(); !slices.Equal(got, want) {
			t.Errorf("after they came back %q", got)
		}
	})
}

func TestFR_NOTIF_04_ARY155_AMessageThatWaitsForTheInternetIsNotSaidToWaitForTheDNS(t *testing.T) {
	settledHouse(t, usual(), func(h *house) {
		h.line(true)
		h.run(10 * time.Minute)
		h.dies("nas")
		h.run(20 * time.Minute)
		if got := h.incidents(); !slices.Contains(got, "nas open") {
			t.Errorf("incidents %q", got)
		}
		if got := h.rows("SELECT text FROM incident_events WHERE text LIKE '%waits for the DNS of%'"); len(got) > 0 {
			t.Errorf("said %q", got)
		}
	})
}
