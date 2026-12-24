package hub

import (
	"context"
	"net/http"

	"github.com/18cygnus/hostwatch/internal/api"
	"github.com/18cygnus/hostwatch/internal/check"
	"github.com/18cygnus/hostwatch/internal/netguard"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func wireChecks(ctx context.Context, db *sqlitex.DB, stream map[string]http.Handler, o Options) map[string]http.Handler {
	publish := stream["getStream"].(*api.Feed).Publish
	guard := netguard.New(func() bool {
		allowed, err := storeconfig.AllowPrivateTargets(ctx, db.Hostwatch.Reader)
		return allowed && err == nil
	})
	scheduler := check.NewScheduler(ctx, check.Options{DB: db, Probe: check.New(guard, o.Clock).Probe, Clock: o.Clock,
		Timers: o.Timers, Publish: publish, Log: o.Log, Slots: o.Config.CheckConcurrency})
	o.background.Go(func() { scheduler.Run(ctx) })
	return api.CheckHandlers(db, scheduler, guard, publish, o.Clock, o.Log)
}
