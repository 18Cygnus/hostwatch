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
	Suppressed(incidentID string, at time.Time) bool
}

type NoSuppression struct{}

func (NoSuppression) Suppressed(string, time.Time) bool { return false }

type Dispatcher struct {
	Beat func()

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
	return &Dispatcher{Beat: func() {}, db: db, clock: c, suppressor: s, queued: queued, publish: publish, log: log, wake: make(chan struct{}, 1)}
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
			p.incidents, err = storeconfig.Notifiables(ctx, tx, since)
			return err
		})
	}
	if err != nil {
		d.failed(ctx, err)
		return
	}
	healthy := true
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

func (d *Dispatcher) failed(ctx context.Context, err error, args ...any) {
	if n := d.failures.Add(d.clock.Now(), 1); n > 0 && ctx.Err() == nil {
		d.log.Error("notifications were not decided", append(args, "failures", n, "error", err)...)
	}
}

func (d *Dispatcher) handle(ctx context.Context, p *pass, n storeconfig.Notifiable, history []storemetrics.Earlier) error {
	if n.Urgency == "log" {
		return nil
	}
	if slices.ContainsFunc(history, func(e storemetrics.Earlier) bool { return e.Waiting() && e.Urgency != n.Urgency }) {
		if err := d.db.Metrics.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
			return storemetrics.Reword(ctx, tx, n.ID, n.Urgency)
		}); err != nil {
			return err
		}
	}
	switch {
	case n.Status == "resolved":
		return d.recovered(ctx, p, n, history)
	case n.Status != "open":
		return nil
	}
	first := n.Untold && len(history) == 0
	switch {
	case p.Settling(p.now.Unix()) && (n.Offline || !first):
		return nil
	case first:
		return d.first(ctx, p, n)
	}
	return d.remind(ctx, p, n, history)
}

func (d *Dispatcher) first(ctx context.Context, p *pass, n storeconfig.Notifiable) error {
	if d.suppressor.Suppressed(n.ID, p.now) {
		return nil
	}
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
			Text: "No channel to notify", At: p.now}); err != nil {
			return err
		}
		return storeconfig.ScheduleReminder(ctx, tx, n.ID, n.NextRepeatAt, next)
	}); err != nil {
		return err
	}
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
	}{n.ID, "updated", n.Status, n.Severity, host, n.CheckID})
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
	if next <= now {
		next = now + every
		if !d.suppressor.Suppressed(n.ID, p.now) {
			if err := d.enqueue(ctx, p, n, storemetrics.Repeat, channels); err != nil {
				return err
			}
			p.reminded[n.ID] = true
			if err := d.mention(ctx, p, n, channels); err != nil {
				return err
			}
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
			slices.ContainsFunc(n.Channels, func(c string) bool { return !slices.Contains(channels, c) }) || d.suppressor.Suppressed(n.ID, p.now) {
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
	if !n.NotifyOnClear || d.suppressor.Suppressed(n.ID, p.now) {
		return nil
	}
	owed := slices.DeleteFunc(slices.Clone(n.Channels), func(channel string) bool {
		if !slices.Contains(n.Told, channel) {
			return true
		}
		for _, e := range slices.Backward(history) {
			if e.ChannelID == channel {
				return e.Kind == string(storemetrics.Resolved) && e.Reason != storemetrics.Reopened
			}
		}
		return false
	})
	return d.enqueue(ctx, p, n, storemetrics.Resolved, owed)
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
			if err := storemetrics.Enqueue(ctx, tx, storemetrics.Notice{Kind: string(kind), IncidentID: n.ID, ChannelID: channel,
				GroupKey: group, Payload: payload, Created: p.now, NotBefore: p.now.Add(p.GroupWait)}); err != nil {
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

var units = map[string]struct{ value, threshold, recovered string }{
	"cpu":           {"%", "%", "CPU"},
	"disk":          {"%", "%", "disk"},
	"mem_available": {"%", "%", "memory"},
	"tls_days_left": {" days left", " days", "certificate"},
	"uptime":        {"s", "s", ""},
	"backup_age":    {"h", "h", ""},
}

func compose(p *pass, n storeconfig.Notifiable, kind storemetrics.Event) storemetrics.Message {
	link := ""
	if p.PublicURL != "" {
		link = p.PublicURL + "/#/incidents/" + n.ID
	}
	title := n.Title
	told := storemetrics.Alert{Host: n.HostName, Runbook: n.Runbook}
	if unit, known := units[n.Metric]; known && kind == storemetrics.Resolved {
		if unit.recovered != "" {
			title = cmp.Or(n.CheckName, n.HostName) + " " + unit.recovered
		}
	} else if known {
		written := func(v *float64, suffix string) string {
			if v == nil {
				return ""
			}
			return strconv.FormatFloat(math.Round(*v*10)/10, 'f', -1, 64) + suffix
		}
		told.Value, told.Threshold = written(n.Observed, unit.value), written(n.Threshold, unit.threshold)
	}
	if kind == storemetrics.Resolved {
		told.Seconds, told.Runbook, told.Recovered = max(0, n.ResolvedAt-n.Since), "", true
	} else {
		told.Detail = withoutPath(n.Detail)
	}
	if kind == storemetrics.Repeat {
		told.Seconds = max(0, p.now.Unix()-n.Since)
		if counted := strings.LastIndex(told.Detail, ", "); counted >= 0 {
			told.Detail = told.Detail[:counted] + "."
		}
	}
	told.Title = title
	return storemetrics.Message{Event: kind, Urgency: n.Urgency, Title: title, Link: link, Alerts: []storemetrics.Alert{told}}
}

func withoutPath(said string) string {
	target, rest, _ := strings.Cut(said, ": ")
	if u, err := url.Parse(target); err == nil && u.Host != "" {
		return u.Host + ": " + rest
	}
	return said
}
