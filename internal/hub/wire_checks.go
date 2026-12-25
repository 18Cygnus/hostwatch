package hub

import (
	"context"
	"net/http"

	"github.com/18cygnus/hostwatch/internal/alert"
	"github.com/18cygnus/hostwatch/internal/api"
	"github.com/18cygnus/hostwatch/internal/check"
	"github.com/18cygnus/hostwatch/internal/netguard"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func wireChecks(ctx context.Context, db *sqlitex.DB, stream map[string]http.Handler, guard *netguard.Guard, engine *alert.Engine, beat func(), o Options) map[string]http.Handler {
	publish := stream["getStream"].(*api.Feed).Publish
	scheduler := check.NewScheduler(ctx, check.Options{DB: db, Probe: check.New(guard, o.Clock).Probe, Clock: o.Clock,
		Timers: o.Timers, Judge: engine, Beat: beat, Publish: publish, Log: o.Log, Slots: o.Config.CheckConcurrency})
	o.background.Go(func() { scheduler.Run(ctx) })
	return api.CheckHandlers(db, scheduler, guard, publish, engine, o.Clock, o.Log)
}
