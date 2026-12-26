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
	on                            bool
	last, next, day, since, until time.Time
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
	since, _ := around(s.QuietStart)
	_, until := around(s.QuietEnd)
	return quietHours{on: s.QuietEnabled && on, last: last, next: next, day: clock.Wall(y, m, d, 0, 0, zone), since: since, until: until}
}

func (p *pass) missedDigest(incidentID string) bool {
	return slices.ContainsFunc(p.history[incidentID], func(e storemetrics.Earlier) bool {
		return e.Digest && e.State == "dropped" && e.CreatedAt >= p.quiet.since.Unix() && e.CreatedAt < p.quiet.last.Unix()
	})
}

func (d *Dispatcher) morning(ctx context.Context, p *pass) error {
	waiting := false
	for _, history := range p.history {
		waiting = waiting || slices.ContainsFunc(history, func(e storemetrics.Earlier) bool { return e.State == "held" })
	}
	if !waiting || p.Settling(p.now.Unix()) || p.quiet.on && p.quiet.last.Before(p.quiet.since) {
		return nil
	}
	return d.db.Metrics.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		released, err := storemetrics.ReleaseHeld(ctx, tx, p.now.Unix(), p.quiet.last.Unix(), p.quiet.day.Unix())
		p.queued = p.queued || released > 0
		return err
	})
}
