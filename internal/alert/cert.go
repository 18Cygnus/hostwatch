package alert

import (
	"fmt"
	"regexp"
	"time"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/readmodel"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const yearShownBeyond = 300 * 24 * time.Hour

func certTitle(notAfter *int64, daysLeft int, now time.Time, zone *time.Location) (suffix string, expired bool) {
	if notAfter == nil {
		if daysLeft < 0 {
			return " certificate has expired", true
		}
		return " certificate expires soon", false
	}
	at := time.Unix(*notAfter, 0).In(zone)
	verb, layout := " certificate expires ", "2 Jan"
	if expired = now.After(at); expired {
		verb = " certificate expired "
	}
	if at.Sub(now).Abs() > yearShownBeyond {
		layout += " 2006"
	}
	return verb + at.Format(layout), expired
}

func zoneOf(name string) *time.Location {
	zone, err := time.LoadLocation(name)
	if err != nil {
		return time.UTC
	}
	return zone
}

func certLede(name string, below int, expired bool) string {
	if expired {
		return "The TLS certificate of " + name + " has expired."
	}
	return fmt.Sprintf("The TLS certificate of %s has fewer than %d days left.", name, below)
}

var dated = regexp.MustCompile(` certificate expire[sd] \d{1,2} [A-Z][a-z]{2}( \d{4,})?$`)

func (e *Engine) redate(p *pass, key pairKey, notAfter *int64, below int, i readmodel.EngineIncident) error {
	if notAfter == nil || !dated.MatchString(i.Title) {
		return nil
	}
	suffix, expired := certTitle(notAfter, 0, p.wall, p.zone)
	title := fitted(i.CheckName, suffix)
	if title == i.Title {
		return nil
	}
	var status string
	var incident storeconfig.IncidentRef
	err := e.write(p.ctx, key, func(tx *sqlitex.Tx) (err error) {
		status, incident, err = storeconfig.RetitleIncident(p.ctx, tx, i.ID, i.Title, title, certLede(i.CheckName, below, expired))
		return err
	})
	if err == nil && status != "" {
		e.Changed("updated", status, incident)
	}
	return err
}
