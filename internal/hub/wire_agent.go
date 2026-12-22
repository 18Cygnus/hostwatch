package hub

import (
	"net/http"
	"strings"

	"github.com/18cygnus/hostwatch/internal/agentapi"
	"github.com/18cygnus/hostwatch/internal/api"
	"github.com/18cygnus/hostwatch/internal/httpx"
)

func authorize(agents *agentapi.API, users authorizer) authorizer {
	return func(w http.ResponseWriter, r *http.Request, rt api.Route) (*http.Request, string, *httpx.Problem) {
		if strings.HasPrefix(rt.Path, "/agent/") {
			return agents.Authorize(w, r, rt.MinRole)
		}
		return users(w, r, rt)
	}
}
