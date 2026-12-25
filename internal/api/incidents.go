package api

import (
	"cmp"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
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

type incidents struct {
	inventory
	auth *auth.Service
}

func IncidentHandlers(db *sqlitex.DB, s *auth.Service, engine *alert.Engine, c clock.Clock, log *slog.Logger) map[string]http.Handler {
	v := incidents{inventory{db: db, engine: engine, clock: c, log: log}, s}
	return jsonHandlers(log, map[string]func(http.ResponseWriter, *http.Request) error{
		"listIncidents":       v.list,
		"getIncidentCounts":   v.summary,
		"getIncident":         v.get,
		"acknowledgeIncident": v.acknowledge,
		"resolveIncident":     v.resolve,
		"reopenIncident":      v.reopen,
		"setRunbookStep":      v.runbookStep,
	})
}

var errTransition = refuse(http.StatusConflict, "invalid_transition")

func incidentFilter(q *query) readmodel.IncidentFilter {
	return readmodel.IncidentFilter{
		HostID:  q.oneOf("host_id", prefixed(ids.Host)),
		GroupID: q.oneOf("group_id", prefixed(ids.Group)),
	}
}

func oneOfWords(words ...string) func(string) bool {
	return func(v string) bool { return slices.Contains(words, v) }
}

func (v incidents) list(w http.ResponseWriter, r *http.Request) error {
	q := query{values: r.URL.Query()}
	f := incidentFilter(&q)
	f.Page = q.page()
	f.Status = q.oneOf("status", oneOfWords("open", "ack", "resolved"))
	f.Severity = q.oneOf("severity", oneOfWords("crit", "warn"))
	f.CheckID = q.oneOf("check_id", prefixed(ids.Check))
	f.RuleID = q.oneOf("rule_id", prefixed(ids.Rule))
	f.IncludeLog = q.oneOf("include_log", oneOfWords("true", "false")) == "true"
	f.Title = q.values.Get("q")
	return newestPage(w, r, v.db, q.bad, func(tx *sqlitex.Tx) ([]jsontext.Value, *readmodel.Position, error) {
		return readmodel.Incidents(r.Context(), tx, v.clock.Now(), f)
	})
}

func (v incidents) summary(w http.ResponseWriter, r *http.Request) error {
	q := query{values: r.URL.Query()}
	f := incidentFilter(&q)
	if q.bad {
		return errBody
	}
	var out readmodel.IncidentCounts
	if err := v.read(r, func(tx *sqlitex.Tx) (err error) {
		out, err = readmodel.CountIncidents(r.Context(), tx, f)
		return err
	}); err != nil {
		return err
	}
	return respond(w, http.StatusOK, out)
}

func runbookSteps(runbook string) []string {
	steps := []string{}
	for line := range strings.Lines(runbook) {
		if step, ok := strings.CutPrefix(strings.TrimRight(line, "\r\n"), "- "); ok {
			steps = append(steps, step)
		}
	}
	return steps
}

func checkedSteps(stored string) (out []int, err error) {
	return out, json.Unmarshal([]byte(stored), &out)
}

func (v incidents) get(w http.ResponseWriter, r *http.Request) error {
	ctx, id := r.Context(), r.PathValue("incident_id")
	var out struct {
		Incident     jsontext.Value         `json:"incident"`
		Runbook      string                 `json:"runbook"`
		RunbookSteps []string               `json:"runbook_steps"`
		CheckedSteps []int                  `json:"checked_steps"`
		Timeline     []jsontext.Value       `json:"timeline"`
		Truncated    bool                   `json:"timeline_truncated"`
		Suppressed   []readmodel.Suppressed `json:"suppressed"`
		Chart        *readmodel.Chart       `json:"chart"`
	}
	if err := v.read(r, func(tx *sqlitex.Tx) error {
		i, err := storeconfig.IncidentByID(ctx, tx, id)
		if err != nil {
			return err
		}
		now := v.clock.Now()
		out.Runbook, out.RunbookSteps = i.Runbook, runbookSteps(i.Runbook)
		if out.CheckedSteps, err = checkedSteps(i.Checked); err != nil {
			return err
		}
		if out.Incident, err = readmodel.Incident(ctx, tx, now, id); err != nil {
			return err
		}
		if out.Timeline, out.Truncated, err = readmodel.Timeline(ctx, tx, id); err != nil {
			return err
		}
		if out.Suppressed, err = readmodel.HeldBack(ctx, tx, id); err != nil {
			return err
		}
		out.Chart, err = readmodel.IncidentChart(ctx, tx, now, id)
		return err
	}); err != nil {
		return err
	}
	return respond(w, http.StatusOK, out)
}

func (v incidents) change(r *http.Request, fn func(*sqlitex.Tx, storeconfig.Incident, time.Time) error) (i storeconfig.Incident, err error) {
	ctx := r.Context()
	err = v.write(ctx, func(tx *sqlitex.Tx, now time.Time) error {
		if err := stillValid(v.auth.ValidIn(ctx, tx, principalOf(r))); err != nil {
			return err
		}
		if i, err = storeconfig.IncidentByID(ctx, tx, r.PathValue("incident_id")); err != nil {
			return err
		}
		return fn(tx, i, now)
	})
	return i, err
}

func actorName(r *http.Request) string {
	p := principalOf(r)
	if p.Token != nil {
		return p.Label()
	}
	return cmp.Or(p.User.DisplayName, p.Label())
}

func byActor(r *http.Request, event, done, note string, now time.Time) storeconfig.Closing {
	return storeconfig.Closing{Event: event, Text: done + " by " + actorName(r) + note, Hot: true,
		ActorUserID: principalOf(r).User.ID, ActorLabel: actorName(r), At: now}
}

func actionNote(r *http.Request) (string, error) {
	var body notNull[struct {
		Note *string `json:"note"`
	}]
	if err := decode(r, &body); err != nil || body.value == nil {
		return "", errBody
	}
	var note string
	if body.value.Note != nil {
		note = *body.value.Note
	}
	var bad invalid
	bad.require(utf8.RuneCountInString(note) <= 500, "note", "too_long", "Must be at most 500 characters.")
	bad.noNUL("note", note)
	if words := strings.Join(strings.Fields(note), " "); words != "" {
		return ": " + words, bad.err()
	}
	return "", bad.err()
}

func (v incidents) respondIncident(w http.ResponseWriter, r *http.Request, id string) error {
	var out jsontext.Value
	if err := v.read(r, func(tx *sqlitex.Tx) (err error) {
		out, err = readmodel.Incident(r.Context(), tx, v.clock.Now(), id)
		return err
	}); err != nil {
		return err
	}
	return respond(w, http.StatusOK, out)
}

func (v incidents) acknowledge(w http.ResponseWriter, r *http.Request) error {
	note, err := actionNote(r)
	if err != nil {
		return err
	}
	changed := false
	i, err := v.change(r, func(tx *sqlitex.Tx, i storeconfig.Incident, now time.Time) (err error) {
		if i.Status == "ack" {
			return nil
		}
		if changed, err = storeconfig.AcknowledgeIncident(r.Context(), tx, i.ID, principalOf(r).User.ID, now); err != nil || !changed {
			return cmp.Or(err, errTransition)
		}
		if err := storeconfig.AddIncidentEvent(r.Context(), tx, i.ID, byActor(r, "acknowledged", "Acknowledged", note, now)); err != nil {
			return err
		}
		return audited(tx, r, now, "incident.acknowledge", "incident", i.ID, nil)
	})
	if err != nil {
		return err
	}
	if changed {
		v.engine.Changed("acknowledged", "ack", i.IncidentRef)
	}
	return v.respondIncident(w, r, i.ID)
}

func (v incidents) resolve(w http.ResponseWriter, r *http.Request) error {
	note, err := actionNote(r)
	if err != nil {
		return err
	}
	var closed []storeconfig.IncidentRef
	i, err := v.change(r, func(tx *sqlitex.Tx, i storeconfig.Incident, now time.Time) (err error) {
		c := byActor(r, "resolved", "Resolved", note, now)
		c.Reason = "manual"
		if closed, err = storeconfig.ResolveIncident(r.Context(), tx, i.ID, c); err != nil || len(closed) == 0 {
			return cmp.Or(err, errTransition)
		}
		return audited(tx, r, now, "incident.resolve", "incident", i.ID, nil)
	})
	if err != nil {
		return err
	}
	v.engine.Closed(r.Context(), closed)
	v.engine.Wake()
	return v.respondIncident(w, r, i.ID)
}

func (v incidents) reopen(w http.ResponseWriter, r *http.Request) error {
	note, err := actionNote(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	i, err := v.change(r, func(tx *sqlitex.Tx, i storeconfig.Incident, now time.Time) error {
		switch {
		case i.Status != "resolved":
			return errTransition
		case i.Other != "":
			return refusal{Status: http.StatusConflict, Code: "conflict", IncidentID: i.Other,
				Detail: "Another incident for the same rule and subject is active."}
		}
		why, err := alert.Unjudged(ctx, tx, i)
		if err != nil {
			return err
		}
		if why != "" {
			return refusal{Status: http.StatusConflict, Code: "subject_not_evaluated", Detail: why}
		}
		if err := storeconfig.ReopenIncident(ctx, tx, i, now); err != nil {
			return err
		}
		if err := storeconfig.AddIncidentEvent(ctx, tx, i.ID, byActor(r, "reopened", "Reopened", note, now)); err != nil {
			return err
		}
		return audited(tx, r, now, "incident.reopen", "incident", i.ID, nil)
	})
	if err != nil {
		return err
	}
	v.engine.Reopened(ctx, i.IncidentRef)
	v.engine.Wake()
	return v.respondIncident(w, r, i.ID)
}

func (v incidents) runbookStep(w http.ResponseWriter, r *http.Request) error {
	var body notNull[struct {
		Checked notNull[bool] `json:"checked"`
	}]
	if err := decode(r, &body); err != nil || body.value == nil {
		return errBody
	}
	want := body.value.Checked.value
	if want == nil {
		return fieldRefused("checked", "required", "Required.")
	}
	step, stepErr := strconv.Atoi(r.PathValue("step"))
	var checked []int
	changed := false
	i, err := v.change(r, func(tx *sqlitex.Tx, i storeconfig.Incident, now time.Time) (err error) {
		if stepErr != nil || step < 0 || step >= len(runbookSteps(i.Runbook)) {
			return refuse(http.StatusUnprocessableEntity, "invalid_step")
		}
		if checked, err = checkedSteps(i.Checked); err != nil {
			return err
		}
		at, has := slices.BinarySearch(checked, step)
		if has == *want {
			return nil
		}
		changed = true
		event, done := "runbook_checked", "checked"
		if *want {
			checked = slices.Insert(checked, at, step)
		} else {
			checked, event, done = slices.Delete(checked, at, at+1), "runbook_unchecked", "unchecked"
		}
		stored, err := json.Marshal(checked)
		if err != nil {
			return err
		}
		if err := storeconfig.SetRunbookChecked(r.Context(), tx, i.ID, string(stored)); err != nil {
			return err
		}
		c := byActor(r, event, fmt.Sprintf("Step %d %s", step+1, done), "", now)
		c.Hot = false
		if err := storeconfig.AddIncidentEvent(r.Context(), tx, i.ID, c); err != nil {
			return err
		}
		return audited(tx, r, now, "incident.runbook_step", "incident", i.ID, map[string]any{"step": step, "checked": *want})
	})
	if err != nil {
		return err
	}
	if changed {
		v.engine.Changed("updated", i.Status, i.IncidentRef)
	}
	return respond(w, http.StatusOK, map[string]any{"checked_steps": checked})
}
