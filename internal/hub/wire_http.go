package hub

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/18cygnus/hostwatch/internal/agentapi"
	"github.com/18cygnus/hostwatch/internal/alert"
	"github.com/18cygnus/hostwatch/internal/alert/dispatch"
	"github.com/18cygnus/hostwatch/internal/api"
	"github.com/18cygnus/hostwatch/internal/heartbeat"
	"github.com/18cygnus/hostwatch/internal/httpx"
	"github.com/18cygnus/hostwatch/internal/ingest"
	"github.com/18cygnus/hostwatch/internal/notify"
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
	service, err := ingest.New(ctx, db, o.Clock, o.Log)
	if err != nil {
		return nil, err
	}
	agents := agentapi.New(service, o.Clock, o.Log)
	setup, err := wireSetup(ctx, accounts, key, publicURL, o)
	if err != nil {
		return nil, err
	}
	guard, life := newGuard(db, o), newVitals(o.Timers)
	life.restless = startedOften(ctx, db, o.Clock.Now(), o.Log)
	pinger := &heartbeat.Sender{DB: db, Key: key, Client: guard, Health: life.health(db, o.Config.DataDir), Clock: o.Clock, Log: o.Log}
	stream, err := wireStream(ctx, db, accounts, account, key, guard, pinger.Held, life.stalling, o)
	if err != nil {
		return nil, err
	}
	publish := stream["getStream"].(*api.Feed).Publish
	pinger.Publish = publish
	backups := wireBackup(ctx, db, key, guard, stream, o)
	outbox := notify.NewOutbox(db, key, guard, publish, o.Clock, o.Log)
	internet, err := wireUplink(ctx, db, key, guard, publish, outbox.Wake, o)
	if err != nil {
		return nil, err
	}
	outbox.Blind, outbox.Reach, outbox.Unnamed = internet.Blind, internet.Reach, internet.Unnamed
	dispatcher := dispatch.New(db, o.Clock, alert.Silencer{}, outbox.Wake, publish, o.Log)
	outbox.Beat, dispatcher.Beat = life.beat(senderBeat), life.beat(dispatcherBeat)
	engine := wireAlert(ctx, db, stream, service, internet.Silent, dispatcher.Wake, life.beat(engineBeat), o)
	dispatcher.Firing, life.calm, life.steady = engine.Firing, engine.Calming, engine.Steady
	routes := newMux(api.Config{Clock: o.Clock, Closing: ctx, Fallback: httpx.UI(o.UI, o.AppJS), Authorize: authorize(agents, users)},
		account, setup, stream, wireHosts(db, service, engine, o), api.BackupHandlers(db, backups, key, guard, o.Config.ConfigDir, os.LookupEnv, publish, o.Clock, o.Log), wireRules(db, stream, engine, o),
		wireChannels(db, key, guard, stream, outbox.Wake, o),
		wireChecks(ctx, db, stream, guard, engine, internet, life.beat(checkBeat), o), wireIncidents(db, engine, o),
		wireSilences(db, engine, dispatcher, o),
		map[string]http.Handler{"getHealth": api.Health(o.Log, writersAlive(db))}, agents.Handlers())
	jobs := newJobs(db, o.Clock, o.Log, job{"disk_forecast", time.Minute, 10 * time.Second,
		func(ctx context.Context, _ pass) error { return engine.Forecast(ctx) }})
	o.background.Go(func() { jobs.run(ctx, o.Timers) })
	o.background.Go(func() { outbox.Run(ctx, o.Timers) })
	o.background.Go(func() { dispatcher.Run(ctx, o.Timers) })
	o.background.Go(func() { pinger.Run(ctx, o.Timers) })
	return wrap(o, routes, currentPublicURL(ctx, db.Hostwatch, o.Log)), nil
}

const healthBudget = 1900 * time.Millisecond

type writer interface {
	Do(context.Context, func(*sqlitex.Tx) error) error
}

func writersAlive(db *sqlitex.DB) func(context.Context) error {
	return func(context.Context) error {
		return answering(map[string]writer{"hostwatch.db": db.Hostwatch.Writer, "metrics.db": db.Metrics.Writer})
	}
}

func answering(writers map[string]writer) error {
	return within(healthBudget, writers, func(*sqlitex.Tx) error { return nil })
}

func within(budget time.Duration, writers map[string]writer, write func(*sqlitex.Tx) error) error {
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	names := slices.Sorted(maps.Keys(writers))
	errs := make([]error, len(names))
	var all sync.WaitGroup
	for i, name := range names {
		w := writers[name]
		all.Go(func() {
			done := make(chan error, 1)
			go func() { done <- w.Do(ctx, write) }()
			var err error
			select {
			case err = <-done:
			case <-ctx.Done():
				err = ctx.Err()
			}
			if err != nil {
				errs[i] = fmt.Errorf("%s: %w", name, err)
			}
		})
	}
	all.Wait()
	return errors.Join(errs...)
}
