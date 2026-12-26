package backup

import (
	"context"
	"time"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const (
	onTime      = time.Hour
	overdue     = 24 * time.Hour
	maxAttempts = 3
)

func (s *Service) due(ctx context.Context) (bool, error) {
	plan, err := s.plan(ctx)
	if err != nil || !plan.Enabled || plan.SetupCompletedAt == 0 {
		return false, err
	}
	zone, err := time.LoadLocation(plan.Timezone)
	if err != nil {
		zone = time.UTC
	}
	at, err := time.Parse("15:04", plan.ScheduleTime)
	if err != nil {
		return false, err
	}
	now := s.clock.Now().In(zone)
	instant := func(days int) time.Time {
		y, m, d := now.Date()
		return time.Date(y, m, d+days, at.Hour(), at.Minute(), 0, 0, zone)
	}
	from, to := instant(0), instant(1)
	if from.After(now) {
		from, to = instant(-1), from
	}
	if setup := plan.SetupCompletedAt; setup > from.Unix() && setup <= now.Unix() {
		return false, nil
	}
	var done, attempts int
	if err := s.db.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		done, attempts, err = storeconfig.ScheduledBackups(ctx, tx, from.Unix(), to.Unix())
		return err
	}); err != nil || done > 0 || attempts >= maxAttempts {
		return false, err
	}
	since := now.Sub(time.Unix(plan.LastSuccessAt, 0))
	return now.Sub(from) <= onTime || since > overdue || since < -onTime, nil
}
