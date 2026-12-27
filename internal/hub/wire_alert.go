package hub

import (
	"context"
	"net/http"
	"net/netip"
	"time"

	"github.com/18cygnus/hostwatch/internal/alert"
	"github.com/18cygnus/hostwatch/internal/api"
	"github.com/18cygnus/hostwatch/internal/ingest"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func wireAlert(ctx context.Context, db *sqlitex.DB, stream map[string]http.Handler, service *ingest.Service, silent func(netip.Addr, time.Duration, bool) (time.Duration, bool, bool), changed, beat func(), o Options) *alert.Engine {
	engine := alert.New(db, o.Clock, o.Timers, stream["getStream"].(*api.Feed).Publish, o.Log)
	engine.Notify, engine.Beat, engine.Silent, service.Alerts = changed, beat, silent, engine
	stream["getStream"].(*api.Feed).ShowForecasts(engine.FullIn)
	o.background.Go(func() { engine.Run(ctx) })
	return engine
}
