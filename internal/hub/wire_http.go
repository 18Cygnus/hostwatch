package hub

import (
	"context"
	"errors"
	"net/http"
	"os"
	"time"

	"github.com/18cygnus/hostwatch/internal/agentapi"
	"github.com/18cygnus/hostwatch/internal/api"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/httpx"
	"github.com/18cygnus/hostwatch/internal/ingest"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

var newMux = api.Mux

func wireHTTP(ctx context.Context, db *sqlitex.DB, o Options) (http.Handler, error) {
	key, err := StartSecrets(ctx, db, o.Config.ConfigDir, o.Config.DataDir, os.LookupEnv)
	if err != nil {
		return nil, err
	}
	publicURL, err := storeconfig.PublicURL(ctx, db.Hostwatch.Reader)
	if err != nil {
		return nil, err
	}
	if o.Config.PublicURL != "" && publicURL != "" && o.Config.PublicURL != publicURL {
		o.Log.Warn("public_url in the configuration differs from the saved one; using the saved one")
	}
	accounts, users, account := wireAuth(db, o)
	service, err := ingest.New(ctx, db, clock.Real{}, o.Log)
	if err != nil {
		return nil, err
	}
	agents := agentapi.New(service, clock.Real{}, o.Log)
	setup, err := wireSetup(ctx, accounts, key, publicURL, o)
	if err != nil {
		return nil, err
	}
	stream, err := wireStream(ctx, db, accounts, key, o)
	if err != nil {
		return nil, err
	}
	routes := newMux(api.Config{Clock: clock.Real{}, Closing: ctx, Fallback: httpx.UI(o.UI, o.AppJS), Authorize: authorize(agents, users)},
		account, setup, stream, wireHosts(db, service, o), api.MetricsHandlers(db, clock.Real{}, o.Log),
		map[string]http.Handler{"getHealth": api.Health(o.Log, writersAlive(db))}, agents.Handlers())
	jobs := newJobs(db, clock.Real{}, o.Log)
	o.background.Go(func() { jobs.run(ctx) })
	return wrap(o, routes, currentPublicURL(ctx, db.Hostwatch, o.Log)), nil
}

func writersAlive(db *sqlitex.DB) func(context.Context) error {
	return func(context.Context) error {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		nothing := func(*sqlitex.Tx) error { return nil }
		return errors.Join(db.Hostwatch.Writer.Do(ctx, nothing), db.Metrics.Writer.Do(ctx, nothing))
	}
}
