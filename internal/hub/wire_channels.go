package hub

import (
	"net/http"

	"github.com/18cygnus/hostwatch/internal/api"
	"github.com/18cygnus/hostwatch/internal/auth"
	"github.com/18cygnus/hostwatch/internal/netguard"
	"github.com/18cygnus/hostwatch/internal/secrets"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func wireChannels(db *sqlitex.DB, accounts *auth.Service, key secrets.Key, guard *netguard.Guard, stream map[string]http.Handler, retry func(), o Options) map[string]http.Handler {
	return api.ChannelHandlers(db, accounts, key, guard, stream["getStream"].(*api.Feed).Publish, retry, o.Clock, o.Log)
}
