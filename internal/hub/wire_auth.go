package hub

import (
	"net/http"

	"github.com/18cygnus/hostwatch/internal/api"
	"github.com/18cygnus/hostwatch/internal/auth"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/httpx"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type authorizer = func(http.ResponseWriter, *http.Request, api.Route) (*http.Request, string, *httpx.Problem)

func wireAuth(db *sqlitex.DB, o Options) (*auth.Service, authorizer, map[string]http.Handler) {
	s := auth.New(db.Hostwatch, clock.Real{}, o.Log, httpx.FailureAudits(clock.Real{}))
	return s, api.Authorize(s, clock.Real{}, o.Log), api.AccountHandlers(s, clock.Real{}, o.Log)
}
