package hub

import (
	"context"
	"net/http"
	"strings"

	"github.com/18cygnus/hostwatch/internal/agentapi"
	"github.com/18cygnus/hostwatch/internal/api"
	"github.com/18cygnus/hostwatch/internal/httpx"
	"github.com/18cygnus/hostwatch/internal/ingest"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func wireAgent(ctx context.Context, db *sqlitex.DB, o Options) (*agentapi.API, error) {
	service, err := ingest.New(ctx, db, o.clock(), o.Log)
	if err != nil {
		return nil, err
	}
	return agentapi.New(service, o.clock(), o.Log), nil
}

func authorize(agents *agentapi.API, users authorizer) authorizer {
	return func(w http.ResponseWriter, r *http.Request, rt api.Route) (*http.Request, string, *httpx.Problem) {
		if strings.HasPrefix(rt.Path, "/agent/") {
			return agents.Authorize(w, r, rt.MinRole)
		}
		return users(w, r, rt)
	}
}
