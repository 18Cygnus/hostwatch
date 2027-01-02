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
	"github.com/18cygnus/hostwatch/internal/netguard"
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
	maxInterval   = 24 * time.Hour
	maxRows       = 1000
	probeGap      = 10 * time.Second
	wedgedAfter   = 2 * sendTimeout
	hubMayBeDown  = "All outside checks are failing. The hub's own connection may be down."
)

var cancellations = []string{storeconfig.Acknowledged, storeconfig.DiskOff, storeconfig.RuleOff}

var nouns = map[Event]string{Firing: "Alert", Repeat: "Reminder", Resolved: "Recovery", MuteExpired: "Mute ended message"}

const morning = "the quiet hours digest"

var retryDelays = []time.Duration{10 * time.Second, 30 * time.Second, 2 * time.Minute, 10 * time.Minute, 30 * time.Minute}

type Outbox struct {
	Beat    func()
	Blind   func() (failing int)
	Reach   func(target string) (held bool, again time.Duration)
	Unnamed func(target string) bool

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
	faults  int
}

type attempt struct {
	id, at int64
	tries  int
}

type wait struct {
	over            time.Duration
	heldBack, known bool
}

type lane struct {
	name       string
	sending    bool
	since      time.Duration
	unrecorded *delivery
	sent       []time.Duration
	grouped    map[slot]time.Duration
	quiet      time.Duration
	answered   time.Duration
	nudged     bool
	rush       bool
	tested     int64
	unnamed    map[string]bool
}

type slot struct {
	group string
	wakes int
}

func (l *lane) told(q storemetrics.Queued, at time.Duration) {
	if q.GroupKey == "" || q.GroupKey == storemetrics.Hostless || q.Kind == string(Resolved) || q.Digest {
		return
	}
	for wakes := range q.Wakes + 1 {
		key := slot{q.GroupKey, wakes}
		if last, told := l.grouped[key]; !told || at > last {
			l.grouped[key] = at
		}
	}
}

type delivery struct {
	channel, name string
	sealed        []byte
	rows          []fate
	early         bool
	sent, summary bool
	digest        bool
	read          int64
	noted, void   bool
	forgive       *storeconfig.Channel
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
	return &Outbox{Beat: func() {}, Blind: func() int { return maxRows }, Reach: func(string) (bool, time.Duration) { return false, 0 },
		Unnamed: func(string) bool { return false }, db: db, key: key, client: client, publish: publish, clock: c, log: log,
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
		o.lanes[channelID] = &lane{grouped: map[slot]time.Duration{}, unnamed: map[string]bool{}}
	}
	return o.lanes[channelID]
}

func (o *Outbox) wedged(elapsed time.Duration) bool {
	for _, l := range o.lanes {
		if l.sending && elapsed-l.since > wedgedAfter {
			return true
		}
	}
	return false
}

func (o *Outbox) troubled(message string, err error) {
	o.faults++
	if n := o.trouble.Add(o.clock.Now(), 1); n > 0 {
		o.log.Error(message, "error", err, "failures", n)
	}
}

func (o *Outbox) recall(ctx context.Context, elapsed time.Duration) {
	now := o.clock.Now()
	then := func(at int64) time.Duration { return elapsed - max(0, now.Sub(time.Unix(at+1, 0))) }
	err := o.db.Metrics.Reader.Do(ctx, func(tx *sqlitex.Tx) error {
		recent, err := storemetrics.SentBetween(ctx, tx, now.Add(-window).Unix(), now.Unix())
		if err != nil {
			return err
		}
		for channel, times := range recent {
			for _, at := range times {
				o.lane(channel).sent = append(o.lane(channel).sent, then(at))
			}
		}
		groups, err := storemetrics.GroupsSent(ctx, tx, now.Add(-maxInterval).Unix(), now.Unix())
		for _, g := range groups {
			o.lane(g.ChannelID).told(storemetrics.Queued{GroupKey: g.GroupKey, Wakes: g.Wakes}, then(g.At))
		}
		return err
	})
	if err != nil && ctx.Err() == nil {
		o.troubled("recent notifications not read", err)
	}
}

type queue struct {
	storeconfig.NotifySettings
	read     int64
	channels []storeconfig.Channel
	subjects map[string]storeconfig.Subject
	settling bool
	hushed   bool
}

func (o *Outbox) pass(ctx context.Context, elapsed time.Duration) {
	faults := o.faults
	o.serveDue(ctx, elapsed)
	if o.faults == faults && !o.wedged(elapsed) {
		o.Beat()
	}
}

func (o *Outbox) serveDue(ctx context.Context, elapsed time.Duration) {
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
	state := queue{read: now}
	if err := o.db.Hostwatch.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		if state.channels, err = storeconfig.Channels(ctx, tx, ""); err != nil {
			return err
		}
		if state.NotifySettings, err = storeconfig.ReadNotifySettings(ctx, tx); err != nil {
			return err
		}
		state.settling, state.hushed = state.Settling(now), state.Hushed(o.clock.Now())
		state.subjects, err = storeconfig.Subjects(ctx, tx, o.clock.Now(), incidents)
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
		l.name = channel.Name
		if channel.LastTestOK != nil && *channel.LastTestOK && channel.LastTestAt != l.tested {
			l.quiet, l.tested = min(l.quiet, elapsed), channel.LastTestAt
		}
		if opened, readable := Open(o.key, channel.ID, channel.Type, channel.ConfigEnc); readable && !channel.NeedsReentry {
			config = opened
		}
	}
	dropped := &delivery{channel: channelID, name: l.name}
	var live []storemetrics.Queued
	again := false
	unmuted := map[string]int64{}
	for _, q := range queued {
		unmuted[q.IncidentID] = max(unmuted[q.IncidentID], q.HeldSince)
	}
	for _, q := range queued {
		subject, exists := state.subjects[q.IncidentID]
		why := ""
		switch {
		case i < 0:
			why = "its channel was deleted"
		case subject.Acked && q.Kind != string(Resolved) && !q.Digest:
			why = storeconfig.Acknowledged
		case q.Held && (q.Kind == string(Resolved) || q.HeldSince >= unmuted[q.IncidentID] && (subject.HeldSince == 0 || q.HeldSince == subject.HeldSince)):
			continue
		case !channel.Enabled:
			why = "the channel is turned off"
		case config == nil:
			why = "the channel needs its settings entered again"
		case q.IncidentID == "":
		case !exists:
			why = "the incident no longer exists"
		case subject.Unwatched:
			why = storeconfig.DiskOff
		case subject.Reason == "rule_disabled":
			why = storeconfig.RuleOff
		case subject.RuleKnown && subject.Urgency == "log":
			why = "the rule no longer sends notifications"
		case subject.RuleKnown && !strings.Contains(subject.Bound, channelID):
			why = "the rule no longer uses this channel"
		case q.Kind == string(Resolved) && subject.RuleKnown && !subject.NotifyOnClear:
			why = "recovery messages are turned off for the rule"
		case q.Kind == string(Resolved):
			if !strings.Contains(subject.Told, channelID) {
				why = "no earlier message about this incident reached the channel"
			} else if subject.Reason != "recovered" && subject.Gone == "" {
				why = storemetrics.Reopened
			} else if subject.NotifiedAt <= state.RestoredAt && state.Settling(subject.ResolvedAt) {
				why = "it recovered while the hub settled after a restore"
			}
		case subject.HeldSince != 0 && q.HeldSince != subject.HeldSince:
			why = "the alert is muted"
		case q.HeldSince < unmuted[q.IncidentID]:
			why = "the alert was muted meanwhile"
		case subject.Status == "resolved" && !q.Digest:
			why = "the incident was already resolved"
		case subject.RuleKnown && !subject.Reminds && q.Kind == string(Repeat):
			why = "reminders are turned off for the rule"
		}
		switch {
		case why == "" && state.hushed && q.Digest:
			again = true
		case why == "" && state.settling && (q.Digest || q.Kind != string(Resolved) && (q.Kind != string(Firing) || subject.Kind == "host_offline")):
		case why == "":
			live = append(live, q)
		default:
			dropped.rows = append(dropped.rows, unsent(q, why))
		}
	}
	if again {
		if err := o.db.Metrics.Writer.Do(ctx, func(tx *sqlitex.Tx) error { return storemetrics.HoldAgain(ctx, tx, channelID) }); err != nil {
			o.troubled("notification digest not held back", err)
		}
	}
	if len(dropped.rows) > 0 {
		o.settle(ctx, l, dropped)
		return
	}
	if config != nil {
		_, to := config.Destination()
		held, again := o.Reach(to)
		if held {
			if o.Unnamed(to) {
				o.sayUnnamed(ctx, l, channel, to, live, state, elapsed)
			}
			return
		}
		if again > l.answered {
			l.answered, l.nudged = again, true
		}
	}
	now := o.clock.Now().Unix()
	waits := func(q storemetrics.Queued) *wait { return o.armed[attempt{q.ID, q.NextAttemptAt, q.Attempts}] }
	natural := func(q storemetrics.Queued) bool { return q.NextAttemptAt <= now || waits(q).over <= elapsed }
	due := func(q storemetrics.Queued) bool {
		if q.Attempts == 0 && q.GroupKey != "" && q.Kind != string(Resolved) && !q.Digest {
			if last, told := l.grouped[slot{q.GroupKey, q.Wakes}]; told && elapsed-last < state.GroupInterval {
				return false
			}
		}
		return natural(q) || q.Attempts > 0 && (l.rush && q.Wakes == 1 || l.nudged)
	}
	fresh := func(q storemetrics.Queued) bool { return q.Wakes == 1 && q.Attempts == 0 && due(q) }
	if l.quiet > 0 && elapsed >= l.quiet && slices.ContainsFunc(live, func(q storemetrics.Queued) bool { return fresh(q) && !waits(q).known }) {
		l.rush = true
	}
	rank := func(q storemetrics.Queued) int { return min(q.Attempts, 1) + 2*q.Wakes }
	slices.SortStableFunc(live, func(a, b storemetrics.Queued) int {
		return cmp.Or(cmp.Compare(rank(b), rank(a)), cmp.Compare(a.NextAttemptAt, b.NextAttemptAt))
	})
	all, held := slices.Clone(live), map[int]bool{}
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
	head, from, belongs := live[0], live, func(storemetrics.Queued) bool { return false }
	switch {
	case head.Digest:
		from, belongs = all, func(q storemetrics.Queued) bool { return q.Attempts == head.Attempts }
	case head.Attempts > 0:
		belongs = func(q storemetrics.Queued) bool {
			together := head.GroupKey != "" && q.GroupKey == head.GroupKey && q.NextAttemptAt == head.NextAttemptAt
			return q.Attempts == head.Attempts && (q.Wakes == head.Wakes || together)
		}
	case waits(head).heldBack:
		belongs = func(q storemetrics.Queued) bool { return q.Wakes == head.Wakes }
	case head.GroupKey != "":
		from, belongs = all, func(q storemetrics.Queued) bool {
			return q.Attempts == 0 && q.GroupKey == head.GroupKey && !held[q.Wakes]
		}
	}
	batch := []storemetrics.Queued{head}
	for _, q := range from {
		mixed := head.GroupKey != "" && q.GroupKey == head.GroupKey && (q.Kind == string(Resolved)) != (head.Kind == string(Resolved))
		alone := q.IncidentID == "" || head.IncidentID == ""
		if q.ID != head.ID && q.Digest == head.Digest && (q.Digest || len(batch) < maxRows && !mixed && !alone) && belongs(q) {
			batch = append(batch, q)
		}
	}
	news := func(q storemetrics.Queued) bool {
		return q.Kind == string(Resolved) || !state.subjects[q.IncidentID].Acked
	}
	if !slices.ContainsFunc(batch, news) {
		for _, q := range batch {
			dropped.rows = append(dropped.rows, unsent(q, storeconfig.Acknowledged))
		}
		o.settle(ctx, l, dropped)
		return
	}
	for _, q := range all {
		if head.Wakes == 1 && fresh(q) {
			waits(q).known = true
		}
	}
	note, failing := "", map[string]bool{}
	for _, q := range batch {
		if s := state.subjects[q.IncidentID]; q.Kind == string(Firing) && s.Kind == "check_failing" && s.CheckID != nil {
			failing[*s.CheckID] = true
		}
	}
	if len(failing) >= 3 && o.Blind() >= 3 {
		note = hubMayBeDown
	}
	o.send(ctx, l, channel, config, !natural(head), note, batch, state, elapsed)
}

func (o *Outbox) sayUnnamed(ctx context.Context, l *lane, channel storeconfig.Channel, to string, waiting []storemetrics.Queued,
	state queue, elapsed time.Duration) {
	where, now := netguard.HostOf(to), o.clock.Now()
	if channel.Type == "webhook" {
		where = "its address"
	}
	for _, q := range waiting {
		subject, known := state.subjects[q.IncidentID]
		if !known || l.unnamed[q.IncidentID] || q.NextAttemptAt > now.Unix() && o.armed[attempt{q.ID, q.NextAttemptAt, q.Attempts}].over > elapsed {
			continue
		}
		event := storeconfig.DeliveryEvent{IncidentID: q.IncidentID, ChannelID: channel.ID, Type: "note", At: now,
			Text: nouns[Event(q.Kind)] + " to " + channel.Name + " waits for the DNS of " + where}
		added := false
		if err := o.db.Hostwatch.Writer.Do(ctx, func(tx *sqlitex.Tx) (err error) {
			added, err = storeconfig.AddWaitingEvent(ctx, tx, event)
			return err
		}); err != nil {
			o.troubled("waiting notification not recorded", err)
			return
		}
		l.unnamed[q.IncidentID] = true
		if added {
			o.publish("incident.changed", incidentChanged{q.IncidentID, "updated", subject.Status, subject.Severity, subject.HostID, subject.CheckID})
		}
	}
}

func unsent(q storemetrics.Queued, why string) fate {
	return fate{q, storemetrics.Settlement{State: "dropped", Reason: why, Attempts: q.Attempts, NextAttemptAt: q.NextAttemptAt}}
}

func (o *Outbox) send(ctx context.Context, l *lane, channel storeconfig.Channel, config Config, early bool, note string, batch []storemetrics.Queued,
	state queue, elapsed time.Duration) {
	d := &delivery{channel: channel.ID, name: channel.Name, sealed: channel.ConfigEnc, sent: true, early: early, digest: batch[0].Digest, read: state.read,
		summary: !batch[0].Digest && (slices.ContainsFunc(batch, func(q storemetrics.Queued) bool { return q.GroupKey != batch[0].GroupKey }) ||
			len(batch) > 1 && batch[0].GroupKey == "")}
	var messages []Message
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
			if m.Event != Resolved && m.Event != Firing {
				for i := range m.Alerts {
					m.Alerts[i].Seconds += max(0, o.clock.Now().Unix()-q.CreatedAt)
				}
			}
			messages = append(messages, m)
			d.rows = append(d.rows, fate{Queued: q})
		}
		return nil
	})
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
	switch {
	case d.digest:
		message = overnight(messages, d.rows, state, o.clock.Now().Unix())
	case len(messages) > 1:
		message = together(messages, d.summary)
	}
	message.Note = cmp.Or(note, message.Note)
	l.sending, l.since = true, elapsed
	o.flying++
	o.workers.Go(func() { o.deliver(ctx, config, message, d) })
}

func overnight(messages []Message, rows []fate, state queue, now int64) Message {
	out := Message{Event: Digest, Urgency: "today"}
	const broken, seen, recovered, closed = 0, 1, 2, 3
	var found [4][]Alert
	var notices []string
	var alone Message
	listed := map[string]bool{}
	for i, m := range messages {
		incident := rows[i].IncidentID
		if incident == "" {
			notices, alone = append(notices, m.Note), m
			continue
		}
		out.Link = cmp.Or(out.Link, m.Link[:max(0, strings.LastIndex(m.Link, "/"))])
		if listed[incident] {
			continue
		}
		listed[incident] = true
		s := state.subjects[incident]
		for _, a := range m.Alerts {
			began, fate := cmp.Or(s.Began, s.Since), broken
			since, until, verb := began, now, "Since "
			if s.Status == "resolved" {
				fate, since, until, verb = closed, s.ResolvedAt, s.ResolvedAt, "Closed "
			}
			if s.Status == "resolved" && s.Reason == "recovered" && s.Eased == "" {
				fate, verb = recovered, "Recovered "
			}
			a.Title, a.When, a.Link, a.Runbook = s.Headline(fate != broken), verb+state.Stamp(since), m.Link, ""
			a.Value, a.Threshold, a.Seconds = "", "", max(0, until-began)
			a.Recovered, a.SinceOpened = fate == recovered, fate == recovered && s.Began == 0
			a.Detail = s.StillTrue(a.Detail)
			if fate != broken {
				a.Detail = cmp.Or(s.Gone, s.Eased)
			}
			a.Acknowledged = s.Acked
			if s.Acked && fate == broken {
				fate = seen
			}
			found[fate] = append(found[fate], a)
		}
	}
	out.Note = strings.Join(notices, "\n\n")
	if len(listed) == 0 {
		alone.Note = out.Note
		return alone
	}
	out.Alerts = slices.Concat(found[:]...)
	out.Title = digestTitle(len(found[broken]), len(found[seen]), len(found[recovered]), len(found[closed]))
	return out
}

func digestTitle(broken, seen, recovered, closed int) string {
	switch {
	case broken+seen+closed == 0 && recovered == 1:
		return "The overnight alert recovered"
	case broken+seen+closed == 0:
		return fmt.Sprintf("All %d overnight alerts recovered", recovered)
	case broken+seen+recovered == 0 && closed == 1:
		return "Closed: 1 alert"
	case broken+seen+recovered == 0:
		return fmt.Sprintf("Closed: %d alerts", closed)
	}
	var said []string
	if broken == 1 {
		said = append(said, "1 still needs attention")
	} else if broken > 1 {
		said = append(said, fmt.Sprintf("%d still need attention", broken))
	}
	if seen > 0 {
		said = append(said, fmt.Sprintf("%d acknowledged", seen))
	}
	if recovered > 0 {
		said = append(said, fmt.Sprintf("%d recovered", recovered))
	}
	if closed > 0 {
		said = append(said, fmt.Sprintf("%d closed", closed))
	}
	return strings.Join(said, ", ")
}

func together(messages []Message, summary bool) Message {
	loud := map[bool]int{true: 1}
	slices.SortStableFunc(messages, func(a, b Message) int { return cmp.Compare(loud[wakes(b)], loud[wakes(a)]) })
	out, unresolved := messages[0], 0
	out.Urgency, out.Alerts = "today", nil
	for _, m := range messages {
		if wakes(m) || !summary && m.Event == Resolved && m.Urgency == "wake" {
			out.Urgency = "wake"
		}
		if m.Event != Resolved {
			unresolved++
		}
		if m.Event == Firing || out.Event == Resolved {
			out.Event = m.Event
		}
		out.Maintenance = out.Maintenance && (m.Maintenance || m.Event == Repeat || m.Event == Resolved)
		for _, a := range m.Alerts {
			a.Link = m.Link
			out.Alerts = append(out.Alerts, a)
		}
	}
	if i := strings.LastIndex(out.Link, "/"); i >= 0 {
		out.Link = out.Link[:i]
	}
	n, where := cmp.Or(unresolved, len(messages)), ""
	if len(out.Alerts) > 0 && out.Alerts[0].Host != "" {
		where = " on " + out.Alerts[0].Host
	}
	switch {
	case !summary:
		out.Title = fmt.Sprintf("%d alerts%s: %s", n, where, out.Title)
	case n == 1:
		out.Title = "1 more alert, open the dashboard"
	default:
		out.Title = fmt.Sprintf("%d more alerts, open the dashboard", n)
	}
	return out
}

func (o *Outbox) deliver(ctx context.Context, config Config, message Message, d *delivery) {
	d.result, d.failure = Send(context.WithoutCancel(ctx), o.client, config, message)
	o.done <- d
}

func (o *Outbox) finish(ctx context.Context, d *delivery, elapsed time.Duration) {
	l := o.lanes[d.channel]
	l.sending, l.unrecorded, l.sent = false, d, append(l.sent, elapsed)
	undelivered := d.failure != nil && !d.result.Delivered
	l.nudged = l.nudged && !undelivered
	if !undelivered {
		for _, r := range d.rows {
			l.told(r.Queued, elapsed)
		}
	} else {
		l.rush, l.quiet = false, max(l.quiet, elapsed+max(probeGap, d.result.RetryAfter))
	}
	o.flying--
	tried := 1
	for _, r := range d.rows {
		tried = max(tried, r.Queued.Attempts+1)
	}
	now := o.clock.Now().Unix()
	for i := range d.rows {
		s := storemetrics.Settlement{State: "sent", Attempts: tried, NextAttemptAt: d.rows[i].Queued.NextAttemptAt}
		if undelivered {
			s.State, s.Reason = "failed", d.failure.Error()
			if !d.result.Final && tried <= len(retryDelays) {
				s.State, s.NextAttemptAt = "pending", now+int64(max(retryDelays[tried-1], d.result.RetryAfter)/time.Second)
			}
			if d.early && !d.result.Final {
				q := d.rows[i].Queued
				s.State, s.Attempts, s.NextAttemptAt = "pending", q.Attempts, max(q.NextAttemptAt, now+int64(max(probeGap, d.result.RetryAfter)/time.Second))
			}
		} else if i > 0 {
			s.Attempts = 0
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
			said := now.Unix()
			if d.digest {
				said = d.read
			}
			for _, r := range d.rows {
				if err := storemetrics.Settle(ctx, tx, r.ID, r.Settlement, said); err != nil {
					return err
				}
			}
			if c := d.forgive; c != nil {
				return storemetrics.ForgiveFailure(ctx, tx, c.ID, c.LastErrorAt, c.LastSuccessAt, now.Unix(), cancellations)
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
		subjects, err = storeconfig.Subjects(ctx, tx, now, incidents)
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
		case d.failure != nil && !d.result.Delivered:
			d.void = true
			return nil
		}
	}
	if slices.ContainsFunc(d.rows, func(r fate) bool { return slices.Contains(cancellations, r.Reason) }) {
		current, err := storeconfig.Channels(ctx, tx, d.channel)
		if err != nil {
			return err
		}
		for _, c := range current {
			testFailed := c.LastTestOK != nil && !*c.LastTestOK && c.LastTestAt == c.LastErrorAt
			if c.LastError != "" && !testFailed {
				d.forgive = &c
			}
		}
	}
	for _, r := range d.rows {
		if r.IncidentID == "" {
			continue
		}
		event := storeconfig.DeliveryEvent{IncidentID: r.IncidentID, ChannelID: d.channel, Type: "note", At: now}
		noun, failing := nouns[Event(r.Kind)], Event(r.Kind)
		if d.digest {
			failing = Digest
		}
		switch r.State {
		case "sent":
			event.Type, event.Text = "notified", noun+" sent to "+d.name
			if r.Kind == string(Repeat) {
				event.Type = "repeated"
			}
			if d.summary {
				event.Text = noun + " included in a summary sent to " + d.name
			}
			if d.digest {
				event.Text = noun + " included in " + morning + " sent to " + d.name
			}
			if err := storeconfig.CountNotification(ctx, tx, r.IncidentID, now.Unix()); err != nil {
				return err
			}
		case "pending":
			event.Text = failureLine(failing, d.name, r.Reason, d.failure, pause(max(0, r.Settlement.NextAttemptAt-now.Unix())))
		case "failed":
			event.Type, event.Text = "notification_failed", failureLine(failing, d.name, r.Reason, d.failure, "")
		case "dropped":
			event.Text = noun + " not sent: " + r.Reason
			if d.name != "" {
				event.Text = noun + " not sent to " + d.name + ": " + r.Reason
			}
		}
		if err := storeconfig.AddDeliveryEvent(ctx, tx, event); err != nil {
			return err
		}
	}
	return nil
}

func pause(seconds int64) string {
	if seconds > 60 && seconds%60 > 0 {
		return fmt.Sprintf("%dm %ds", seconds/60, seconds%60)
	}
	return duration(seconds)
}
