package agentapi

import (
	"io"
	"net/http"

	"github.com/18cygnus/hostwatch/deploy"
	"github.com/18cygnus/hostwatch/internal/httpx"
	"github.com/18cygnus/hostwatch/internal/version"
)

func (a *API) installScript(w http.ResponseWriter, r *http.Request) {
	publicURL, err := a.ingest.PublicURL(r.Context())
	if err != nil {
		a.log.Error("install script not served", "request_id", httpx.RequestID(r.Context()), "error", err)
		httpx.WriteProblem(w, r, httpx.Problem{Status: http.StatusInternalServerError, Code: "internal"})
		return
	}
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	io.WriteString(w, deploy.InstallScript(publicURL, version.Version))
}
