package hub

import (
	"net/http"

	"github.com/18cygnus/hostwatch/internal/api"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func wireRules(db *sqlitex.DB, o Options) map[string]http.Handler {
	return api.RuleHandlers(db, o.Clock, o.Log)
}
