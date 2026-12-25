package api

import (
	"context"
	"encoding/json/v2"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/readmodel"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const observeEvery = 2 * time.Second

type event struct {
	name string
	data any
}

type hostState struct {
	status   readmodel.Status
	reason   string
	presence readmodel.PresenceState
	sampled  time.Time
	details  string
}

type observed struct {
	hosts    map[string]hostState
	warnings string
}

type hostCreated struct {
	HostID string           `json:"host_id"`
	Name   string           `json:"name"`
	Status readmodel.Status `json:"status"`
}

type hostUpdated struct {
	HostID   string                  `json:"host_id"`
	Status   readmodel.Status        `json:"status"`
	Reason   *string                 `json:"status_reason"`
	Presence readmodel.PresenceState `json:"presence_state"`
	Latest   *readmodel.Latest       `json:"latest"`
	Edited   bool                    `json:"edited,omitzero"`
}

type hostDeleted struct {
	HostID string `json:"host_id"`
}

func (f *Feed) Start(ctx context.Context) (run func(), err error) {
	before, _, err := f.look(ctx, observed{})
	return func() { f.run(ctx, before) }, err
}

func (f *Feed) run(ctx context.Context, before observed) {
	commits := f.db.Hostwatch.Writer.Commits()
	var failures clock.Tally
	for {
		select {
		case <-ctx.Done():
			return
		case <-f.timers.After(f.observe):
		}
		now, events, err := f.look(ctx, before)
		if err != nil {
			if ctx.Err() != nil {
				continue
			}
			if n := failures.Add(f.clock.Now(), 1); n > 0 {
				f.log.Warn("live updates were not read", "failures", n, "error", err)
			}
			continue
		}
		before = now
		for _, e := range events {
			f.Publish(e.name, e.data)
		}
		if latest := f.db.Hostwatch.Writer.Commits(); latest != commits {
			commits = latest
			f.mu.Lock()
			f.wake()
			f.mu.Unlock()
		}
	}
}

func seen(h readmodel.Host) (hostState, error) {
	s := hostState{status: h.Status, presence: h.Presence.State}
	if h.StatusReason != nil {
		s.reason = *h.StatusReason
	}
	if h.Latest != nil {
		s.sampled = h.Latest.SampledAt
	}
	h.Status, h.StatusReason, h.Latest = "", nil, nil
	h.Presence = readmodel.Presence{ClockSkewed: h.Presence.ClockSkewed, ReportedIntervalSeconds: h.Presence.ReportedIntervalSeconds}
	details, err := json.Marshal(h)
	s.details = string(details)
	return s, err
}

func (f *Feed) look(ctx context.Context, before observed) (now observed, events []event, err error) {
	publicURL, err := storeconfig.PublicURL(ctx, f.db.Hostwatch.Reader)
	if err != nil {
		return now, nil, err
	}
	at := f.clock.Now()
	err = f.db.Hostwatch.Reader.Do(ctx, func(tx *sqlitex.Tx) error {
		warnings, err := readmodel.Warnings(ctx, tx, readmodel.StatusInput{Now: at.Unix(), Insecure: InsecurePublicURL(publicURL), Admin: true})
		if err != nil {
			return err
		}
		hosts, err := readmodel.Hosts(ctx, tx, "", at)
		if err != nil {
			return err
		}
		now = observed{hosts: map[string]hostState{}, warnings: string(warnings)}
		if now.warnings != before.warnings {
			events = append(events, event{"hub.status_changed", struct{}{}})
		}
		var changed []*readmodel.Host
		for _, h := range hosts {
			next, err := seen(*h)
			if err != nil {
				return err
			}
			now.hosts[h.ID] = next
			previous, known := before.hosts[h.ID]
			if !known {
				events = append(events, event{"host.created", hostCreated{h.ID, h.Name, h.Status}})
			}
			if previous != next && (known || h.Latest != nil) {
				changed = append(changed, h)
			}
		}
		if err := readmodel.Disks(ctx, tx, changed, f.forecasts()); err != nil {
			return err
		}
		for _, h := range changed {
			previous, known := before.hosts[h.ID]
			events = append(events, event{"host.updated", hostUpdated{h.ID, h.Status, h.StatusReason, h.Presence.State, h.Latest,
				known && previous.details != now.hosts[h.ID].details}})
		}
		for id := range before.hosts {
			if _, ok := now.hosts[id]; !ok {
				events = append(events, event{"host.deleted", hostDeleted{id}})
			}
		}
		return nil
	})
	return now, events, err
}
