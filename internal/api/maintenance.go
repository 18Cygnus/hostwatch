package api

import (
	"cmp"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"net/http"
	"slices"
	"time"

	"github.com/18cygnus/hostwatch/internal/alert"
	"github.com/18cygnus/hostwatch/internal/ids"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

var weekdays = []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}

type windowBody struct {
	Name      notNull[string]   `json:"name"`
	Kind      notNull[string]   `json:"kind"`
	StartsAt  notNull[string]   `json:"starts_at"`
	EndsAt    notNull[string]   `json:"ends_at"`
	Weekdays  notNull[[]string] `json:"weekdays"`
	StartTime notNull[string]   `json:"start_time"`
	Duration  jsontext.Value    `json:"duration_minutes"`
	Affects   notNull[struct {
		Rules  notNull[alert.Selection] `json:"rules"`
		Hosts  notNull[alert.Selection] `json:"hosts"`
		Groups notNull[[]string]        `json:"groups"`
	}] `json:"affects"`
	Enabled notNull[bool] `json:"enabled"`
}

func wellFormed(prefix ids.Prefix, list []string) bool {
	return !slices.ContainsFunc(list, func(id string) bool { return !ids.Valid(prefix, id) })
}

func (b windowBody) apply(w *storeconfig.Window, now time.Time) error {
	var bad, schedule invalid
	if b.Kind.value != nil && *b.Kind.value != w.Kind {
		*w = storeconfig.Window{ID: w.ID, Name: w.Name, Affects: w.Affects, Enabled: w.Enabled, CreatedAt: w.CreatedAt,
			CreatedBy: w.CreatedBy, CreatedByName: w.CreatedByName, Kind: *b.Kind.value}
	}
	set(&w.Name, b.Name)
	set(&w.Enabled, b.Enabled)
	bad.length("name", w.Name, 100)
	bad.noNUL("name", w.Name)
	bad.require(w.Kind == "once" || w.Kind == "weekly", "kind", "invalid_format", "Must be once or weekly.")
	if affects := b.Affects.value; affects != nil {
		var out alert.Affects
		set(&out.Rules, affects.Rules)
		set(&out.Hosts, affects.Hosts)
		set(&out.Groups, affects.Groups)
		bad.require(affects.Rules.value != nil && wellFormed(ids.Rule, out.Rules.IDs), "affects.rules", "invalid_format", `Must be "*" or rule ids.`)
		bad.require(affects.Hosts.value != nil && wellFormed(ids.Host, out.Hosts.IDs), "affects.hosts", "invalid_format", `Must be "*" or host ids.`)
		bad.require(wellFormed(ids.Group, out.Groups), "affects.groups", "invalid_format", "Must be group ids.")
		stored, err := json.Marshal(out)
		if err != nil {
			return err
		}
		w.Affects = string(stored)
	}
	bad.require(w.Affects != "", "affects", "required", "Required.")
	for _, f := range []struct {
		kind, field string
		sent        bool
	}{{"once", "starts_at", b.StartsAt.value != nil}, {"once", "ends_at", b.EndsAt.value != nil}, {"weekly", "weekdays", b.Weekdays.value != nil},
		{"weekly", "start_time", b.StartTime.value != nil}, {"weekly", "duration_minutes", b.Duration != nil}} {
		schedule.require(!f.sent || f.kind == w.Kind, f.field, "invalid_format", "Not used by a "+w.Kind+" window.")
	}
	switch w.Kind {
	case "once":
		for _, f := range []struct {
			field string
			sent  notNull[string]
			into  *int64
		}{{"starts_at", b.StartsAt, &w.StartsAt}, {"ends_at", b.EndsAt, &w.EndsAt}} {
			if f.sent.value == nil {
				schedule.require(*f.into != 0, f.field, "required", "Required.")
				continue
			}
			at, err := time.Parse(time.RFC3339, *f.sent.value)
			schedule.require(err == nil, f.field, "invalid_format", "Must be an RFC 3339 time.")
			if err == nil && at.Unix() != *f.into {
				schedule.require(at.After(now), f.field, "out_of_range", "Must be in the future.")
				*f.into = at.Unix()
			}
		}
		schedule.require(w.EndsAt > w.StartsAt, "ends_at", "out_of_range", "Must be after starts_at.")
	case "weekly":
		if sent := b.Weekdays.value; sent != nil {
			w.Weekdays = 0
			for _, day := range *sent {
				at := slices.Index(weekdays, day)
				schedule.require(at >= 0 && w.Weekdays&(1<<at) == 0, "weekdays", "invalid_format", "Must be different days, mon to sun.")
				w.Weekdays |= 1 << max(at, 0)
			}
		}
		set(&w.StartTime, b.StartTime)
		if b.Duration != nil {
			minutes, code := alert.Integer(b.Duration, 1, 10080)
			schedule.require(code == "", "duration_minutes", code, "Must be a whole number from 1 to 10080.")
			w.Minutes = int64(minutes)
		}
		schedule.require(w.Weekdays != 0, "weekdays", "required", "Required.")
		schedule.require(clockText.MatchString(w.StartTime), "start_time", "invalid_format", "Must be HH:MM.")
		schedule.require(w.Minutes != 0, "duration_minutes", "required", "Required.")
	}
	switch {
	case len(bad) > 0:
		return append(bad, schedule...)
	case len(schedule) > 0:
		return refusal{Status: http.StatusUnprocessableEntity, Code: "invalid_schedule", Errors: schedule}
	}
	return nil
}

type windowRun struct {
	StartsAt time.Time `json:"starts_at"`
	EndsAt   time.Time `json:"ends_at"`
}

type windowView struct {
	ID              string         `json:"id"`
	Name            string         `json:"name"`
	Kind            string         `json:"kind"`
	StartsAt        time.Time      `json:"starts_at,omitzero"`
	EndsAt          time.Time      `json:"ends_at,omitzero"`
	Weekdays        []string       `json:"weekdays,omitempty"`
	StartTime       string         `json:"start_time,omitzero"`
	DurationMinutes int64          `json:"duration_minutes,omitzero"`
	Affects         jsontext.Value `json:"affects"`
	Enabled         bool           `json:"enabled"`
	ActiveNow       bool           `json:"active_now"`
	NextRuns        []windowRun    `json:"next_runs"`
	CreatedBy       *userRef       `json:"created_by"`
	CreatedAt       time.Time      `json:"created_at"`
	UpdatedAt       time.Time      `json:"updated_at"`
}

func windowViews(r *http.Request, tx *sqlitex.Tx, id string, now time.Time) ([]windowView, error) {
	stored, err := storeconfig.Windows(r.Context(), tx, id, false)
	if err != nil {
		return nil, err
	}
	zone, err := alert.HubZone(r.Context(), tx)
	if err != nil {
		return nil, err
	}
	out := make([]windowView, len(stored))
	for i, s := range stored {
		v := windowView{ID: s.ID, Name: s.Name, Kind: s.Kind, StartTime: s.StartTime, DurationMinutes: s.Minutes,
			Affects: jsontext.Value(s.Affects), Enabled: s.Enabled, NextRuns: []windowRun{}, CreatedAt: utc(s.CreatedAt), UpdatedAt: utc(s.UpdatedAt)}
		if s.Kind == "once" {
			v.StartsAt, v.EndsAt = utc(s.StartsAt), utc(s.EndsAt)
		}
		for bit, day := range weekdays {
			if s.Weekdays&(1<<bit) != 0 {
				v.Weekdays = append(v.Weekdays, day)
			}
		}
		if s.CreatedBy != "" {
			v.CreatedBy = &userRef{s.CreatedBy, s.CreatedByName}
		}
		for _, run := range alert.Runs(s, now, zone, 3) {
			v.ActiveNow = v.ActiveNow || s.Enabled && !run.From.After(now)
			v.NextRuns = append(v.NextRuns, windowRun{run.From.UTC(), run.To.UTC()})
		}
		out[i] = v
	}
	return out, nil
}

func windowByID(r *http.Request, tx *sqlitex.Tx, id string, now time.Time) (windowView, error) {
	views, err := windowViews(r, tx, id, now)
	if err != nil || id == "" || len(views) == 0 {
		return windowView{}, cmp.Or(err, storeconfig.ErrNotFound)
	}
	return views[0], nil
}

func (v silences) listWindows(w http.ResponseWriter, r *http.Request) error {
	var all []windowView
	if err := v.read(r, func(tx *sqlitex.Tx) (err error) {
		all, err = windowViews(r, tx, "", v.clock.Now())
		return err
	}); err != nil {
		return err
	}
	page, err := paginate(r, all, func(w windowView) string { return w.ID })
	if err != nil {
		return err
	}
	return respond(w, http.StatusOK, page)
}

func (v silences) getWindow(w http.ResponseWriter, r *http.Request) error {
	var out windowView
	if err := v.read(r, func(tx *sqlitex.Tx) (err error) {
		out, err = windowByID(r, tx, r.PathValue("window_id"), v.clock.Now())
		return err
	}); err != nil {
		return err
	}
	return respond(w, http.StatusOK, out)
}

func (v silences) saveWindow(r *http.Request, tx *sqlitex.Tx, window storeconfig.Window, action string, now time.Time) (windowView, error) {
	ctx := r.Context()
	window.UpdatedAt = now.Unix()
	if err := storeconfig.SaveWindow(ctx, tx, window); err != nil {
		return windowView{}, err
	}
	if err := holdOpen(ctx, tx, now); err != nil {
		return windowView{}, err
	}
	view, err := windowByID(r, tx, window.ID, now)
	if err != nil {
		return view, err
	}
	return view, audited(tx, r, now, action, "maintenance_window", window.ID, map[string]any{"name": window.Name})
}

func (v silences) createWindow(w http.ResponseWriter, r *http.Request) error {
	var body notNull[windowBody]
	if err := decode(r, &body); err != nil || body.value == nil {
		return errBody
	}
	var view windowView
	if err := v.change(r, func(tx *sqlitex.Tx, now time.Time) error {
		window := storeconfig.Window{ID: ids.New(ids.Maintenance, now), Enabled: true, CreatedAt: now.Unix(), CreatedBy: principalOf(r).User.ID}
		if err := body.value.apply(&window, now); err != nil {
			return err
		}
		var err error
		view, err = v.saveWindow(r, tx, window, "maintenance.create", now)
		return err
	}); err != nil {
		return err
	}
	return respond(w, http.StatusCreated, view)
}

func (v silences) updateWindow(w http.ResponseWriter, r *http.Request) error {
	var body notNull[windowBody]
	if err := decode(r, &body); err != nil || body.value == nil {
		return errBody
	}
	var view windowView
	if err := v.change(r, func(tx *sqlitex.Tx, now time.Time) error {
		found, err := storeconfig.Windows(r.Context(), tx, r.PathValue("window_id"), false)
		if err != nil || r.PathValue("window_id") == "" || len(found) == 0 {
			return cmp.Or(err, storeconfig.ErrNotFound)
		}
		window := found[0]
		if err := body.value.apply(&window, now); err != nil {
			return err
		}
		view, err = v.saveWindow(r, tx, window, "maintenance.update", now)
		return err
	}); err != nil {
		return err
	}
	return respond(w, http.StatusOK, view)
}

func (v silences) deleteWindow(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("window_id")
	if err := v.change(r, func(tx *sqlitex.Tx, now time.Time) error {
		if err := storeconfig.DeleteWindow(r.Context(), tx, id); err != nil {
			return err
		}
		return audited(tx, r, now, "maintenance.delete", "maintenance_window", id, nil)
	}); err != nil {
		return err
	}
	return noContent(w)
}
