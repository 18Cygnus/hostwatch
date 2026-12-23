package hub

import (
	"net/http"

	"github.com/18cygnus/hostwatch/internal/api"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/ingest"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func wireHosts(db *sqlitex.DB, s *ingest.Service, o Options) map[string]http.Handler {
	return api.InventoryHandlers(db, s, nil, clock.Real{}, o.Log)
}
