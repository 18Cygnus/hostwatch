package api

import (
	"net/http"
	"time"

	"github.com/18cygnus/hostwatch/internal/proto"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/readmodel"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type diskAlerts struct {
	Mount  string `json:"mount"`
	Alerts bool   `json:"alerts"`
	Closed int    `json:"closed_incidents"`
}

func (v inventory) setDiskAlerts(w http.ResponseWriter, r *http.Request) error {
	var body notNull[struct {
		Mount  notNull[string] `json:"mount"`
		Alerts notNull[bool]   `json:"alerts"`
	}]
	if err := decode(r, &body); err != nil {
		return err
	}
	var missing invalid
	missing.require(body.value.Mount.value != nil, "mount", "required", "Required.")
	missing.require(body.value.Alerts.value != nil, "alerts", "required", "Required.")
	if err := missing.err(); err != nil {
		return err
	}
	ctx, id := r.Context(), r.PathValue("host_id")
	out := diskAlerts{Mount: *body.value.Mount.value, Alerts: *body.value.Alerts.value}
	if proto.FromFileManager(out.Mount) {
		return fieldRefused("mount", "invalid_format", "hostwatch does not alert about disks opened from the file manager.")
	}
	var known bool
	if err := v.read(r, func(tx *sqlitex.Tx) (err error) {
		if _, _, err = storeconfig.HostState(ctx, tx, id); err != nil {
			return err
		}
		if !out.Alerts {
			known, err = readmodel.KnowsDisk(ctx, tx, id, out.Mount)
		}
		return err
	}); err != nil {
		return err
	}
	if !out.Alerts && !known {
		return fieldRefused("mount", "invalid_format", "This host has not reported that disk.")
	}
	var closed []storeconfig.IncidentRef
	if err := v.write(ctx, func(tx *sqlitex.Tx, now time.Time) error {
		if _, _, err := storeconfig.HostState(ctx, tx, id); err != nil {
			return err
		}
		changed, refs, err := v.engine.SetDiskAlerts(ctx, tx, id, out.Mount, out.Alerts, principalOf(r).User.ID, actorName(r), now)
		if err != nil || !changed {
			return err
		}
		closed = refs
		out.Closed = len(closed)
		return audited(tx, r, now, "host.disk_alerts", "host", id, map[string]any{"mount": out.Mount, "alerts": out.Alerts, "incidents_closed": out.Closed})
	}); err != nil {
		return err
	}
	v.engine.Closed(ctx, closed)
	return respond(w, http.StatusOK, out)
}
