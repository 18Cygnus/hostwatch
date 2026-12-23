package api

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/18cygnus/hostwatch/internal/ids"
	"github.com/18cygnus/hostwatch/internal/ingest"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/readmodel"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

var (
	hostName     = regexp.MustCompile(`^[a-z0-9.-]{1,63}$`)
	severityRank = map[readmodel.Status]int{readmodel.StatusCrit: 0, readmodel.StatusWarn: 1, readmodel.StatusOK: 2,
		readmodel.StatusPending: 3, readmodel.StatusPaused: 4}
	hostOrder = map[string]func(hostView) string{
		"severity":   func(h hostView) string { return fmt.Sprint(severityRank[h.Status], h.Name) },
		"name":       func(h hostView) string { return h.Name },
		"created_at": func(h hostView) string { return h.CreatedAt.Format(time.RFC3339) + h.ID },
	}
)

type ref struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type presenceView struct {
	State                   readmodel.PresenceState `json:"state"`
	LastSeenAt              *time.Time              `json:"last_seen_at"`
	OfflineSince            *time.Time              `json:"offline_since"`
	ReportedIntervalSeconds *int64                  `json:"reported_interval_seconds"`
	ClockSkewMS             *int64                  `json:"clock_skew_ms"`
	ClockSkewed             bool                    `json:"clock_skewed"`
}

type hostView struct {
	ID                string            `json:"id"`
	Name              string            `json:"name"`
	Role              *string           `json:"role"`
	Provider          *string           `json:"provider"`
	Region            *string           `json:"region"`
	Group             ref               `json:"group"`
	Tags              []readmodel.Tag   `json:"tags"`
	Address           *string           `json:"address"`
	OS                *string           `json:"os"`
	Arch              *string           `json:"arch"`
	Cores             *int64            `json:"cores"`
	RAMTotalBytes     *int64            `json:"ram_total_bytes"`
	DiskTotalBytes    *int64            `json:"disk_total_bytes"`
	AgentVersion      *string           `json:"agent_version"`
	AgentOutdated     bool              `json:"agent_outdated"`
	Notes             *string           `json:"notes"`
	Status            readmodel.Status  `json:"status"`
	StatusReason      *string           `json:"status_reason"`
	Paused            bool              `json:"paused"`
	PausedAt          *time.Time        `json:"paused_at"`
	Presence          presenceView      `json:"presence"`
	Latest            *readmodel.Latest `json:"latest"`
	OpenIncidentCount int               `json:"open_incident_count"`
	CreatedAt         time.Time         `json:"created_at"`
}

func utc(seconds int64) time.Time { return time.Unix(seconds, 0).UTC() }

func unixTime(seconds *int64) *time.Time {
	if seconds == nil || *seconds == 0 {
		return nil
	}
	t := utc(*seconds)
	return &t
}

func viewHost(now time.Time, h *readmodel.Host) hostView {
	health := readmodel.HealthAt(now, h.State)
	out := hostView{ID: h.ID, Name: h.Name, Role: h.Role, Provider: h.Provider, Region: h.Region, Group: ref{h.GroupID, h.GroupName},
		Tags: h.Tags, Address: h.Address, OS: h.OS, Arch: h.Arch, Cores: h.Cores, RAMTotalBytes: h.RAMTotalBytes,
		DiskTotalBytes: h.DiskTotalBytes, AgentVersion: h.AgentVersion, Notes: h.Notes,
		AgentOutdated: h.AgentVersion != nil && ingest.AgentOutdated(*h.AgentVersion),
		Status:        health.Status, StatusReason: optional(health.Reason), Paused: h.State.Paused, PausedAt: unixTime(h.PausedAt),
		Presence: presenceView{State: health.Presence, OfflineSince: unixTime(&health.OfflineSince),
			ReportedIntervalSeconds: h.ReportedInterval, ClockSkewMS: h.ClockSkewMS,
			ClockSkewed: h.ClockSkewMS != nil && ingest.ClockSkewed(*h.ClockSkewMS)},
		OpenIncidentCount: h.OpenIncidents, CreatedAt: utc(h.CreatedAt)}
	if health.Presence != readmodel.NeverSeen {
		out.Presence.LastSeenAt = unixTime(&h.State.LastSeenAt)
	}
	if health.Presence == readmodel.Online {
		out.Latest = h.Latest
	}
	return out
}

func (v inventory) hosts(ctx context.Context, tx *sqlitex.Tx, id string) (time.Time, []*readmodel.Host, error) {
	loc, err := readmodel.Location(ctx, tx)
	if err != nil {
		return time.Time{}, nil, err
	}
	hosts, err := readmodel.Hosts(ctx, tx, id)
	return v.clock.Now().In(loc), hosts, err
}

func withDisks(ctx context.Context, tx *sqlitex.Tx, hosts []hostView) (err error) {
	for _, h := range hosts {
		if h.Latest != nil {
			if h.Latest.Disks, err = readmodel.Disks(ctx, tx, h.ID, h.Latest.SampledAt); err != nil {
				return err
			}
		}
	}
	return nil
}

func (v inventory) listHosts(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	group, status, needle := q.Get("group_id"), readmodel.Status(q.Get("status")), strings.ToLower(q.Get("q"))
	order := hostOrder[cmp.Or(q.Get("sort"), "severity")]
	var tags []string
	for _, raw := range q["tag_id"] {
		tags = append(tags, strings.Split(raw, ",")...)
	}
	_, knownStatus := severityRank[status]
	badTag := slices.ContainsFunc(tags, func(id string) bool { return !ids.Valid(ids.Tag, id) })
	if order == nil || status != "" && !knownStatus || group != "" && !ids.Valid(ids.Group, group) || badTag {
		return errBody
	}
	matches := func(h *readmodel.Host) bool {
		if group != "" && h.GroupID != group {
			return false
		}
		for _, id := range tags {
			if !slices.ContainsFunc(h.Tags, func(t readmodel.Tag) bool { return t.ID == id }) {
				return false
			}
		}
		return needle == "" || slices.ContainsFunc([]*string{&h.Name, h.Address, h.Role, h.Provider}, func(s *string) bool {
			return s != nil && strings.Contains(strings.ToLower(*s), needle)
		})
	}
	var out listPage[hostView]
	err := v.read(r, func(tx *sqlitex.Tx) error {
		now, hosts, err := v.hosts(r.Context(), tx, "")
		if err != nil {
			return err
		}
		var found []hostView
		for _, h := range hosts {
			if matches(h) {
				if view := viewHost(now, h); status == "" || view.Status == status {
					found = append(found, view)
				}
			}
		}
		if out, err = paginate(r, found, order); err != nil {
			return err
		}
		return withDisks(r.Context(), tx, out.Items)
	})
	if err != nil {
		return err
	}
	return respond(w, http.StatusOK, out)
}

func (v inventory) sendHost(w http.ResponseWriter, r *http.Request) error {
	var out []hostView
	err := v.read(r, func(tx *sqlitex.Tx) error {
		now, hosts, err := v.hosts(r.Context(), tx, r.PathValue("host_id"))
		if err != nil {
			return err
		}
		if len(hosts) == 0 {
			return storeconfig.ErrNotFound
		}
		out = []hostView{viewHost(now, hosts[0])}
		return withDisks(r.Context(), tx, out)
	})
	if err != nil {
		return err
	}
	return respond(w, http.StatusOK, out[0])
}

type patchText struct{ storeconfig.Text }

func (t *patchText) UnmarshalJSONFrom(d *jsontext.Decoder) error {
	var value *string
	if err := json.UnmarshalDecode(d, &value); err != nil {
		return err
	}
	t.Set = true
	if value != nil {
		t.Value = *value
	}
	return nil
}

type hostPatch struct {
	Name     notNull[string]   `json:"name"`
	Role     patchText         `json:"role"`
	Provider patchText         `json:"provider"`
	Region   patchText         `json:"region"`
	Address  patchText         `json:"address"`
	Notes    patchText         `json:"notes"`
	GroupID  notNull[string]   `json:"group_id"`
	TagIDs   notNull[[]string] `json:"tag_ids"`
	Paused   notNull[bool]     `json:"paused"`
}

func (p hostPatch) validate() error {
	var bad invalid
	if name := p.Name.value; name != nil {
		bad.require(hostName.MatchString(*name), "name", "invalid_format", "Must be 1 to 63 characters of a-z, 0-9, dot or hyphen.")
	}
	for _, f := range []struct {
		field string
		text  patchText
		most  int
	}{{"role", p.Role, 100}, {"provider", p.Provider, 60}, {"region", p.Region, 60}, {"address", p.Address, 255}, {"notes", p.Notes, 2000}} {
		bad.require(utf8.RuneCountInString(f.text.Value) <= f.most, f.field, "too_long", fmt.Sprintf("Must be at most %d characters.", f.most))
	}
	if tags := p.TagIDs.value; tags != nil {
		bad.tagList("tag_ids", *tags)
	}
	return bad.err()
}

func (v inventory) updateHost(w http.ResponseWriter, r *http.Request) error {
	var body notNull[hostPatch]
	if err := decode(r, &body); err != nil {
		return err
	}
	p, id := *body.value, r.PathValue("host_id")
	if err := p.validate(); err != nil {
		return err
	}
	ctx := r.Context()
	err := v.write(ctx, func(tx *sqlitex.Tx, now time.Time) error {
		name, paused, err := storeconfig.HostState(ctx, tx, id)
		if err != nil {
			return err
		}
		if wanted := p.Name.value; wanted != nil && *wanted != name {
			taken, err := storeconfig.HostNameTaken(ctx, tx, *wanted)
			if err != nil {
				return err
			}
			if taken {
				return refuse(http.StatusConflict, "host_name_taken")
			}
		}
		if group := p.GroupID.value; group != nil {
			if _, err := groupByID(ctx, tx, *group); err != nil {
				return unknownGroup(err)
			}
		}
		if tags := p.TagIDs.value; tags != nil {
			list, err := knownTags(ctx, tx, "tag_ids", *tags)
			if err != nil {
				return err
			}
			if err := storeconfig.SetHostTags(ctx, tx, id, list); err != nil {
				return err
			}
		}
		change := storeconfig.HostChange{Name: p.Name.value, GroupID: p.GroupID.value, Role: p.Role.Text, Provider: p.Provider.Text,
			Region: p.Region.Text, Address: p.Address.Text, Notes: p.Notes.Text, Paused: p.Paused.value}
		if err := storeconfig.UpdateHost(ctx, tx, id, change, now.Unix()); err != nil {
			return err
		}
		if pause := p.Paused.value; pause != nil && *pause && !paused {
			if err := v.closeIncidents(tx, id, "host_paused", now); err != nil {
				return err
			}
		}
		return audited(tx, r, now, "host.update", "host", id, nil)
	})
	if err != nil {
		return err
	}
	return v.sendHost(w, r)
}

func (v inventory) closeIncidents(tx *sqlitex.Tx, hostID, reason string, now time.Time) error {
	if v.incidents == nil {
		return nil
	}
	return v.incidents.CloseHost(tx, hostID, reason, now)
}

func (v inventory) deleteHost(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("host_id")
	if err := v.read(r, func(tx *sqlitex.Tx) error {
		_, _, err := storeconfig.HostState(r.Context(), tx, id)
		return err
	}); err != nil {
		return err
	}
	ctx := context.WithoutCancel(r.Context())
	if err := v.ingest.Revoke(ctx, id); err != nil {
		return err
	}
	err := v.write(ctx, func(tx *sqlitex.Tx, now time.Time) error {
		if err := v.closeIncidents(tx, id, "host_deleted", now); err != nil {
			return err
		}
		name, err := storeconfig.DeleteHost(ctx, tx, id)
		if err != nil {
			return err
		}
		return audited(tx, r, now, "host.delete", "host", id, map[string]any{"name": name})
	})
	if err != nil {
		return err
	}
	return noContent(w)
}
