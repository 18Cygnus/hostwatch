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
	closed, err = storeconfig.CloseUnwatchedDisk(ctx, tx, hostID, mount, storeconfig.Closing{ActorUserID: userID, ActorLabel: by, At: at})
	return true, closed, err
}
