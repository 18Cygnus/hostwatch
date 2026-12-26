package hub

import (
	"context"
	"net/http"

	"github.com/18cygnus/hostwatch/internal/api"
	"github.com/18cygnus/hostwatch/internal/backup"
	"github.com/18cygnus/hostwatch/internal/netguard"
	"github.com/18cygnus/hostwatch/internal/secrets"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func upgradeBackup(o Options) func(context.Context, sqlitex.File) error {
	return func(ctx context.Context, db sqlitex.File) error {
		return backup.New(db, o.Config.DataDir, o.Clock, o.Log).PreUpgrade(ctx)
	}
}

func metricsBackup(o Options) func(context.Context, sqlitex.File) error {
	return func(ctx context.Context, db sqlitex.File) error {
		return backup.New(db, o.Config.DataDir, o.Clock, o.Log).PreMetrics(ctx)
	}
}

func wireBackup(ctx context.Context, db *sqlitex.DB, key secrets.Key, guard *netguard.Guard, stream map[string]http.Handler, o Options) *backup.Service {
	s := backup.New(db.Hostwatch, o.Config.DataDir, o.Clock, o.Log)
	s.Key, s.Outbound = key, guard
	publish := stream["getStream"].(*api.Feed).Publish
	s.Changed = func() { publish("hub.status_changed", struct{}{}) }
	o.background.Go(func() { s.Run(ctx, o.Timers) })
	return s
}
