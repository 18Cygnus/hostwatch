package dispatch

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const (
	worthTelling = 3 * 60
	settledFor   = 2 * 60
	forgottenIn  = 10 * 60
	toldEvery    = 30 * 60
)

func (d *Dispatcher) outage(ctx context.Context, p *pass) error {
	var waiting storemetrics.Outage
	if err := d.db.Metrics.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		waiting, err = storemetrics.ReadOutage(ctx, tx)
		return err
	}); err != nil || waiting.Times == 0 || waiting.Cut != 0 {
		return err
	}
	var channels []string
	if err := d.db.Hostwatch.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		channels, err = storeconfig.AlertedChannels(ctx, tx)
		return err
	}); err != nil {
		return err
	}
	return d.db.Metrics.Writer.Do(ctx, func(tx *sqlitex.Tx) error { return report(ctx, tx, p, channels) })
}

func report(ctx context.Context, tx *sqlitex.Tx, p *pass, channels []string) error {
	outage, err := storemetrics.ReadOutage(ctx, tx)
	if err != nil {
		return err
	}
	now := p.now.Unix()
	age, since, short := now-outage.Back, now-outage.Told, outage.Seconds < worthTelling
	switch {
	case outage.Times == 0 || outage.Cut != 0 || age >= 0 && age < settledFor:
		return nil
	case short && age >= 0 && age < forgottenIn:
		return nil
	case short:
		return storemetrics.SaveOutage(ctx, tx, storemetrics.Outage{Told: outage.Told}, now)
	case since >= 0 && since < toldEvery:
		return nil
	}
	payload, err := json.Marshal(outageMessage(p, outage))
	if err != nil {
		return err
	}
	for _, channel := range channels {
		notice := storemetrics.Notice{Kind: string(storemetrics.Digest), ChannelID: channel, Payload: payload, Created: p.now, NotBefore: p.now}
		if p.quiet.on {
			notice.HoldUntil = p.quiet.next
		}
		if err := storemetrics.Enqueue(ctx, tx, notice); err != nil {
			return err
		}
		p.queued = true
	}
	if len(channels) > 0 {
		outage.Told = now
	}
	return storemetrics.SaveOutage(ctx, tx, storemetrics.Outage{Told: outage.Told}, now)
}

func outageMessage(p *pass, o storemetrics.Outage) storemetrics.Message {
	zone := p.Zone()
	from, to := time.Unix(o.Since, 0).In(zone), time.Unix(o.Back, 0).In(zone)
	layout := "15:04"
	if from.Format(time.DateOnly) != to.Format(time.DateOnly) {
		layout = "2 Jan 15:04"
	}
	said := fmt.Sprintf("The hub had no internet from %s to %s (%s). Servers and checks outside your network were not judged in that time.",
		from.Format(layout), to.Format(layout), clock.Short((time.Duration(o.Seconds) * time.Second).Truncate(time.Minute)))
	if o.Times > 1 {
		said = fmt.Sprintf("The hub had no internet %d times between %s and %s, %s in all. Servers and checks outside your network were not judged in those times.",
			o.Times, from.Format(layout), to.Format(layout), clock.Short((time.Duration(o.Seconds) * time.Second).Truncate(time.Minute)))
	}
	link := ""
	if p.PublicURL != "" {
		link = p.PublicURL + "/#/overview"
	}
	return storemetrics.Message{Event: storemetrics.Digest, Urgency: "today", Title: "The hub had no internet", Note: said, Link: link}
}
