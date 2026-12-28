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
