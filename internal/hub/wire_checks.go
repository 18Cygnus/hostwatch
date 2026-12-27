package hub

import (
	"context"
	"net/http"
	"time"

	"github.com/18cygnus/hostwatch/internal/alert"
	"github.com/18cygnus/hostwatch/internal/api"
	"github.com/18cygnus/hostwatch/internal/check"
	"github.com/18cygnus/hostwatch/internal/netguard"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/uplink"
)

func wireChecks(ctx context.Context, db *sqlitex.DB, stream map[string]http.Handler, guard *netguard.Guard, engine *alert.Engine, internet *uplink.Uplink, beat func(), o Options) map[string]http.Handler {
	publish := stream["getStream"].(*api.Feed).Publish
	scheduler := check.NewScheduler(ctx, check.Options{DB: db, Probe: check.New(guard, o.Clock).Probe, Clock: o.Clock,
		Timers: o.Timers, Judge: engine, Beat: beat, Publish: publish, Log: o.Log, Slots: o.Config.CheckConcurrency, Unreached: internet.Unreached, Judging: internet.Judging,
		InMaintenance: func(c storeconfig.Check, at time.Time) (planned bool) {
			err := db.Hostwatch.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
				planned, err = alert.Uptime(ctx, tx, c.HostID, c.GroupID, at)
				return err
			})
			if err != nil && ctx.Err() == nil {
				o.Log.Error("maintenance windows not read for a check", "check_id", c.ID, "error", err)
			}
			return planned
		}})
	o.background.Go(func() { scheduler.Run(ctx) })
	return api.CheckHandlers(db, scheduler, guard, publish, engine, o.Clock, o.Log)
}
