package alert

import (
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
)

var presets = map[string]time.Duration{"1h": time.Hour, "4h": 4 * time.Hour, "tomorrow_0800": 0}

func MuteEnd(preset string, now time.Time, zone *time.Location) (time.Time, bool) {
	length, known := presets[preset]
	if length > 0 {
		return now.Add(length), true
	}
	y, m, d := now.In(zone).Date()
	return clock.Wall(y, m, d+1, 8, 0, zone), known
}
