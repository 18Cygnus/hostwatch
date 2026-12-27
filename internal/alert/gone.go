package alert

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/18cygnus/hostwatch/internal/proto"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/readmodel"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const (
	forgetAfter = 24 * time.Hour
	saveUnseen  = 10 * time.Minute
)

func (e *Engine) expireDisks(p *pass) {
	hosts := map[string]*readmodel.EngineHost{}
	for i := range p.view.Hosts {
		hosts[p.view.Hosts[i].ID] = &p.view.Hosts[i]
	}
	kept, back := map[string]time.Duration{}, false
	for _, i := range p.view.Incidents {
		_, rest, _ := strings.Cut(i.Key, "|host:")
		id, mount, ofDisk := strings.Cut(rest, mountKey)
		h := hosts[id]
		if _, covered := p.covered[i.Key]; !ofDisk || h == nil || !covered {
			continue
		}
		since := i.ID + "@" + strconv.FormatInt(p.view.Reopened[i.ID], 10)
		reporting := h.Latest != nil && e.online(h, p.now)
		if reporting && slices.ContainsFunc(e.hosts[id].disks, func(d proto.Disk) bool { return d.Mount == mount }) {
			back = back || e.unseen[since] > 0
			continue
		}
		unseen := e.unseen[since]
		if reporting {
			unseen += p.now - e.before
		}
		if unseen >= forgetAfter {
			err := e.letGo(p, pairKey{i.RuleID, id, mount}, i, mount)
			if err == nil {
				continue
			}
			e.failed(p.ctx, "alert of a gone disk not closed", err, "incident_id", i.ID)
		}
		kept[since] = unseen
	}
	e.unseen = kept
	if !back && p.now-e.unseenSaved < saveUnseen {
		return
	}
	e.unseenSaved = p.now
	if err := e.db.Metrics.Writer.Do(p.ctx, func(tx *sqlitex.Tx) error {
		return storemetrics.SaveDisksUnseen(p.ctx, tx, kept, p.wall.Unix())
	}); err != nil {
		e.failed(p.ctx, "time without a disk not stored", err)
	}
}

func (e *Engine) letGo(p *pass, key pairKey, i readmodel.EngineIncident, mount string) error {
	var closed []storeconfig.IncidentRef
	err := e.write(p.ctx, key, func(tx *sqlitex.Tx) (err error) {
		if i.Status == "resolved" {
			return storeconfig.ClearLatch(p.ctx, tx, i.Key)
		}
		closed, err = storeconfig.CloseGoneDisk(p.ctx, tx, i.ID, diskCalled(mount)+" has not been reported for 24 hours, "+storeconfig.ClosedUnreported, p.wall)
		return err
	})
	if err == nil && len(closed) > 0 {
		e.Closed(p.ctx, closed)
	}
	return err
}
