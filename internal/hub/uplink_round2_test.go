package hub

import (
	"testing"
	"testing/synctest"
	"time"
)

func servers(ips ...string) cfg {
	c := usual()
	c.checks, c.agents, c.channels = nil, nil, []string{"http://ntfy.lan"}
	for i, ip := range ips {
		c.agents = append(c.agents, agent{name: "vps-" + string(rune('a'+i)), ip: ip})
	}
	return c
}

func (h *house) oneQuietOutage(what string) {
	h.t.Helper()
	if incidents, history := h.incidents(), h.history(); len(incidents) > 0 || len(history) != 1 {
		h.t.Errorf("%s: incidents %q, history %q", what, incidents, history)
	}
	h.run(7 * time.Second)
}

func TestFR_HUB_05_ARY110_S1_AHeartbeatThatFellSilentWithTheLineIsEvidence(t *testing.T) {
	for _, phase := range []time.Duration{0, 48 * time.Second, 57 * time.Second} {
		settledHouse(t, servers("198.51.100.50", "198.51.100.60"), func(h *house) {
			h.run(phase)
			h.cut(30*time.Minute, nil)
			h.oneQuietOutage("servers only, " + phase.String())
		})
	}
	for _, seconds := range []int{600, 1800} {
		synctest.Test(t, func(t *testing.T) {
			h := newHouse(t, servers("198.51.100.50", "2a01:4f8:1:2::9"))
			defer h.close()
			h.config("UPDATE alert_rules SET for_seconds = ? WHERE kind = 'host_offline'", seconds)
			h.run(10 * time.Minute)
			h.cut(2*time.Hour, nil)
			h.oneQuietOutage("a slow rule")
		})
	}
	c := oneServer("http://ntfy.lan")
	c.interval, c.agents = 300, nil
	for _, phase := range []time.Duration{0, time.Minute, 2 * time.Minute, 3 * time.Minute, 4 * time.Minute} {
		settledHouse(t, c, func(h *house) {
			h.run(phase)
			h.cut(time.Hour, nil)
			h.oneQuietOutage("one check every 5 min, " + phase.String())
		})
	}
}

func TestFR_HUB_05_ARY110_S2_ASecondOutageBeforeTheHeartbeatIsSentAgainRaisesNothing(t *testing.T) {
	for _, up := range []time.Duration{10 * time.Second, 30 * time.Second, 50 * time.Second} {
		settledHouse(t, servers("198.51.100.50", "198.51.100.60"), func(h *house) {
			h.cut(15*time.Minute, nil)
			h.run(up)
			h.cut(15*time.Minute, nil)
			if got := h.incidents(); len(got) > 0 {
				h.t.Errorf("%s of internet in between: %q", up, got)
			}
			h.run(7 * time.Second)
		})
	}
}

func TestFR_HUB_05_ARY110_S3_AServerThatStillReportsProvesTheInternet(t *testing.T) {
	settledHouse(t, servers("198.51.100.50", "198.51.100.60"), func(h *house) {
		died := time.Now()
		h.net.state(func(n *network) { n.dead["vps-a"], n.dead["beat.example.com"] = true, true })
		h.run(20 * time.Minute)
		if got := h.since(died, atHome, "vps-a stopped"); len(got) == 0 || got[0].at.Sub(died) > 4*time.Minute || len(h.history()) > 0 {
			h.t.Errorf("told %+v, history %q", got, h.history())
		}
	})
}

func TestFR_NOTIF_04_ARY110_S4_AChannelThatAnswersALittleLaterIsNotLeftToTheSchedule(t *testing.T) {
	for _, late := range []time.Duration{5 * time.Second, time.Minute} {
		settledHouse(t, usual(), func(h *house) {
			h.cut(20*time.Minute, func() {
				h.net.state(func(n *network) { n.dead["10.9.1.9"], n.dead["nas"], n.dead["ntfy.example.com"] = true, true, true })
			})
			back := time.Now()
			h.run(late)
			h.net.state(func(n *network) { delete(n.dead, "ntfy.example.com") })
			h.run(5 * time.Minute)
			if got := h.since(back, mine, "nas"); len(got) == 0 || got[0].at.Sub(back) > late+20*time.Second {
				h.t.Errorf("answers %s after the return, told %+v", late, got)
			}
		})
	}
}
