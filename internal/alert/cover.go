package alert

import (
	"context"
	"encoding/json/v2"
	"slices"
	"time"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const coverHistory = 24 * time.Hour

type window struct {
	Affects
	runs []Span
}

func windows(ctx context.Context, tx *sqlitex.Tx, since, now time.Time) (out []window, err error) {
	stored, err := storeconfig.Windows(ctx, tx, "", true)
	if err != nil || len(stored) == 0 {
		return nil, err
	}
	zone, err := HubZone(ctx, tx)
	if err != nil {
		return nil, err
	}
	for _, s := range stored {
		w := window{runs: runsBetween(s, since, now, zone)}
		if err := json.Unmarshal([]byte(s.Affects), &w.Affects); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, nil
}

func HubZone(ctx context.Context, tx *sqlitex.Tx) (*time.Location, error) {
	settings, err := storeconfig.ReadNotifySettings(ctx, tx)
	if err != nil {
		return nil, err
	}
	zone, err := time.LoadLocation(settings.Timezone)
	if err != nil {
		zone = time.UTC
	}
	return zone, nil
}

type cover struct {
	now                  time.Time
	silenced, maintained map[string][]Span
}

func covering(ctx context.Context, tx *sqlitex.Tx, now time.Time, incidentIDs []string) (cover, error) {
	c := cover{now, map[string][]Span{}, map[string][]Span{}}
	since := now.Add(-coverHistory)
	silences, err := storeconfig.SilencedSpans(ctx, tx, since.Unix(), now.Unix(), incidentIDs)
	if err != nil {
		return c, err
	}
	for _, s := range silences {
		c.silenced[s.IncidentID] = append(c.silenced[s.IncidentID], Span{time.Unix(s.From, 0), time.Unix(s.Until, 0)})
	}
	planned, err := windows(ctx, tx, since, now)
	if err != nil || len(planned) == 0 {
		return c, err
	}
	targets, err := storeconfig.Targets(ctx, tx, incidentIDs)
	for _, t := range targets {
		for _, w := range planned {
			if w.Rules.has(t.RuleID) && w.place(t.HostID, t.GroupID) {
				c.maintained[t.IncidentID] = append(c.maintained[t.IncidentID], w.runs...)
			}
		}
	}
	return c, err
}

func held(spans []Span, at time.Time) bool {
	return slices.ContainsFunc(spans, func(s Span) bool { return s.holds(at) })
}

func (c cover) covers(incidentID string, at time.Time) bool {
	current := !at.Before(c.now)
	return held(c.maintained[incidentID], at) || slices.ContainsFunc(c.silenced[incidentID], func(s Span) bool {
		return s.holds(at) || current && at.Before(s.To)
	})
}

type Silencer struct{}

func (Silencer) Load(ctx context.Context, tx *sqlitex.Tx, now time.Time, incidentIDs []string) (func(string, time.Time) bool, error) {
	c, err := covering(ctx, tx, now, incidentIDs)
	return c.covers, err
}

func Hold(ctx context.Context, tx *sqlitex.Tx, at time.Time, incidentIDs ...string) error {
	c, err := covering(ctx, tx, at, incidentIDs)
	if err != nil {
		return err
	}
	for _, id := range incidentIDs {
		if c.covers(id, at) {
			if err := storeconfig.HoldIncident(ctx, tx, id, at, false, true); err != nil {
				return err
			}
		}
	}
	return nil
}

func holdOpened(ctx context.Context, tx *sqlitex.Tx, at time.Time, incidentID string) error {
	c, err := covering(ctx, tx, at, []string{incidentID})
	if err == nil && held(c.maintained[incidentID], at) {
		err = storeconfig.MarkMaintenance(ctx, tx, incidentID)
	}
	if err == nil && c.covers(incidentID, at) {
		err = storeconfig.HoldIncident(ctx, tx, incidentID, at, false, false)
	}
	return err
}

func Uptime(ctx context.Context, tx *sqlitex.Tx, hostID, groupID string, at time.Time) (maintenance bool, err error) {
	planned, err := windows(ctx, tx, at, at)
	if err != nil || len(planned) == 0 {
		return false, err
	}
	checking, err := storeconfig.CheckRules(ctx, tx)
	return slices.ContainsFunc(planned, func(w window) bool {
		return held(w.runs, at) && w.place(hostID, groupID) && (w.Rules.All || slices.ContainsFunc(checking, w.Rules.has))
	}), err
}
