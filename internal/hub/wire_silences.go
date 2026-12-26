package hub

import (
	"net/http"

	"github.com/18cygnus/hostwatch/internal/alert"
	"github.com/18cygnus/hostwatch/internal/alert/dispatch"
	"github.com/18cygnus/hostwatch/internal/api"
	"github.com/18cygnus/hostwatch/internal/auth"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func wireSilences(db *sqlitex.DB, accounts *auth.Service, engine *alert.Engine, dispatcher *dispatch.Dispatcher, o Options) map[string]http.Handler {
	return api.SilenceHandlers(db, accounts, func() {
		engine.Wake()
		dispatcher.Wake()
	}, o.Clock, o.Log)
}
