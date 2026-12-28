package hub

import (
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func nineSites() cfg {
	c := usual()
	c.checks = nil
	for i := range 9 {
		c.checks = append(c.checks, fmt.Sprintf("http://app%d.example.net/", i))
	}
	c.checks = append(c.checks, "http://site0.example.net/", "http://site1.example.net/", "http://nas.lan/")
	c.agents = []agent{{name: "vps", ip: "198.51.100.30"}}
	return c
}

func TestFR_HUB_05_ARY110_V1_AServerThatHoldsTheSitesAndTheWitnessesIsReported(t *testing.T) {
	settledHouse(t, nineSites(), func(h *house) {
		h.net.state(func(n *network) { n.dead["beat.example.com"], n.dead["ntfy.example.com"] = true, true })
		h.run(150 * time.Second)
		died := time.Now()
		h.net.state(func(n *network) { n.dead["198.51.100.30"], n.dead["vps"] = true, true })
		h.run(10 * time.Minute)
		for _, words := range []string{"app", "vps stopped"} {
			if got := h.since(died, atHome, words); len(got) == 0 || got[0].at.Sub(died) > 4*time.Minute {
				t.Errorf("%s: %d messages at home", words, len(got))
			}
		}
		if got := h.history(); len(got) > 0 {
			t.Errorf("history %q", got)
		}
	})
}

func TestFR_HUB_05_ARY110_V1_SitesThatDiedEarlierDoNotHideTheNextOne(t *testing.T) {
	c := usual()
	c.checks = []string{"http://site0.example.net/", "http://site1.example.net/", "http://site2.example.net/", "http://nas.lan/"}
	c.agents = nil
	settledHouse(t, c, func(h *house) {
		h.net.state(func(n *network) { n.dead["beat.example.com"], n.dead["ntfy.example.com"] = true, true })
		h.run(150 * time.Second)
		h.net.state(func(n *network) { n.dead["site0.example.net"], n.dead["site1.example.net"] = true, true })
		h.run(10 * time.Minute)
		died := time.Now()
		h.net.state(func(n *network) { n.dead["site2.example.net"] = true })
		h.run(10 * time.Minute)
		if got := h.since(died, atHome, "site2"); len(got) == 0 {
			t.Errorf("never told; incidents %q", h.incidents())
		}
		if got := h.history(); len(got) > 2 {
			t.Errorf("history flips: %d lines", len(got))
		}
	})
}

func TestFR_HUB_05_ARY110_V1_TheNextDeadSiteIsToldWhateverTheSecondItsCheckRuns(t *testing.T) {
	for _, clock := range []time.Duration{0, -7 * time.Hour} {
		for _, last := range []int{6, 20, 35, 36} {
			c := usual()
			c.checks = []string{"http://site0.example.net/", "http://site1.example.net/", "http://site2.example.net/"}
			c.agents = nil
			starts := []int{0, 30, last}
			c.jitter = func(time.Duration) time.Duration {
				at := starts[0]
				starts = append(starts[1:], at)
				return time.Duration(at) * time.Second
			}
			settledHouse(t, c, func(h *house) {
				h.net.state(func(n *network) { n.dead["beat.example.com"], n.dead["ntfy.example.com"] = true, true })
				h.run(150 * time.Second)
				h.net.state(func(n *network) { n.dead["site0.example.net"], n.dead["site1.example.net"] = true, true })
				h.run(2 * time.Minute)
				h.wall.step.Store(int64(clock))
				h.run(8 * time.Minute)
				died := time.Now()
				h.net.state(func(n *network) { n.dead["site2.example.net"] = true })
				h.run(4 * time.Minute)
				if got := h.since(died, atHome, "site2"); len(got) != 1 {
					t.Errorf("checked at second %d, clock %s: told %d times; history %q", last, clock, len(got), h.history())
				}
			})
		}
	}
}

func TestFR_NOTIF_04_ARY110_V2_WhatWaitedForTheInternetGoesOutWhenItReturns(t *testing.T) {
	for _, cut := range []int{6, 8, 10, 15, 20, 30, 45} {
		t.Run(fmt.Sprintf("%d min", cut), func(t *testing.T) {
			settledHouse(t, usual(), func(h *house) {
				h.cut(time.Duration(cut)*time.Minute, func() {
					h.net.state(func(n *network) { n.dead["10.9.1.9"] = true })
				})
				back := time.Now()
				h.run(40 * time.Minute)
				got := h.since(back, mine, "nas")
				if len(got) == 0 || got[0].at.Sub(back) > 90*time.Second {
					after := time.Duration(-1)
					if len(got) > 0 {
						after = got[0].at.Sub(back)
					}
					t.Errorf("the phone heard of the NAS %s after the internet returned", after)
				}
			})
		})
	}
}

func TestFR_CHECK_06_ARY110_V3_AnAnswerFromBeforeTheLineDroppedProvesNothing(t *testing.T) {
	withoutRace(t)
	c := usual()
	c.retries = 0
	c.checks = []string{"http://198.51.100.40/", "198.51.100.41:80"}
	c.agents = nil
	bad := 0
	for second := range 60 {
		synctest.Test(t, func(t *testing.T) {
			h := newHouse(t, c)
			defer h.close()
			h.config(`UPDATE alert_rules SET params_json = '{"fail_count":1,"recover_count":2}' WHERE kind = 'check_failing'`)
			h.net.state(func(n *network) { n.router, n.dead["198.51.100.40"] = true, true })
			h.run(10*time.Minute + time.Duration(second)*time.Second)
			h.net.state(func(n *network) { n.down = true })
			h.run(5 * time.Minute)
			if len(h.rows("SELECT 'x' FROM incidents WHERE check_name = '198.51.100.41:80'")) > 0 {
				bad++
			}
		})
	}
	if bad > 0 {
		t.Errorf("a false alert at %d of 60 moments", bad)
	}
}

const hubMayBeDown = "The hub's own connection may be down."

func saidAtHome(h *house, from time.Time, words string) (n int) {
	for _, m := range h.since(from, atHome, "") {
		if strings.Contains(m.title+"\n"+m.body, words) {
			n++
		}
	}
	return n
}

func TestFR_ALERT_06_ARY110_V4_ADeadServerWithAnAnsweringWitnessIsNotCalledTheHubsFault(t *testing.T) {
	c := usual()
	c.checks = []string{"http://vps.example.net/", "http://alias.example.net/", "198.51.100.30:22", "http://app0.example.net/", "http://nas.lan/"}
	c.agents = []agent{{name: "vps", ip: "198.51.100.30"}}
	settledHouse(t, c, func(h *house) {
		from := time.Now()
		h.net.state(func(n *network) { n.dead["198.51.100.30"], n.dead["vps"] = true, true })
		h.run(10 * time.Minute)
		if saidAtHome(h, from, "are failing") > 0 || len(h.since(from, atHome, "vps.example.net")) == 0 {
			t.Errorf("messages %+v", h.since(from, atHome, ""))
		}
	})
}

func TestFR_ALERT_06_ARY110_V4_WithoutAnyWitnessTheSentenceSpeaksOfOutsideChecks(t *testing.T) {
	c := usual()
	c.heartbeat, c.channels = "", []string{"http://ntfy.lan"}
	settledHouse(t, c, func(h *house) {
		from := time.Now()
		h.net.state(func(n *network) { n.down = true })
		h.run(10 * time.Minute)
		if saidAtHome(h, from, "All outside checks are failing. "+hubMayBeDown) == 0 {
			t.Errorf("messages %+v", h.since(from, atHome, ""))
		}
	})
}

func TestFR_HUB_05_ARY110_V6_AnOutageIsMeasuredFromTheLastProofOfLife(t *testing.T) {
	hostsOnly := usual()
	hostsOnly.checks, hostsOnly.channels = nil, []string{"http://ntfy.example.com"}
	for name, c := range map[string]cfg{"checks and servers": usual(), "servers only": hostsOnly} {
		for _, d := range []time.Duration{3 * time.Minute, 5 * time.Minute, 10 * time.Minute} {
			t.Run(fmt.Sprintf("%s, %s", name, d), func(t *testing.T) {
				settledHouse(t, c, func(h *house) {
					from := h.cut(d, nil)
					h.run(20 * time.Minute)
					got := h.since(from, mine, "The hub had no internet from")
					if len(got) != 1 {
						h.t.Fatalf("%d messages", len(got))
					}
					said := fmt.Sprintf("(%dm)", int(d/time.Minute))
					longer := fmt.Sprintf("(%dm)", int(d/time.Minute)+1)
					if !strings.Contains(got[0].body, said) && !strings.Contains(got[0].body, longer) {
						h.t.Errorf("an outage of %s is told as %q", d, got[0].body)
					}
				})
			})
		}
	}
}

func TestFR_ALERT_05_ARY110_V7_WithoutAWitnessATailnetServerIsJudgedAsBefore(t *testing.T) {
	withoutRace(t)
	c := usual()
	c.heartbeat, c.channels, c.checks = "", []string{"http://ntfy.lan"}, []string{"http://nas.lan/"}
	c.agents = []agent{{name: "tail", ip: "100.64.0.7"}, {name: "public", ip: "198.51.100.50"}}
	synctest.Test(t, func(t *testing.T) {
		h := newHouse(t, c)
		defer h.close()
		h.run(10 * time.Minute)
		h.net.state(func(n *network) { n.noRoute = true })
		h.run(time.Minute)
		h.net.state(func(n *network) { n.dead["tail"], n.dead["public"] = true, true })
		h.run(10 * time.Minute)
		if got := h.incidents(); len(got) != 1 || got[0] != "tail open" {
			t.Errorf("incidents %q", got)
		}
	})
}

func TestFR_HUB_05_ARY110_V1_ASiteThatHangsButTakesConnectionsHidesNoDeadSite(t *testing.T) {
	for second := 0; second < 60; second += 5 {
		c := usual()
		c.checks, c.agents = []string{"http://app1.example.net/", "http://site0.example.net/"}, nil
		starts := []int{0, second}
		c.jitter = func(time.Duration) time.Duration {
			at := starts[0]
			starts = append(starts[1:], at)
			return time.Duration(at) * time.Second
		}
		settledHouse(t, c, func(h *house) {
			h.net.state(func(n *network) {
				n.dead["beat.example.com"], n.dead["ntfy.example.com"], n.dead["app1.example.net"] = true, true, true
			})
			h.run(10 * time.Minute)
			died := time.Now()
			h.net.state(func(n *network) { n.dead["site0.example.net"] = true })
			h.run(5 * time.Minute)
			if got, history := h.since(died, atHome, "site0"), h.history(); len(got) != 1 || len(history) > 0 {
				t.Errorf("checked at second %d: told %d times, history %q", second, len(got), history)
			}
		})
	}
}
