package api

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/readmodel"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

var (
	hostName     = regexp.MustCompile(`^[a-z0-9.-]{1,63}$`)
	severityRank = map[readmodel.Status]int{readmodel.StatusCrit: 0, readmodel.StatusWarn: 1, readmodel.StatusOK: 2,
		readmodel.StatusPending: 3, readmodel.StatusPaused: 4}
	hostOrder = map[string]func(*readmodel.Host) string{
		"severity":   func(h *readmodel.Host) string { return fmt.Sprint(severityRank[h.Status], h.Name) },
		"name":       func(h *readmodel.Host) string { return h.Name },
		"created_at": func(h *readmodel.Host) string { return h.CreatedAt.Format(time.RFC3339) + h.ID },
	}
)

func utc(seconds int64) time.Time { return time.Unix(seconds, 0).UTC() }

func (v inventory) listHosts(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	status, needle := readmodel.Status(q.Get("status")), strings.ToLower(q.Get("q"))
	order := hostOrder[cmp.Or(q.Get("sort"), "severity")]
	inScope, validScope := scope(q)
	_, knownStatus := severityRank[status]
	if order == nil || status != "" && !knownStatus || !validScope {
		return errBody
	}
	matches := func(h *readmodel.Host) bool {
		if !inScope(h) {
			return false
		}
		return needle == "" || slices.ContainsFunc([]*string{&h.Name, h.Address, h.Role, h.Provider}, func(s *string) bool {
			return s != nil && strings.Contains(strings.ToLower(*s), needle)
		})
	}
	var out listPage[*readmodel.Host]
	err := v.read(r, func(tx *sqlitex.Tx) error {
		hosts, err := readmodel.Hosts(r.Context(), tx, "", v.clock.Now())
		if err != nil {
			return err
		}
		hosts = slices.DeleteFunc(hosts, func(h *readmodel.Host) bool { return !matches(h) || status != "" && h.Status != status })
		if out, err = paginate(r, hosts, order); err != nil {
			return err
		}
		return readmodel.Disks(r.Context(), tx, out.Items, v.engine.FullIn)
	})
	if err != nil {
		return err
	}
	return respondTagged(w, r, out)
}

func respondTagged(w http.ResponseWriter, r *http.Request, body any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	tag := `"` + base64.RawURLEncoding.EncodeToString(sum[:16]) + `"`
	w.Header().Set("ETag", "W/"+tag)
	for _, match := range strings.Split(r.Header.Get("If-None-Match"), ",") {
		if match = strings.TrimSpace(match); match == "*" || strings.TrimPrefix(match, "W/") == tag {
			w.WriteHeader(http.StatusNotModified)
			return nil
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_, err = w.Write(data)
	return err
}

func (v inventory) sendHost(w http.ResponseWriter, r *http.Request) error {
	var hosts []*readmodel.Host
	err := v.read(r, func(tx *sqlitex.Tx) (err error) {
		if hosts, err = readmodel.Hosts(r.Context(), tx, r.PathValue("host_id"), v.clock.Now()); err != nil {
			return err
		}
		if len(hosts) == 0 {
			return storeconfig.ErrNotFound
		}
		return readmodel.Disks(r.Context(), tx, hosts, v.engine.FullIn)
	})
	if err != nil {
		return err
	}
	return respond(w, http.StatusOK, hosts[0])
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
		bad.noNUL(f.field, f.text.Value)
	}
	if tags := p.TagIDs.value; tags != nil {
		bad.tagList("tag_ids", *tags)
	}
	return bad.err()
}

func (p hostPatch) audit() map[string]any {
	fields := []string{}
	for field, sent := range map[string]bool{"name": p.Name.value != nil, "role": p.Role.Set, "provider": p.Provider.Set,
		"region": p.Region.Set, "address": p.Address.Set, "notes": p.Notes.Set, "group_id": p.GroupID.value != nil,
		"tag_ids": p.TagIDs.value != nil, "paused": p.Paused.value != nil} {
		if sent {
			fields = append(fields, field)
		}
	}
	slices.Sort(fields)
	meta := map[string]any{"fields": fields}
	if p.Paused.value != nil {
		meta["paused"] = *p.Paused.value
	}
	return meta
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
	var closed []storeconfig.IncidentRef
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
				return refusal{Status: http.StatusConflict, Code: "host_name_taken", Detail: "Another host has this name."}
			}
		}
		if group := p.GroupID.value; group != nil {
			if _, err := groupByID(ctx, tx, *group); err != nil {
				return unknownGroup(err)
			}
			if err := storeconfig.MoveHostChecks(ctx, tx, id, *group, now.Unix()); err != nil {
				return err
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
		pause := p.Paused.value
		switch {
		case pause == nil || *pause == paused:
		case *pause:
			v.engine.Reset(id)
			if closed, err = closeHost(ctx, tx, r, id, "host_paused", "resolved", "Closed because the host was paused", now); err != nil {
				return err
			}
		default:
			v.engine.Resume(id)
		}
		return audited(tx, r, now, "host.update", "host", id, p.audit())
	})
	if err != nil {
		return err
	}
	v.engine.Closed(ctx, closed)
	return v.sendHost(w, r)
}

func closeHost(ctx context.Context, tx *sqlitex.Tx, r *http.Request, hostID, reason, event, text string, now time.Time) ([]storeconfig.IncidentRef, error) {
	return storeconfig.CloseHostIncidents(ctx, tx, hostID, storeconfig.Closing{Reason: reason, Event: event, Text: text,
		ActorUserID: principalOf(r).User.ID, ActorLabel: actorName(r), At: now})
}

func (v inventory) deleteHost(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("host_id")
	ctx := context.WithoutCancel(r.Context())
	var closed []storeconfig.IncidentRef
	err := v.write(ctx, func(tx *sqlitex.Tx, now time.Time) error {
		own, err := closeHost(ctx, tx, r, id, "host_deleted", "host_deleted", "Closed because the host was deleted", now)
		if err != nil {
			return err
		}
		scoped, err := closeRules(ctx, tx, r, id, "rule_disabled", "switched off", now)
		if err != nil {
			return err
		}
		closed = append(own, scoped...)
		name, err := storeconfig.DeleteHost(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := audited(tx, r, now, "host.delete", "host", id, map[string]any{"name": name}); err != nil {
			return err
		}
		v.engine.Reset(id)
		return nil
	})
	if err != nil {
		return err
	}
	v.ingest.Revoke(id)
	v.engine.Closed(ctx, closed)
	if err := v.ingest.Sweep(ctx, id); err != nil {
		v.log.Error("metrics of a deleted host not swept", "host_id", id, "error", err)
	}
	return noContent(w)
}
