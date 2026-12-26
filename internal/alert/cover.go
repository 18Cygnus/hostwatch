package alert

import (
	"context"
	"time"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const coverHistory = 24 * time.Hour

type Silencer struct{}

func (Silencer) Load(ctx context.Context, tx *sqlitex.Tx, now time.Time, incidentIDs []string) (func(string, time.Time) bool, error) {
	spans, err := storeconfig.SilencedSpans(ctx, tx, now.Add(-coverHistory).Unix(), now.Unix(), incidentIDs)
	if err != nil {
		return nil, err
	}
	silenced := map[string][]storeconfig.Span{}
	for _, s := range spans {
		silenced[s.IncidentID] = append(silenced[s.IncidentID], s)
	}
	return func(incidentID string, at time.Time) bool {
		for _, s := range silenced[incidentID] {
			if at.Unix() < s.Until && (s.From <= at.Unix() || at.Unix() >= now.Unix()) {
				return true
			}
		}
		return false
	}, nil
}

func Hold(ctx context.Context, tx *sqlitex.Tx, at time.Time, incidentIDs ...string) error {
	covered, err := Silencer{}.Load(ctx, tx, at, incidentIDs)
	if err != nil {
		return err
	}
	for _, id := range incidentIDs {
		if covered(id, at) {
			if err := storeconfig.HoldIncident(ctx, tx, id, at); err != nil {
				return err
			}
		}
	}
	return nil
}
