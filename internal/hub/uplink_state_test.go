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
		h.run(5 * time.Second)
	})
}

func TestFR_HUB_05_ARY110_AnOutageRightAfterTheClockWasSetBackIsNotEndedByOldAnswers(t *testing.T) {
	settledHouse(t, usual(), func(h *house) {
		h.wall.step.Store(int64(-5 * time.Minute))
		h.cut(10*time.Minute, nil)
		if incidents, history := h.incidents(), h.history(); len(incidents) > 0 || len(history) != 1 {
			h.t.Errorf("incidents %q, history %q", incidents, history)
		}
		h.run(5 * time.Second)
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
			h.run(5 * time.Second)
		})
	}
}
