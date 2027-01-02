package dispatch

import (
	"context"
	"encoding/json/v2"
	"errors"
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
	return errors.Join(d.tell(ctx, p, storemetrics.LineOutage), d.tell(ctx, p, storemetrics.NamesOutage))
}

func (d *Dispatcher) tell(ctx context.Context, p *pass, key string) error {
	var waiting storemetrics.Outage
	if err := d.db.Metrics.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		waiting, err = storemetrics.ReadOutage(ctx, tx, key)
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
	return d.db.Metrics.Writer.Do(ctx, func(tx *sqlitex.Tx) error { return report(ctx, tx, p, key, channels) })
}

func report(ctx context.Context, tx *sqlitex.Tx, p *pass, key string, channels []string) error {
	outage, err := storemetrics.ReadOutage(ctx, tx, key)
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
		return storemetrics.SaveOutage(ctx, tx, key, storemetrics.Outage{Told: outage.Told}, now)
	case since >= 0 && since < toldEvery:
		return nil
	}
	payload, err := json.Marshal(outageMessage(p, key, outage))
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
	return storemetrics.SaveOutage(ctx, tx, key, storemetrics.Outage{Told: outage.Told}, now)
}

func outageMessage(p *pass, key string, o storemetrics.Outage) storemetrics.Message {
	title, unjudged := "The hub had no internet", "Servers and checks outside your network were not judged"
	if key == storemetrics.NamesOutage {
		title, unjudged = "The hub could not look up names", "Checks of names outside your network were not judged"
	}
	zone := p.Zone()
	from, to := time.Unix(o.Since, 0).In(zone), time.Unix(o.Back, 0).In(zone)
	layout := "15:04"
	if from.Format(time.DateOnly) != to.Format(time.DateOnly) {
		layout = "2 Jan 15:04"
	}
	lasted := clock.Short((time.Duration(o.Seconds) * time.Second).Truncate(time.Minute))
	said := fmt.Sprintf("%s from %s to %s (%s). %s in that time.", title, from.Format(layout), to.Format(layout), lasted, unjudged)
	if o.Times > 1 {
		said = fmt.Sprintf("%s %d times between %s and %s, %s in all. %s in those times.", title, o.Times, from.Format(layout), to.Format(layout), lasted, unjudged)
	}
	link := ""
	if p.PublicURL != "" {
		link = p.PublicURL + "/#/overview"
	}
	return storemetrics.Message{Event: storemetrics.Digest, Urgency: "today", Title: title, Note: said, Link: link}
}
