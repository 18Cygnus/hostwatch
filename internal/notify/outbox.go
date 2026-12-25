package notify

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/v2"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/secrets"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const (
	outboxTick    = time.Second
	sendTimeout   = 10 * time.Second
	recordTimeout = 3 * time.Second
	maxPerWindow  = 30
	window        = time.Minute
	maxNotBefore  = 24 * time.Hour
)

var retryDelays = []time.Duration{10 * time.Second, 30 * time.Second, 2 * time.Minute, 10 * time.Minute, 30 * time.Minute}

type Outbox struct {
	db      *sqlitex.DB
	key     secrets.Key
	client  Client
	publish func(string, any)
	clock   clock.Clock
	log     *slog.Logger

	wake    chan struct{}
	done    chan *delivery
	workers sync.WaitGroup
	lanes   map[string]*lane
	armed   map[attempt]*wait
	flying  int
	trouble clock.Tally
}

type attempt struct {
	id, at int64
	tries  int
}

type wait struct {
	over     time.Duration
	heldBack bool
}

type lane struct {
	sending    bool
	unrecorded *delivery
	sent       []time.Duration
}

type delivery struct {
	channel, name string
	sealed        []byte
	rows          []fate
	sent, summary bool
	noted, void   bool
	result        Result
	failure       error
}

type fate struct {
	storemetrics.Queued
	storemetrics.Settlement
}

type incidentChanged struct {
	IncidentID string  `json:"incident_id"`
	Change     string  `json:"change"`
	Status     string  `json:"status"`
	Severity   string  `json:"severity"`
	HostID     *string `json:"host_id"`
	CheckID    *string `json:"check_id"`
}

func NewOutbox(db *sqlitex.DB, key secrets.Key, client Client, publish func(string, any), c clock.Clock, log *slog.Logger) *Outbox {
	return &Outbox{db: db, key: key, client: client, publish: publish, clock: c, log: log,
		wake: make(chan struct{}, 1), done: make(chan *delivery), lanes: map[string]*lane{}}
}

func (o *Outbox) Wake() {
	select {
	case o.wake <- struct{}{}:
	default:
	}
}

func (o *Outbox) Run(ctx context.Context, timers clock.Timers) {
	o.recall(ctx, timers.Elapsed())
	var tick <-chan time.Time
	for ctx.Err() == nil {
		o.pass(ctx, timers.Elapsed())
		if tick == nil {
			tick = timers.After(outboxTick)
		}
		select {
		case <-ctx.Done():
		case <-o.wake:
		case <-tick:
			tick = nil
		case d := <-o.done:
			o.finish(ctx, d, timers.Elapsed())
		}
	}
	for o.flying > 0 {
		o.finish(ctx, <-o.done, timers.Elapsed())
	}
}

func (o *Outbox) lane(channelID string) *lane {
	if o.lanes[channelID] == nil {
		o.lanes[channelID] = &lane{}
	}
	return o.lanes[channelID]
}

func (o *Outbox) troubled(message string, err error) {
	if n := o.trouble.Add(o.clock.Now(), 1); n > 0 {
		o.log.Error(message, "error", err, "failures", n)
	}
}

func (o *Outbox) recall(ctx context.Context, elapsed time.Duration) {
	now := o.clock.Now()
	err := o.db.Metrics.Reader.Do(ctx, func(tx *sqlitex.Tx) error {
		recent, err := storemetrics.SentBetween(ctx, tx, now.Add(-window).Unix(), now.Unix())
		for channel, times := range recent {
			for _, at := range times {
				o.lane(channel).sent = append(o.lane(channel).sent, elapsed-max(0, now.Sub(time.Unix(at+1, 0))))
			}
		}
		return err
	})
	if err != nil && ctx.Err() == nil {
		o.troubled("recent notifications not read", err)
	}
}

type queue struct {
	channels []storeconfig.Channel
	subjects map[string]storeconfig.Subject
}

func (o *Outbox) pass(ctx context.Context, elapsed time.Duration) {
	for _, l := range o.lanes {
		if l.unrecorded != nil {
			o.record(ctx, l)
		}
	}
	var waiting []storemetrics.Queued
	if err := o.db.Metrics.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		waiting, err = storemetrics.Waiting(ctx, tx)
		return err
	}); err != nil {
		if ctx.Err() == nil {
			o.troubled("notification queue not read", err)
		}
		return
	}
	now := o.clock.Now().Unix()
	armed, rows, incidents := map[attempt]*wait{}, map[string][]storemetrics.Queued{}, []string{}
	for _, q := range waiting {
		key := attempt{q.ID, q.NextAttemptAt, q.Attempts}
		if armed[key] = o.armed[key]; armed[key] == nil {
			longest := int64(maxRetryAfter / time.Second)
			if q.Attempts == 0 {
				longest = min(q.NextAttemptAt-q.CreatedAt, int64(maxNotBefore/time.Second))
			}
			armed[key] = &wait{over: elapsed + time.Duration(min(q.NextAttemptAt-now, longest))*time.Second}
		}
		rows[q.ChannelID] = append(rows[q.ChannelID], q)
		if q.IncidentID != "" {
			incidents = append(incidents, q.IncidentID)
		}
	}
	o.armed = armed
	if len(waiting) == 0 {
		return
	}
	var state queue
	if err := o.db.Hostwatch.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		if state.channels, err = storeconfig.Channels(ctx, tx, ""); err != nil {
			return err
		}
		state.subjects, err = storeconfig.Subjects(ctx, tx, incidents)
		return err
	}); err != nil {
		if ctx.Err() == nil {
			o.troubled("notification queue not checked", err)
		}
		return
	}
	for channelID, queued := range rows {
		if l := o.lane(channelID); !l.sending && l.unrecorded == nil && ctx.Err() == nil {
			o.serve(ctx, l, channelID, queued, state, elapsed)
		}
	}
}

func (o *Outbox) serve(ctx context.Context, l *lane, channelID string, queued []storemetrics.Queued, state queue, elapsed time.Duration) {
	var channel storeconfig.Channel
	var config Config
	i := slices.IndexFunc(state.channels, func(c storeconfig.Channel) bool { return c.ID == channelID })
	if i >= 0 {
		channel = state.channels[i]
		if opened, readable := Open(o.key, channel.ID, channel.Type, channel.ConfigEnc); readable && !channel.NeedsReentry {
			config = opened
		}
	}
	dropped := &delivery{channel: channelID, name: channel.Name}
	var live []storemetrics.Queued
	for _, q := range queued {
		subject, exists := state.subjects[q.IncidentID]
		why := ""
		switch {
		case i < 0:
			why = "its channel was deleted"
		case q.Held:
			continue
		case !channel.Enabled:
			why = "the channel is turned off"
		case config == nil:
			why = "the channel needs its settings entered again"
		case q.IncidentID == "":
		case !exists:
			why = "the incident no longer exists"
		case q.Kind == string(Resolved):
			if !strings.Contains(subject.Told, channelID) {
				why = "no earlier message about this incident reached the channel"
			} else if subject.Status != "resolved" {
				why = "the incident was reopened"
			}
		case subject.Status == "resolved":
			why = "the incident was already resolved"
		case subject.Status == "ack" && q.Kind == string(Repeat):
			why = "the incident was acknowledged"
		}
		if why == "" {
			live = append(live, q)
		} else {
			dropped.rows = append(dropped.rows, fate{q, storemetrics.Settlement{State: "dropped", Reason: why, Attempts: q.Attempts, NextAttemptAt: q.NextAttemptAt}})
		}
	}
	if len(dropped.rows) > 0 {
		o.settle(ctx, l, dropped)
		return
	}
	now := o.clock.Now().Unix()
	waits := func(q storemetrics.Queued) *wait { return o.armed[attempt{q.ID, q.NextAttemptAt, q.Attempts}] }
	due := func(q storemetrics.Queued) bool { return q.NextAttemptAt <= now || waits(q).over <= elapsed }
	rank := func(q storemetrics.Queued) int { return min(q.Attempts, 1) + 2*q.Wakes }
	slices.SortStableFunc(live, func(a, b storemetrics.Queued) int {
		return cmp.Or(cmp.Compare(rank(b), rank(a)), cmp.Compare(a.NextAttemptAt, b.NextAttemptAt))
	})
	held := map[int]bool{}
	live = slices.DeleteFunc(live, func(q storemetrics.Queued) bool {
		held[q.Wakes] = held[q.Wakes] || q.Attempts > 0 && !due(q)
		return held[q.Wakes] || !due(q)
	})
	if len(live) == 0 {
		return
	}
	l.sent = slices.DeleteFunc(l.sent, func(at time.Duration) bool { return elapsed-at >= window })
	if len(l.sent) >= maxPerWindow {
		for _, q := range live {
			waits(q).heldBack = true
		}
		return
	}
	size := 1
	switch head := live[0]; {
	case head.Attempts > 0:
		for size < len(live) && live[size].Attempts == head.Attempts && live[size].Wakes == head.Wakes {
			size++
		}
	case waits(head).heldBack:
		for size < len(live) && live[size].Wakes == head.Wakes {
			size++
		}
	}
	o.send(ctx, l, channel, config, live[:size])
}

func (o *Outbox) send(ctx context.Context, l *lane, channel storeconfig.Channel, config Config, batch []storemetrics.Queued) {
	d := &delivery{channel: channel.ID, name: channel.Name, sealed: channel.ConfigEnc, sent: true, summary: len(batch) > 1}
	var messages []Message
	var link string
	err := o.db.Metrics.Reader.Do(ctx, func(tx *sqlitex.Tx) error {
		for _, q := range batch {
			payload, err := storemetrics.Payload(ctx, tx, q.ID)
			if err != nil {
				return err
			}
			var m Message
			if err := json.Unmarshal(payload, &m); err != nil {
				d.sent, d.summary = false, false
				d.rows = []fate{{q, storemetrics.Settlement{State: "failed", Reason: "the message cannot be read", Attempts: q.Attempts, NextAttemptAt: q.NextAttemptAt}}}
				return nil
			}
			messages = append(messages, m)
			d.rows = append(d.rows, fate{Queued: q})
		}
		return nil
	})
	if err == nil && d.summary {
		link, err = storeconfig.PublicURL(ctx, o.db.Hostwatch.Reader)
	}
	if err != nil {
		if ctx.Err() == nil {
			o.troubled("notification not read", err)
		}
		return
	}
	if !d.sent {
		o.settle(ctx, l, d)
		return
	}
	message := messages[0]
	if d.summary {
		message = summarize(batch, link)
	}
	l.sending = true
	o.flying++
	o.workers.Go(func() { o.deliver(ctx, config, message, d) })
}

func summarize(batch []storemetrics.Queued, link string) Message {
	out := Message{Event: Resolved, Urgency: "today", Link: link}
	if batch[0].Wakes == 1 {
		out.Urgency = "wake"
	}
	alerts := 0
	for _, q := range batch {
		if q.Kind != string(Resolved) {
			out.Event, alerts = Firing, alerts+1
		}
	}
	if alerts == 0 {
		alerts = len(batch)
	}
	noun := "alerts"
	if alerts == 1 {
		noun = "alert"
	}
	out.Title = fmt.Sprintf("%d more %s, open the dashboard", alerts, noun)
	return out
}

func (o *Outbox) deliver(ctx context.Context, config Config, message Message, d *delivery) {
	sending, cancel := context.WithTimeout(context.WithoutCancel(ctx), sendTimeout)
	defer cancel()
	d.result, d.failure = Send(sending, o.client, config, message)
	o.done <- d
}

func (o *Outbox) finish(ctx context.Context, d *delivery, elapsed time.Duration) {
	l := o.lanes[d.channel]
	l.sending, l.unrecorded, l.sent = false, d, append(l.sent, elapsed)
	o.flying--
	tried := 1
	for _, r := range d.rows {
		tried = max(tried, r.Queued.Attempts+1)
	}
	now := o.clock.Now().Unix()
	for i := range d.rows {
		s := storemetrics.Settlement{State: "sent", Attempts: tried, NextAttemptAt: d.rows[i].Queued.NextAttemptAt}
		if d.failure != nil {
			s.State, s.Reason = "failed", d.failure.Error()
			if !d.result.Final && tried <= len(retryDelays) {
				s.State, s.NextAttemptAt = "pending", now+int64(max(retryDelays[tried-1], d.result.RetryAfter)/time.Second)
			}
		}
		d.rows[i].Settlement = s
	}
	o.record(ctx, l)
}

func (o *Outbox) settle(ctx context.Context, l *lane, d *delivery) {
	l.unrecorded = d
	if o.record(ctx, l); l.unrecorded == nil {
		o.Wake()
	}
}

func (o *Outbox) record(ctx context.Context, l *lane) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
	defer cancel()
	d, now := l.unrecorded, o.clock.Now()
	var incidents []string
	for _, r := range d.rows {
		if r.IncidentID != "" {
			incidents = append(incidents, r.IncidentID)
		}
	}
	if !d.noted {
		if err := o.db.Hostwatch.Writer.Do(ctx, func(tx *sqlitex.Tx) error { return d.note(ctx, tx, now) }); err != nil {
			o.troubled("notification result not recorded", err)
			return
		}
		d.noted = true
	}
	if !d.void {
		if err := o.db.Metrics.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
			for _, r := range d.rows {
				if err := storemetrics.Settle(ctx, tx, r.ID, r.Settlement, now.Unix()); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			o.troubled("notification result not recorded", err)
			return
		}
	}
	l.unrecorded = nil
	if d.sent {
		o.publish("hub.status_changed", struct{}{})
	}
	var subjects map[string]storeconfig.Subject
	if err := o.db.Hostwatch.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		subjects, err = storeconfig.Subjects(ctx, tx, incidents)
		return err
	}); err != nil {
		o.troubled("incident changes not published", err)
		return
	}
	for _, id := range slices.Sorted(maps.Keys(subjects)) {
		s := subjects[id]
		o.publish("incident.changed", incidentChanged{id, "updated", s.Status, s.Severity, s.HostID, s.CheckID})
	}
}

func (d *delivery) note(ctx context.Context, tx *sqlitex.Tx, now time.Time) error {
	if d.sent {
		current, err := storeconfig.Channels(ctx, tx, d.channel)
		if err != nil {
			return err
		}
		switch {
		case len(current) == 0:
		case bytes.Equal(current[0].ConfigEnc, d.sealed):
			reason := ""
			if d.failure != nil {
				reason = d.failure.Error()
			}
			if err := storeconfig.RecordChannelDelivery(ctx, tx, d.channel, reason, now.Unix()); err != nil {
				return err
			}
		case d.failure != nil:
			d.void = true
			return nil
		}
	}
	for _, r := range d.rows {
		if r.IncidentID == "" {
			continue
		}
		event := storeconfig.DeliveryEvent{IncidentID: r.IncidentID, ChannelID: d.channel, Type: "note", At: now}
		switch r.State {
		case "sent":
			event.Type, event.Text = "notified", "Notified "+d.name
			if r.Kind == string(Repeat) {
				event.Type = "repeated"
			}
			if d.summary {
				event.Text = "Included in a summary sent to " + d.name + " (more than 30 messages in a minute)"
			}
			if err := storeconfig.CountNotification(ctx, tx, r.IncidentID, now.Unix()); err != nil {
				return err
			}
		case "pending":
			event.Text = fmt.Sprintf("Sending to %s failed (%s), next try in %s", d.name, r.Reason,
				duration(max(0, r.Settlement.NextAttemptAt-now.Unix())))
		case "failed":
			event.Type, event.Text = "notification_failed", fmt.Sprintf("Sending to %s failed (%s), gave up", d.name, r.Reason)
		case "dropped":
			event.Text = "Not sent: " + r.Reason
			if d.name != "" {
				event.Text = "Not sent to " + d.name + ": " + r.Reason
			}
		}
		if err := storeconfig.AddDeliveryEvent(ctx, tx, event); err != nil {
			return err
		}
	}
	return nil
}
