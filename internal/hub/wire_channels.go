package hub

import (
	"context"
	"net/http"

	"github.com/18cygnus/hostwatch/internal/api"
	"github.com/18cygnus/hostwatch/internal/auth"
	"github.com/18cygnus/hostwatch/internal/netguard"
	"github.com/18cygnus/hostwatch/internal/secrets"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func wireChannels(db *sqlitex.DB, accounts *auth.Service, key secrets.Key, stream map[string]http.Handler, o Options) map[string]http.Handler {
	guard := netguard.New(func() bool {
		allowed, err := storeconfig.AllowPrivateTargets(context.Background(), db.Hostwatch.Reader)
		if err != nil {
			o.Log.Warn("private targets stay blocked, the setting was not read", "error", err)
		}
		return allowed && err == nil
	})
	return api.ChannelHandlers(db, accounts, key, guard, stream["getStream"].(*api.Feed).Publish, o.Clock, o.Log)
}
