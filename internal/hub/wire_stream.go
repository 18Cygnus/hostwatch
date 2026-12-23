package hub

import (
	"context"
	"net/http"

	"github.com/18cygnus/hostwatch/internal/api"
	"github.com/18cygnus/hostwatch/internal/auth"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/secrets"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func wireStream(ctx context.Context, db *sqlitex.DB, accounts *auth.Service, key secrets.Key, o Options) (map[string]http.Handler, error) {
	feed := api.NewFeed(db, accounts, clock.Real{}, o.Log)
	handlers := api.HubHandlers(db, accounts, key, clock.Real{}, o.Log)
	handlers["getStream"] = feed
	run, err := feed.Start(ctx)
	if err == nil {
		o.background.Go(run)
	}
	return handlers, err
}
