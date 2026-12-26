package dispatch

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type quietHours struct {
	on                     bool
	last, next, day, until time.Time
}

func quietAt(s storeconfig.NotifySettings, now time.Time) quietHours {
	zone, err := time.LoadLocation(s.Timezone)
	if err != nil {
		zone = time.UTC
	}
	local := now.In(zone)
	at := local.Format("15:04")
	on := s.QuietStart <= at && at < s.QuietEnd
	if s.QuietStart > s.QuietEnd {
		on = at >= s.QuietStart || at < s.QuietEnd
	}
	y, m, d := local.Date()
	around := func(text string) (last, next time.Time) {
		hours, minutes, _ := strings.Cut(text, ":")
		hour, _ := strconv.Atoi(hours)
		minute, _ := strconv.Atoi(minutes)
		today := clock.Wall(y, m, d, hour, minute, zone)
		if today.After(now) {
			return clock.Wall(y, m, d-1, hour, minute, zone), today
		}
		return today, clock.Wall(y, m, d+1, hour, minute, zone)
	}
	last, next := around(s.DigestTime)
	_, until := around(s.QuietEnd)
	return quietHours{on: s.QuietEnabled && on, last: last, next: next, day: clock.Wall(y, m, d, 0, 0, zone), until: until}
}

func (d *Dispatcher) morning(ctx context.Context, p *pass) error {
	waiting := false
	for _, history := range p.history {
		waiting = waiting || slices.ContainsFunc(history, func(e storemetrics.Earlier) bool { return e.State == "held" })
	}
	if !waiting {
		return nil
	}
	return d.db.Metrics.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		released, err := storemetrics.ReleaseHeld(ctx, tx, p.quiet.last.Unix(), p.quiet.day.Unix())
		p.queued = p.queued || released > 0
		return err
	})
}
