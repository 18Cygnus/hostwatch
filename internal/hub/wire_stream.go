package hub

import (
	"context"
	"net/http"

	"github.com/18cygnus/hostwatch/internal/api"
	"github.com/18cygnus/hostwatch/internal/auth"
	"github.com/18cygnus/hostwatch/internal/netguard"
	"github.com/18cygnus/hostwatch/internal/secrets"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func wireStream(ctx context.Context, db *sqlitex.DB, accounts *auth.Service, account map[string]http.Handler, key secrets.Key, guard *netguard.Guard, held func() string, stalling func() bool, o Options) (map[string]http.Handler, error) {
	feed := api.NewFeed(db, accounts, o.Clock, o.Timers, o.Log)
	handlers := api.HubHandlers(db, accounts, key, guard, held, stalling, o.Clock, o.Log)
	handlers["getStream"] = feed
	handlers["updateHubSettings"] = feed.Announce(handlers["updateHubSettings"])
	account["updateMe"] = feed.Announce(account["updateMe"])
	run, err := feed.Start(ctx)
	if err == nil {
		o.background.Go(run)
	}
	return handlers, err
}
