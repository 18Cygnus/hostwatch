package api

import (
	"context"
	"net/http"

	"github.com/18cygnus/hostwatch/internal/heartbeat"
	"github.com/18cygnus/hostwatch/internal/secrets"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func (h hubAPI) testHeartbeat(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var sealed []byte
	var reentry bool
	if err := h.db.Hostwatch.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		sealed, reentry, err = storeconfig.HeartbeatURL(ctx, tx)
		return err
	}); err != nil {
		return err
	}
	if sealed == nil {
		return refuse(http.StatusConflict, "heartbeat_not_configured")
	}
	url, err := h.key.Open(secrets.HeartbeatURL(), sealed)
	if reentry || err != nil {
		return refuse(http.StatusConflict, "secret_needs_reentry")
	}
	if err := h.db.Hostwatch.Writer.Check(ctx); err != nil {
		return err
	}
	if quota := h.tests.Take("heartbeat"); !quota.OK {
		quota.SetHeaders(w.Header())
		return refusal{Status: http.StatusTooManyRequests, Code: "rate_limited",
			Detail: "The heartbeat was just tested several times. Wait before the next test."}
	}
	detached := h.db.Hostwatch.Writer.Unguarded(context.WithoutCancel(ctx))
	started := h.clock.Now()
	status, failure := heartbeat.Call(detached, h.guard, string(url))
	finished := h.clock.Now()
	result := testResult{OK: failure == nil, LatencyMS: finished.Sub(started).Milliseconds(), TestedAt: stamp(finished)}
	if status != 0 {
		result.HTTPStatus = &status
	}
	reason := ""
	if failure != nil {
		reason = failure.Error()
		result.Error = &reason
	}
	if err := h.db.Hostwatch.Writer.Do(detached, func(tx *sqlitex.Tx) error {
		return audited(tx, r, finished, "hub.heartbeat_test", "hub_settings", "", map[string]any{"ok": result.OK, "error": reason})
	}); err != nil {
		return err
	}
	return respond(w, http.StatusOK, result)
}
