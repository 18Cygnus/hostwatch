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
	on              bool
	last, next, day time.Time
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
	hours, minutes, _ := strings.Cut(s.DigestTime, ":")
	hour, _ := strconv.Atoi(hours)
	minute, _ := strconv.Atoi(minutes)
	y, m, d := local.Date()
	digest := func(day int) time.Time { return clock.Wall(y, m, day, hour, minute, zone) }
	last, next := digest(d), digest(d+1)
	if last.After(now) {
		last, next = digest(d-1), last
	}
	return quietHours{on: s.QuietEnabled && on, last: last, next: next, day: clock.Wall(y, m, d, 0, 0, zone)}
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
