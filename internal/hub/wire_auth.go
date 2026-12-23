package hub

import (
	"net/http"

	"github.com/18cygnus/hostwatch/internal/api"
	"github.com/18cygnus/hostwatch/internal/auth"
	"github.com/18cygnus/hostwatch/internal/httpx"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type authorizer = func(http.ResponseWriter, *http.Request, api.Route) (*http.Request, string, *httpx.Problem)

func wireAuth(db *sqlitex.DB, o Options) (*auth.Service, authorizer, map[string]http.Handler) {
	s := auth.New(db.Hostwatch, o.Clock, o.Log, httpx.FailureAudits(o.Clock))
	return s, api.Authorize(s, o.Clock, o.Log), api.AccountHandlers(s, o.Clock, o.Log)
}
