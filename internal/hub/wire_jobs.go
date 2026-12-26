package hub

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const (
	day      = 24 * time.Hour
	jobTick  = time.Second
	finalRun = time.Second
)

type pass struct {
	db  *sqlitex.DB
	now time.Time
	storeconfig.Retention
}

func (r pass) metrics() *sqlitex.Writer   { return r.db.Metrics.Writer }
func (r pass) hostwatch() *sqlitex.Writer { return r.db.Hostwatch.Writer }
func (r pass) ago(d time.Duration) int64  { return r.now.Add(-d).Unix() }
func (r pass) hours(n int64) int64        { return r.ago(time.Duration(n) * time.Hour) }
func (r pass) days(n int64) int64         { return r.ago(time.Duration(n) * day) }

type job struct {
	name      string
	every, at time.Duration
	do        func(context.Context, pass) error
}

var schedule = []job{
	{"rollup_1m", time.Minute, 5 * time.Second, rollupMinutes},
	{"rollup_1h", time.Hour, 2 * time.Minute, func(ctx context.Context, r pass) error {
		return errors.Join(
			storemetrics.RollupHours(ctx, r.metrics(), r.now.Unix(), r.days(r.MinuteRollupDays)),
			storemetrics.RollupChecks(ctx, r.metrics(), r.now.Unix(), r.days(r.CheckResultDays)))
	}},
	{"retention_raw", 10 * time.Minute, 0, func(ctx context.Context, r pass) error {
		return r.perHost(ctx, func(host string) error {
			return errors.Join(
				storemetrics.Samples.Prune(ctx, r.metrics(), host, r.hours(r.SampleHours)),
				storemetrics.DiskPoints.Prune(ctx, r.metrics(), host, r.hours(r.DiskPointHours)))
		})
	}},
	{"retention_hourly", time.Hour, 0, func(ctx context.Context, r pass) error {
		hosts, checks, err := storeconfig.IDs(ctx, r.db.Hostwatch.Reader)
		if err != nil {
			return err
		}
		for _, host := range hosts {
			err = errors.Join(err, storemetrics.MinuteRollups.Prune(ctx, r.metrics(), host, r.days(r.MinuteRollupDays)))
		}
		for _, check := range checks {
			err = errors.Join(err,
				storemetrics.CheckResults.Prune(ctx, r.metrics(), check, r.days(r.CheckResultDays)),
				storemetrics.CheckRollups.Prune(ctx, r.metrics(), check, r.days(r.CheckRollupDays)))
		}
		return errors.Join(err,
			storemetrics.Events.Prune(ctx, r.metrics(), "", r.days(r.EventDays)),
			storemetrics.Outbox.Prune(ctx, r.metrics(), "", r.days(7)))
	}},
	{"purge_auth", day, 3*time.Hour + 15*time.Minute, func(ctx context.Context, r pass) error {
		return storeconfig.PurgeAuth(ctx, r.hostwatch(), r.now.Unix())
	}},
	{"retention_audit", day, 3*time.Hour + 20*time.Minute, func(ctx context.Context, r pass) error {
		return storeconfig.PurgeAudit(ctx, r.hostwatch(), r.now.Unix(), r.AuditDays)
	}},
	{"retention_incidents", day, 3*time.Hour + 25*time.Minute, func(ctx context.Context, r pass) error {
		return storeconfig.PurgeIncidents(ctx, r.hostwatch(), r.now.Unix(), r.IncidentDays)
	}},
	{"retention_rollup_1h", day, 3*time.Hour + 30*time.Minute, func(ctx context.Context, r pass) error {
		return r.perHost(ctx, func(host string) error {
			return storemetrics.HourRollups.Prune(ctx, r.metrics(), host, r.days(r.HourRollupDays))
		})
	}},
	{"orphan_sweep", day, 3*time.Hour + 40*time.Minute, sweepOrphans},
	{"incremental_vacuum", day, 3*time.Hour + 50*time.Minute, func(ctx context.Context, r pass) error {
		return storemetrics.Vacuum(ctx, r.metrics())
	}},
	{"optimize", day, 4 * time.Hour, func(ctx context.Context, r pass) error { return optimize(ctx, r.db) }},
}

func rollupMinutes(ctx context.Context, r pass) error {
	return storemetrics.RollupMinutes(ctx, r.metrics(), r.now.Unix(), r.hours(r.SampleHours))
}

func (r pass) perHost(ctx context.Context, do func(string) error) error {
	hosts, _, err := storeconfig.IDs(ctx, r.db.Hostwatch.Reader)
	for _, host := range hosts {
		err = errors.Join(err, do(host))
	}
	return err
}

func sweepOrphans(ctx context.Context, r pass) error {
	hosts, checks, err := storemetrics.Owners(ctx, r.db.Metrics.Reader)
	if err != nil {
		return err
	}
	liveHosts, liveChecks, err := storeconfig.IDs(ctx, r.db.Hostwatch.Reader)
	if err != nil {
		return err
	}
	return storemetrics.Forget(ctx, r.metrics(), without(hosts, liveHosts), without(checks, liveChecks))
}

func without(ids, live []string) []string {
	alive := map[string]bool{}
	for _, id := range live {
		alive[id] = true
	}
	return slices.DeleteFunc(ids, func(id string) bool { return alive[id] })
}

func optimize(ctx context.Context, db *sqlitex.DB) error {
	return errors.Join(storemetrics.Optimize(ctx, db.Hostwatch.Writer), storemetrics.Optimize(ctx, db.Metrics.Writer))
}

type jobs struct {
	db       *sqlitex.DB
	clock    clock.Clock
	log      *slog.Logger
	due      map[string]time.Time
	schedule []job
}

func newJobs(db *sqlitex.DB, c clock.Clock, log *slog.Logger, more ...job) *jobs {
	return &jobs{db, c, log, map[string]time.Time{}, append(slices.Clone(schedule), more...)}
}

func (j *jobs) run(ctx context.Context, timers clock.Timers) {
	for ctx.Err() == nil {
		j.tick(ctx)
		select {
		case <-ctx.Done():
		case <-timers.After(jobTick):
		}
	}
	last, cancel := context.WithTimeout(context.Background(), finalRun)
	defer cancel()
	if err := optimize(last, j.db); err != nil {
		j.log.Warn("databases not optimized at shutdown", "error", err)
	}
}

func (j *jobs) tick(ctx context.Context) {
	now := j.clock.Now()
	for _, scheduled := range j.schedule {
		if due := j.due[scheduled.name]; now.Before(due) && due.Sub(now) <= scheduled.every+scheduled.every/24 || ctx.Err() != nil {
			continue
		}
		settings, err := storeconfig.ReadRetention(ctx, j.db.Hostwatch.Reader)
		zone, zoneErr := time.LoadLocation(settings.Timezone)
		if err == nil {
			err = scheduled.do(ctx, pass{j.db, now, settings})
		}
		if err == nil {
			err = storemetrics.JobRan(ctx, j.db.Metrics.Writer, scheduled.name, now.Unix())
		}
		if err != nil && ctx.Err() == nil {
			j.log.Error("background job failed", "job", scheduled.name, "error", err)
		}
		j.due[scheduled.name] = next(now.In(cmp.Or(zone, time.UTC)), scheduled.every, scheduled.at)
		if zoneErr != nil {
			j.log.Warn("unknown hub timezone, daily jobs follow UTC", "timezone", settings.Timezone)
		}
	}
}

func next(now time.Time, every, at time.Duration) time.Time {
	if every < day {
		due := now.Truncate(every).Add(at)
		if !due.After(now) {
			due = due.Add(every)
		}
		return due
	}
	y, m, d := now.Date()
	due := time.Date(y, m, d, 0, int(at/time.Minute), 0, 0, now.Location())
	if !due.After(now) {
		due = time.Date(y, m, d+1, 0, int(at/time.Minute), 0, 0, now.Location())
	}
	return due
}
