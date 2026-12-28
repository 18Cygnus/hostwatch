package hub

import (
	"testing"
	"time"
)

func TestFR_HUB_05_ARY110_AClockSetBackByHoursLeavesTheHubItsProtection(t *testing.T) {
	settledHouse(t, usual(), func(h *house) {
		h.wall.step.Store(int64(-7 * time.Hour))
		h.run(12 * time.Minute)
		h.cut(10*time.Minute, nil)
		if incidents, history := h.incidents(), h.history(); len(incidents) > 0 || len(history) != 1 {
			h.t.Errorf("incidents %q, history %q", incidents, history)
		}
	})
}

func TestFR_HUB_05_ARY110_AnOutageRightAfterTheClockWasSetBackIsNotEndedByOldAnswers(t *testing.T) {
	settledHouse(t, usual(), func(h *house) {
		h.wall.step.Store(int64(-5 * time.Minute))
		h.cut(10*time.Minute, nil)
		if incidents, history := h.incidents(), h.history(); len(incidents) > 0 || len(history) != 1 {
			h.t.Errorf("incidents %q, history %q", incidents, history)
		}
	})
}

func TestFR_NOTIF_04_ARY110_OnlyAChannelTheHubAsksItselfWaitsForTheInternet(t *testing.T) {
	for _, to := range []string{"push.example.org", "100.64.0.9"} {
		c := oneServer("http://ntfy.lan", "http://"+to)
		c.checks = append(c.checks, "http://nas.lan/")
		settledHouse(t, c, func(h *house) {
			h.config("UPDATE notification_channels SET last_success_at = NULL WHERE name = 'push.example.org'")
			died := time.Now()
			h.net.state(func(n *network) {
				n.dead["beat.example.com"], n.dead["198.51.100.30"], n.dead["vps"], n.dead["nas.lan"] = true, true, true, true
			})
			h.run(15 * time.Minute)
			if got := h.since(died, to, "nas.lan"); len(got) == 0 || got[0].at.Sub(died) > 4*time.Minute {
				h.t.Errorf("%s answers, but was told of the NAS: %+v; history %q", to, got, h.history())
			}
			if got := h.since(died, to, "vps stopped"); to == "push.example.org" && len(got) == 0 {
				h.t.Errorf("%s was delivered to, yet the hub calls itself offline: %q", to, h.history())
			}
		})
	}
}

func TestFR_HUB_05_ARY110_TailscaleServersOutsideProveTheReturnWhenTheHeartbeatDied(t *testing.T) {
	for name, c := range map[string]struct {
		again, clock time.Duration
	}{
		"nothing else":                     {},
		"the hub restarts just before":     {again: 14 * time.Minute},
		"the hub clock is set back by 7 h": {clock: -7 * time.Hour},
	} {
		t.Run(name, func(t *testing.T) {
			for phase := time.Duration(0); phase < time.Minute; phase += 5 * time.Second {
				settledHouse(t, servers("100.64.0.7", "100.64.0.9"), func(h *house) {
					h.run(phase)
					h.net.state(func(n *network) { n.down = true })
					h.run(4 * time.Minute)
					h.net.state(func(n *network) { n.dead["beat.example.com"] = true })
					if c.again > 0 {
						h.run(c.again - 4*time.Minute)
						h.halt()
						h.start()
					}
					h.run(15*time.Minute - max(c.again, 4*time.Minute))
					h.net.state(func(n *network) { n.down = false })
					h.wall.step.Store(int64(c.clock))
					h.run(2 * time.Minute)
					if history := h.history(); len(history) != 2 {
						h.t.Errorf("the line dropped at second %d and is back, history %q", int(phase.Seconds()), history)
					}
				})
			}
		})
	}
}

func TestFR_HUB_05_ARY110_ADeadSiteHasNotAnsweredBecauseTheHubWentOffline(t *testing.T) {
	settledHouse(t, usual(), func(h *house) {
		died := time.Now().Unix()
		h.net.state(func(n *network) { n.dead["site0.example.net"] = true })
		h.run(5 * time.Minute)
		h.net.state(func(n *network) { n.down = true })
		h.run(5 * time.Minute)
		list, err := witnesses(h.db, h.key)(h.t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range list {
			if w.Host == "site0.example.net" && (w.Answered > died || w.Failed < died) {
				t.Errorf("died at %d, answered at %d, failed at %d", died, w.Answered, w.Failed)
			}
		}
	})
}
