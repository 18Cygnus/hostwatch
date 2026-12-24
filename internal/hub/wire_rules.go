package hub

import (
	"net/http"

	"github.com/18cygnus/hostwatch/internal/alert"
	"github.com/18cygnus/hostwatch/internal/api"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func wireRules(db *sqlitex.DB, stream map[string]http.Handler, engine *alert.Engine, o Options) map[string]http.Handler {
	return api.RuleHandlers(db, stream["getStream"].(*api.Feed).Publish, engine, o.Clock, o.Log)
}
