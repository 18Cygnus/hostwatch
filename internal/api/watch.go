package api

import (
	"context"
	"encoding/json/jsontext"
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
	health   readmodel.Health
	sampleTS int64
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
	Latest   jsontext.Value          `json:"latest"`
}

type hostDeleted struct {
	HostID string `json:"host_id"`
}

func (f *Feed) Start(ctx context.Context) error {
	before, _, err := f.look(ctx, observed{})
	if err != nil {
		return err
	}
	go f.run(ctx, before)
	return nil
}

func (f *Feed) run(ctx context.Context, before observed) {
	commits := f.db.Hostwatch.Writer.Commits()
	var failures clock.Tally
	for {
		select {
		case <-ctx.Done():
			return
		case <-clock.After(f.observe):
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

func (f *Feed) look(ctx context.Context, before observed) (now observed, events []event, err error) {
	at := f.clock.Now()
	err = f.db.Hostwatch.Reader.Do(ctx, func(tx *sqlitex.Tx) error {
		publicURL, zone, err := storeconfig.Addressing(ctx, tx)
		if err != nil {
			return err
		}
		location, err := time.LoadLocation(zone)
		if err != nil {
			location = time.UTC
		}
		warnings, err := readmodel.Warnings(ctx, tx, readmodel.StatusInput{Now: at.Unix(), Insecure: InsecurePublicURL(publicURL), Admin: true})
		if err != nil {
			return err
		}
		hosts, err := readmodel.LiveHosts(ctx, tx)
		if err != nil {
			return err
		}
		now = observed{hosts: map[string]hostState{}, warnings: string(warnings)}
		if now.warnings != before.warnings {
			events = append(events, event{"hub.status_changed", struct{}{}})
		}
		for _, h := range hosts {
			health := readmodel.HealthAt(at.In(location), h.State)
			next := hostState{health, h.SampleTS}
			now.hosts[h.ID] = next
			previous, known := before.hosts[h.ID]
			if !known {
				events = append(events, event{"host.created", hostCreated{h.ID, h.Name, health.Status}})
			}
			if previous == next || !known && h.SampleTS == 0 {
				continue
			}
			latest, err := readmodel.LatestJSON(ctx, tx, h.ID, h.SampleTS)
			if err != nil {
				return err
			}
			events = append(events, event{"host.updated", hostUpdated{h.ID, health.Status, optional(health.Reason), health.Presence, latest}})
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
