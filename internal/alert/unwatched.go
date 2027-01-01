package alert

import (
	"context"
	"time"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func (e *Engine) SetDiskAlerts(ctx context.Context, tx *sqlitex.Tx, hostID, mount string, on bool, userID, by string, at time.Time) (changed bool, closed []storeconfig.IncidentRef, err error) {
	if changed, err = storeconfig.SetDiskAlerts(ctx, tx, hostID, mount, on, userID, at.Unix()); err != nil || !changed {
		return false, nil, err
	}
	e.Reset(hostID + mountKey + mount)
	if on {
		return true, nil, nil
	}
	closed, err = storeconfig.CloseUnwatchedDisk(ctx, tx, hostID, mount, storeconfig.Closing{Reason: "out_of_scope", Event: "resolved",
		Text: "Closed because " + by + " turned off alerts for this disk", ActorUserID: userID, ActorLabel: by, At: at})
	for i := range closed {
		closed[i].Said = closed[i].Title + " closed. " + by + " turned off alerts for this disk."
	}
	return true, closed, err
}
