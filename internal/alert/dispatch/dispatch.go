package dispatch

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"log/slog"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const (
	tickEvery      = 15 * time.Second
	recoveryWindow = 24 * time.Hour
	overdue        = 60
)

type Suppressor interface {
	Load(ctx context.Context, tx *sqlitex.Tx, now time.Time, incidentIDs []string) (func(incidentID string, at time.Time) bool, error)
}

type Dispatcher struct {
	Firing func(incidentID string) bool
	Beat   func()

	muted      map[string]bool
	db         *sqlitex.DB
	clock      clock.Clock
	suppressor Suppressor
	queued     func()
	publish    func(string, any)
	log        *slog.Logger
	wake       chan struct{}
	failures   clock.Tally
}

func New(db *sqlitex.DB, c clock.Clock, s Suppressor, queued func(), publish func(string, any), log *slog.Logger) *Dispatcher {
	return &Dispatcher{Firing: func(string) bool { return true }, Beat: func() {}, db: db, clock: c, suppressor: s, queued: queued, publish: publish,
		log: log, wake: make(chan struct{}, 1)}
}

func (d *Dispatcher) Wake() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

func (d *Dispatcher) Run(ctx context.Context, timers clock.Timers) {
	var next <-chan time.Time
	for ctx.Err() == nil {
		d.Dispatch(ctx)
		if next == nil {
			next = timers.After(tickEvery)
		}
		select {
		case <-ctx.Done():
		case <-d.wake:
		case <-next:
			next = nil
		}
	}
}

type pass struct {
	storeconfig.NotifySettings
	now       time.Time
	queued    bool
	incidents []storeconfig.Notifiable
	history   map[string][]storemetrics.Earlier
	reminded  map[string]bool
	covered   func(string, time.Time) bool
	quiet     quietHours
}

func (d *Dispatcher) Dispatch(ctx context.Context) {
	p := &pass{now: d.clock.Now(), reminded: map[string]bool{}}
	err := d.db.Metrics.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		p.history, err = storemetrics.History(ctx, tx)
		return err
	})
	if err == nil {
		err = d.db.Hostwatch.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
			if p.NotifySettings, err = storeconfig.ReadNotifySettings(ctx, tx); err != nil {
				return err
			}
			since := p.now.Add(-recoveryWindow).Unix()
			if p.RestoredAt < p.now.Unix()+p.RestoreGrace {
				since = max(since, p.RestoredAt)
			}
			if p.incidents, err = storeconfig.Notifiables(ctx, tx, p.now, since); err != nil {
				return err
			}
			ids := make([]string, len(p.incidents))
			for i, n := range p.incidents {
				ids[i] = n.ID
			}
			p.covered, err = d.suppressor.Load(ctx, tx, p.now, ids)
			return err
		})
	}
	if err != nil {
		d.failed(ctx, err)
		return
	}
	d.announce(p)
	healthy := true
	p.quiet = quietAt(p.NotifySettings, p.now)
	if err := d.morning(ctx, p); err != nil {
		healthy = false
		d.failed(ctx, err)
	}
	if err := d.outage(ctx, p); err != nil {
		healthy = false
		d.failed(ctx, err)
	}
	for _, n := range p.incidents {
		if err := d.handle(ctx, p, n, p.history[n.ID]); err != nil {
			healthy = false
			d.failed(ctx, err, "incident_id", n.ID)
		}
	}
	if p.queued {
		d.queued()
	}
	if healthy {
		d.Beat()
	}
}

func (d *Dispatcher) announce(p *pass) {
	muted := map[string]bool{}
	for _, n := range p.incidents {
		if n.Status == "resolved" {
			continue
		}
		muted[n.ID] = p.covered(n.ID, p.now)
		if d.muted == nil || muted[n.ID] == d.muted[n.ID] {
			continue
		}
		change := "updated"
		if muted[n.ID] {
			change = "muted"
		}
		d.changed(n, change)
	}
	d.muted = muted
}

func (d *Dispatcher) changed(n storeconfig.Notifiable, change string) {
	var host *string
	if n.HostID != "" {
		host = &n.HostID
	}
	d.publish("incident.changed", struct {
		IncidentID string  `json:"incident_id"`
		Change     string  `json:"change"`
		Status     string  `json:"status"`
		Severity   string  `json:"severity"`
		HostID     *string `json:"host_id"`
		CheckID    *string `json:"check_id"`
	}{n.ID, change, n.Status, n.Severity, host, n.CheckID})
}

func (d *Dispatcher) failed(ctx context.Context, err error, args ...any) {
	if n := d.failures.Add(d.clock.Now(), 1); n > 0 && ctx.Err() == nil {
		d.log.Error("notifications were not decided", append(args, "failures", n, "error", err)...)
	}
}

func (d *Dispatcher) handle(ctx context.Context, p *pass, n storeconfig.Notifiable, history []storemetrics.Earlier) error {
	if n.Urgency == "log" && (n.Status != "resolved" || n.HeldSince == 0) {
		return nil
	}
	if slices.ContainsFunc(history, func(e storemetrics.Earlier) bool { return e.Waiting() && e.Urgency != n.Urgency }) {
		if err := d.db.Metrics.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
			if n.Urgency == "wake" {
				if err := storemetrics.Wake(ctx, tx, n.ID); err != nil {
					return err
				}
			}
			return storemetrics.Reword(ctx, tx, n.ID, n.Urgency)
		}); err != nil {
			return err
		}
	}
	switch {
	case n.HeldSince != 0:
		return d.held(ctx, p, n, history)
	case n.Status == "resolved":
		return d.recovered(ctx, p, n, history)
	case n.Status == "ack" && n.Untold && len(n.Channels) > 0 && !slices.ContainsFunc(history, storemetrics.Earlier.Waiting):
		return d.unsent(ctx, p, n)
	case p.covered(n.ID, p.now):
		return d.hold(ctx, p, n)
	case n.Status != "open":
		return nil
	}
	first := n.Untold && len(history) == 0
	switch {
	case p.Settling(p.now.Unix()) && (n.Kind == "host_offline" || !first):
		return nil
	case first:
		return d.first(ctx, p, n)
	}
	return d.remind(ctx, p, n, history)
}

func (d *Dispatcher) unsent(ctx context.Context, p *pass, n storeconfig.Notifiable) error {
	if err := d.db.Hostwatch.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		return storeconfig.AddDeliveryEvent(ctx, tx, storeconfig.DeliveryEvent{IncidentID: n.ID, Type: "note",
			Text: "Alert not sent: " + storeconfig.Acknowledged, At: p.now})
	}); err != nil {
		return err
	}
	d.changed(n, "updated")
	return nil
}

func (d *Dispatcher) hold(ctx context.Context, p *pass, n storeconfig.Notifiable) error {
	return d.db.Hostwatch.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		return storeconfig.HoldIncident(ctx, tx, n.ID, p.now, n.Status == "resolved", false)
	})
}

func (d *Dispatcher) held(ctx context.Context, p *pass, n storeconfig.Notifiable, history []storemetrics.Earlier) error {
	covered := p.covered(n.ID, p.now)
	settling := p.Settling(p.now.Unix())
	if n.Status == "resolved" {
		if covered || settling {
			return nil
		}
		if err := d.enqueue(ctx, p, n, storemetrics.Resolved, owed(p, n, history)); err != nil {
			return err
		}
		return d.release(ctx, p, n)
	}
	if n.Status == "ack" {
		if covered {
			return nil
		}
		return d.release(ctx, p, n)
	}
	if slices.ContainsFunc(history, func(e storemetrics.Earlier) bool { return e.HeldSince == n.HeldSince }) {
		if err := d.release(ctx, p, n); err != nil || !covered {
			return err
		}
		return d.hold(ctx, p, n)
	}
	if covered || settling || !d.Firing(n.ID) {
		return nil
	}
	if err := d.enqueue(ctx, p, n, storemetrics.MuteExpired, n.Channels); err != nil {
		return err
	}
	return d.release(ctx, p, n)
}

func (d *Dispatcher) release(ctx context.Context, p *pass, n storeconfig.Notifiable) error {
	return d.db.Hostwatch.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		released, err := storeconfig.ReleaseIncident(ctx, tx, n.ID, n.HeldSince, p.now)
		if err != nil || !released || n.Status != "open" || len(n.Channels) > 0 {
			return err
		}
		return storeconfig.AddDeliveryEvent(ctx, tx, storeconfig.DeliveryEvent{IncidentID: n.ID, Type: "note", Text: storeconfig.NoChannel, At: p.now})
	})
}

func (d *Dispatcher) first(ctx context.Context, p *pass, n storeconfig.Notifiable) error {
	var next *int64
	if n.RemindSeconds > 0 {
		next = new(p.now.Unix() + n.RemindSeconds)
	}
	if len(n.Channels) > 0 {
		if err := d.enqueue(ctx, p, n, storemetrics.Firing, n.Channels); err != nil {
			return err
		}
		return d.schedule(ctx, n, next)
	}
	if err := d.db.Hostwatch.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		if err := storeconfig.AddDeliveryEvent(ctx, tx, storeconfig.DeliveryEvent{IncidentID: n.ID, Type: "note",
			Text: storeconfig.NoChannel, At: p.now}); err != nil {
			return err
		}
		return storeconfig.ScheduleReminder(ctx, tx, n.ID, n.NextRepeatAt, next)
	}); err != nil {
		return err
	}
	d.changed(n, "updated")
	return nil
}

func (d *Dispatcher) schedule(ctx context.Context, n storeconfig.Notifiable, next *int64) error {
	if n.NextRepeatAt == nil && next == nil || n.NextRepeatAt != nil && next != nil && *n.NextRepeatAt == *next {
		return nil
	}
	return d.db.Hostwatch.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		return storeconfig.ScheduleReminder(ctx, tx, n.ID, n.NextRepeatAt, next)
	})
}

func (d *Dispatcher) remind(ctx context.Context, p *pass, n storeconfig.Notifiable, history []storemetrics.Earlier) error {
	now, every := p.now.Unix(), n.RemindSeconds
	switch {
	case every == 0:
		return d.schedule(ctx, n, nil)
	case n.NextRepeatAt == nil || *n.NextRepeatAt > now+every:
		return d.schedule(ctx, n, new(now+every))
	case *n.NextRepeatAt > now || p.reminded[n.ID]:
		return nil
	case *n.NextRepeatAt < now-overdue:
		return d.schedule(ctx, n, new(now+storeconfig.MinRemindSeconds))
	}
	channels := idle(n.Channels, history)
	if len(channels) == 0 && len(n.Channels) > 0 {
		return d.schedule(ctx, n, new(now+storeconfig.MinRemindSeconds))
	}
	var last int64
	if n.LastNotifiedAt <= now {
		last = n.LastNotifiedAt
	}
	for _, e := range history {
		if e.CreatedAt <= now && (e.Waiting() || e.CreatedAt >= *n.NextRepeatAt) {
			last = max(last, e.CreatedAt)
		}
	}
	next := last + every
	if next <= now && p.quiet.on && n.Urgency == "today" {
		next = min(now+every, p.quiet.until.Unix())
	} else if next <= now {
		next = now + every
		if err := d.enqueue(ctx, p, n, storemetrics.Repeat, channels); err != nil {
			return err
		}
		p.reminded[n.ID] = true
		if err := d.mention(ctx, p, n, channels); err != nil {
			return err
		}
	}
	return d.schedule(ctx, n, &next)
}

func idle(channels []string, history []storemetrics.Earlier) []string {
	return slices.DeleteFunc(slices.Clone(channels), func(channel string) bool {
		return slices.ContainsFunc(history, func(e storemetrics.Earlier) bool {
			return e.ChannelID == channel && e.Waiting() && e.Kind != string(storemetrics.Resolved)
		})
	})
}

func (d *Dispatcher) mention(ctx context.Context, p *pass, due storeconfig.Notifiable, channels []string) error {
	for _, n := range p.incidents {
		if p.reminded[n.ID] || n.Status != "open" || n.HostID != due.HostID || n.Urgency != due.Urgency || n.RemindSeconds == 0 || n.LastNotifiedAt == 0 ||
			slices.ContainsFunc(n.Channels, func(c string) bool { return !slices.Contains(channels, c) }) || n.HeldSince != 0 || p.covered(n.ID, p.now) {
			continue
		}
		if err := d.enqueue(ctx, p, n, storemetrics.Repeat, idle(n.Channels, p.history[n.ID])); err != nil {
			return err
		}
		p.reminded[n.ID] = true
	}
	return nil
}

func (d *Dispatcher) recovered(ctx context.Context, p *pass, n storeconfig.Notifiable, history []storemetrics.Earlier) error {
	channels := owed(p, n, history)
	if len(channels) > 0 && p.covered(n.ID, time.Unix(n.ResolvedAt, 0)) {
		return d.hold(ctx, p, n)
	}
	return d.enqueue(ctx, p, n, storemetrics.Resolved, channels)
}

func owed(p *pass, n storeconfig.Notifiable, history []storemetrics.Earlier) []string {
	if !n.NotifyOnClear || n.Urgency == "log" {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(n.Channels), func(channel string) bool {
		if !slices.Contains(n.Told, channel) || slices.ContainsFunc(history, func(e storemetrics.Earlier) bool {
			return e.ChannelID == channel && e.Digest && e.State == "sent" && e.SentAt > n.ResolvedAt && (e.SentAt <= p.now.Unix() || n.ResolvedAt > p.now.Unix())
		}) {
			return true
		}
		for _, e := range slices.Backward(history) {
			if e.ChannelID == channel {
				return e.Kind == string(storemetrics.Resolved) && e.Reason != storemetrics.Reopened
			}
		}
		return false
	})
}

func (d *Dispatcher) enqueue(ctx context.Context, p *pass, n storeconfig.Notifiable, kind storemetrics.Event, channels []string) error {
	if len(channels) == 0 {
		return nil
	}
	payload, err := json.Marshal(compose(p, n, kind), jsontext.AllowInvalidUTF8(true))
	if err != nil {
		return err
	}
	group := n.HostID
	if group == "" {
		group = storemetrics.Hostless
	}
	if err := d.db.Metrics.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		for _, channel := range channels {
			notice := storemetrics.Notice{Kind: string(kind), IncidentID: n.ID, ChannelID: channel, GroupKey: group, Payload: payload,
				Created: p.now, NotBefore: p.now.Add(p.GroupWait)}
			if kind == storemetrics.MuteExpired {
				notice.HeldSince = n.HeldSince
			}
			if p.quiet.on && n.Urgency == "today" {
				notice.HoldUntil = p.quiet.next
				if kind == storemetrics.MuteExpired && p.missedDigest(n.ID) {
					notice.HoldUntil = p.quiet.until
				}
			}
			if err := storemetrics.Enqueue(ctx, tx, notice); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	p.queued = true
	return nil
}

var units = map[string]struct{ value, threshold string }{
	"cpu":           {"%", "%"},
	"disk":          {"%", "%"},
	"mem_available": {"%", "%"},
	"tls_days_left": {" days left", " days"},
	"uptime":        {"s", "s"},
	"backup_age":    {"h", "h"},
}

func compose(p *pass, n storeconfig.Notifiable, kind storemetrics.Event) storemetrics.Message {
	link := ""
	if p.PublicURL != "" {
		link = p.PublicURL + "/#/incidents/" + n.ID
	}
	title, observed := n.Title, n.Observed
	told := storemetrics.Alert{Host: n.HostName, Runbook: n.Runbook}
	if kind != storemetrics.Firing {
		title, observed = n.Headline(kind == storemetrics.Resolved), n.Reading
	}
	if unit, known := units[n.Metric]; known && observed != nil && kind != storemetrics.Resolved {
		written := func(v *float64, suffix string) string {
			if v == nil {
				return ""
			}
			return strconv.FormatFloat(math.Round(*v*10)/10, 'f', -1, 64) + suffix
		}
		told.Value, told.Threshold = written(observed, unit.value), written(n.Threshold, unit.threshold)
	}
	began := cmp.Or(n.Began, n.Since)
	maintenance := n.HeldSince != 0 && (n.MutedUntil < n.HeldSince-1 || p.covered(n.ID, time.Unix(n.MutedUntil, 0)))
	if said := cmp.Or(n.Gone, n.Eased); kind == storemetrics.Resolved && said != "" {
		told = storemetrics.Alert{Host: n.HostName, Detail: said, Closed: true}
		if n.Gone != "" {
			title = "Closed: " + title
		}
	} else if kind == storemetrics.Resolved {
		told.Seconds, told.SinceOpened, told.Runbook, told.Recovered = max(0, n.ResolvedAt-began), n.Began == 0, "", true
		if n.HeldSince != 0 {
			during := ", while muted."
			if maintenance {
				during = ", during maintenance."
			}
			told.Detail = "Recovered at " + p.Stamp(n.ResolvedAt) + during
		}
	} else {
		told.Detail = withoutPath(n.Detail)
	}
	if kind == storemetrics.Repeat || kind == storemetrics.MuteExpired {
		told.Seconds = max(0, p.now.Unix()-began)
		told.Detail = n.StillTrue(told.Detail)
	}
	told.Title = title
	return storemetrics.Message{Event: kind, Urgency: n.Urgency, Title: title, Maintenance: kind == storemetrics.MuteExpired && maintenance,
		Link: link, Alerts: []storemetrics.Alert{told}}
}

func withoutPath(said string) string {
	target, rest, _ := strings.Cut(said, ": ")
	if u, err := url.Parse(target); err == nil && u.Host != "" {
		return u.Host + ": " + rest
	}
	return said
}
