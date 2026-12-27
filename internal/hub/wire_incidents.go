package hub

import (
	"net/http"

	"github.com/18cygnus/hostwatch/internal/alert"
	"github.com/18cygnus/hostwatch/internal/api"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func wireIncidents(db *sqlitex.DB, engine *alert.Engine, o Options) map[string]http.Handler {
	return api.IncidentHandlers(db, engine, o.Clock, o.Log)
}
