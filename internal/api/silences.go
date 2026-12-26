package api

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"log/slog"
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/18cygnus/hostwatch/internal/alert"
	"github.com/18cygnus/hostwatch/internal/auth"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/ids"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/readmodel"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type silences struct {
	inventory
	auth *auth.Service
	wake func()
}

func SilenceHandlers(db *sqlitex.DB, s *auth.Service, wake func(), c clock.Clock, log *slog.Logger) map[string]http.Handler {
	v := silences{inventory{db: db, clock: c, log: log}, s, wake}
	return jsonHandlers(log, map[string]func(http.ResponseWriter, *http.Request) error{
		"listSilences":    v.list,
		"createSilence":   v.create,
		"endSilence":      v.end,
		"muteAlertRule":   v.muteRule,
		"unmuteAlertRule": v.unmuteRule,
		"muteIncident":    v.muteIncident,

		"listMaintenanceWindows":  v.listWindows,
		"createMaintenanceWindow": v.createWindow,
		"getMaintenanceWindow":    v.getWindow,
		"updateMaintenanceWindow": v.updateWindow,
		"deleteMaintenanceWindow": v.deleteWindow,
	})
}

func (v silences) change(r *http.Request, fn func(*sqlitex.Tx, time.Time) error) error {
	ctx := r.Context()
	err := v.write(ctx, func(tx *sqlitex.Tx, now time.Time) error {
		if err := stillValid(v.auth.ValidIn(ctx, tx, principalOf(r))); err != nil {
			return err
		}
		return fn(tx, now)
	})
	if err == nil {
		v.wake()
	}
	return err
}

func holdOpen(ctx context.Context, tx *sqlitex.Tx, now time.Time) error {
	open, err := storeconfig.OpenIncidentIDs(ctx, tx)
	if err != nil {
		return err
	}
	return alert.Hold(ctx, tx, now, open...)
}

func (v silences) list(w http.ResponseWriter, r *http.Request) error {
	q := query{values: r.URL.Query()}
	f := readmodel.SilenceFilter{Page: q.page(), RuleID: q.oneOf("rule_id", prefixed(ids.Rule)), HostID: q.oneOf("host_id", prefixed(ids.Host)),
		ActiveOnly: q.oneOf("active", oneOfWords("true", "false")) != "false"}
	return newestPage(w, r, v.db, q.bad, func(tx *sqlitex.Tx) ([]jsontext.Value, *readmodel.Position, error) {
		return readmodel.Silences(r.Context(), tx, v.clock.Now(), f)
	})
}

type muteBody struct {
	Preset   notNull[string] `json:"preset"`
	Duration jsontext.Value  `json:"duration_seconds"`
	Reason   *string         `json:"reason"`
}

type silenceBody struct {
	muteBody
	RuleID     notNull[string] `json:"rule_id"`
	HostID     notNull[string] `json:"host_id"`
	IncidentID notNull[string] `json:"incident_id"`
}

func (b muteBody) check() (seconds int, err error) {
	var bad invalid
	if (b.Preset.value != nil) == (b.Duration != nil) {
		bad.require(false, "preset", "invalid_format", "Send either preset or duration_seconds.")
		return 0, bad.err()
	}
	if b.Duration != nil {
		var code string
		seconds, code = alert.Integer(b.Duration, 60, 604800)
		bad.require(code == "", "duration_seconds", code, "Must be a whole number from 60 to 604800.")
	} else if _, known := alert.MuteEnd(*b.Preset.value, time.Time{}, time.UTC); !known {
		bad.require(false, "preset", "invalid_format", "Must be 1h, 4h or tomorrow_0800.")
	}
	if b.Reason != nil {
		bad.require(utf8.RuneCountInString(*b.Reason) <= 500, "reason", "too_long", "Must be at most 500 characters.")
		bad.noNUL("reason", *b.Reason)
	}
	return seconds, bad.err()
}

func (v silences) create(w http.ResponseWriter, r *http.Request) error {
	var body notNull[silenceBody]
	if err := decode(r, &body); err != nil || body.value == nil {
		return errBody
	}
	in := body.value
	seconds, err := in.check()
	if err != nil {
		return err
	}
	var target storeconfig.Silence
	set(&target.RuleID, in.RuleID)
	set(&target.HostID, in.HostID)
	set(&target.IncidentID, in.IncidentID)
	if in.RuleID.value == nil && in.HostID.value == nil && in.IncidentID.value == nil {
		return fieldRefused("rule_id", "required", "Send rule_id, host_id or incident_id.")
	}
	return v.mute(w, r, in.muteBody, seconds, func(ctx context.Context, tx *sqlitex.Tx) (storeconfig.Silence, error) {
		for _, m := range []struct {
			field, kind string
			sent        notNull[string]
		}{{"rule_id", "rule", in.RuleID}, {"host_id", "host", in.HostID}, {"incident_id", "incident", in.IncidentID}} {
			if m.sent.value == nil {
				continue
			}
			found, err := storeconfig.ScopeExists(ctx, tx, m.kind, *m.sent.value)
			if err != nil {
				return target, err
			}
			if !found {
				return target, fieldRefused(m.field, "invalid_format", "No such "+m.kind+".")
			}
		}
		return target, nil
	})
}

func (v silences) muteRule(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("rule_id")
	return v.mutePath(w, r, "rule", id, storeconfig.Silence{RuleID: id})
}

func (v silences) muteIncident(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("incident_id")
	return v.mutePath(w, r, "incident", id, storeconfig.Silence{IncidentID: id})
}

func (v silences) mutePath(w http.ResponseWriter, r *http.Request, kind, id string, target storeconfig.Silence) error {
	var body notNull[muteBody]
	if err := decode(r, &body); err != nil || body.value == nil {
		return errBody
	}
	seconds, err := body.value.check()
	if err != nil {
		return err
	}
	return v.mute(w, r, *body.value, seconds, func(ctx context.Context, tx *sqlitex.Tx) (storeconfig.Silence, error) {
		found, err := storeconfig.ScopeExists(ctx, tx, kind, id)
		if err == nil && !found {
			err = storeconfig.ErrNotFound
		}
		return target, err
	})
}

func (v silences) mute(w http.ResponseWriter, r *http.Request, in muteBody, seconds int,
	matching func(context.Context, *sqlitex.Tx) (storeconfig.Silence, error)) error {
	ctx := r.Context()
	var view jsontext.Value
	if err := v.change(r, func(tx *sqlitex.Tx, now time.Time) error {
		s, err := matching(ctx, tx)
		if err != nil {
			return err
		}
		end := now.Add(time.Duration(seconds) * time.Second)
		if preset := in.Preset.value; preset != nil {
			zone, err := alert.HubZone(ctx, tx)
			if err != nil {
				return err
			}
			end, _ = alert.MuteEnd(*preset, now, zone)
		}
		s.ID, s.CreatedBy, s.Reason = ids.New(ids.Silence, now), principalOf(r).User.ID, in.Reason
		s.StartsAt, s.EndsAt = now.Unix(), end.Unix()
		if err := storeconfig.InsertSilence(ctx, tx, s); err != nil {
			return err
		}
		if err := holdOpen(ctx, tx, now); err != nil {
			return err
		}
		items, _, err := readmodel.Silences(ctx, tx, now, readmodel.SilenceFilter{Page: readmodel.Page{Limit: 1}, ID: s.ID})
		if err != nil {
			return err
		}
		view = items[0]
		meta := map[string]any{"ends_at": utc(s.EndsAt)}
		for key, value := range map[string]string{"rule_id": s.RuleID, "host_id": s.HostID, "incident_id": s.IncidentID} {
			if value != "" {
				meta[key] = value
			}
		}
		return audited(tx, r, now, "silence.create", "silence", s.ID, meta)
	}); err != nil {
		return err
	}
	return respond(w, http.StatusCreated, view)
}

func (v silences) end(w http.ResponseWriter, r *http.Request) error {
	ctx, id := r.Context(), r.PathValue("silence_id")
	if err := v.change(r, func(tx *sqlitex.Tx, now time.Time) error {
		ended, err := storeconfig.EndSilence(ctx, tx, id, now.Unix())
		if err != nil || !ended {
			return err
		}
		return audited(tx, r, now, "silence.end", "silence", id, nil)
	}); err != nil {
		return err
	}
	return noContent(w)
}

func (v silences) unmuteRule(w http.ResponseWriter, r *http.Request) error {
	ctx, id := r.Context(), r.PathValue("rule_id")
	if err := v.change(r, func(tx *sqlitex.Tx, now time.Time) error {
		found, err := storeconfig.ScopeExists(ctx, tx, "rule", id)
		if err != nil || !found {
			return cmp.Or(err, storeconfig.ErrNotFound)
		}
		ended, err := storeconfig.UnmuteRule(ctx, tx, id, now.Unix())
		if err != nil || ended == 0 {
			return err
		}
		return audited(tx, r, now, "silence.end", "alert_rule", id, map[string]any{"silences": ended})
	}); err != nil {
		return err
	}
	return noContent(w)
}
