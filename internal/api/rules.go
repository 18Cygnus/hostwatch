package api

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/18cygnus/hostwatch/internal/alert"
	"github.com/18cygnus/hostwatch/internal/clock"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/readmodel"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const defaultRemind = 14400

var (
	urgencyRank = map[string]int{"wake": 0, "today": 1, "log": 2}
	ruleStates  = []string{"", "ok", "pending", "firing", "muted", "off"}
)

type rules struct {
	inventory
	publish func(string, any)
}

func RuleHandlers(db *sqlitex.DB, publish func(string, any), c clock.Clock, log *slog.Logger) map[string]http.Handler {
	v := rules{inventory{db: db, clock: c, log: log}, publish}
	return jsonHandlers(log, map[string]func(http.ResponseWriter, *http.Request) error{
		"listAlertRules":      v.list,
		"getAlertRule":        v.get,
		"createAlertRule":     v.create,
		"updateAlertRule":     v.update,
		"deleteAlertRule":     v.delete,
		"previewAlertRule":    v.preview,
		"listRulePresets":     v.presets,
		"getAlertRuleHistory": v.history,
	})
}

type ruleScope struct {
	Type string  `json:"type"`
	ID   *string `json:"id"`
}

type channelRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
}

type ruleView struct {
	ID                 string                `json:"id"`
	PresetKey          *string               `json:"preset_key"`
	Kind               string                `json:"kind"`
	IsSystem           bool                  `json:"is_system"`
	Safety             bool                  `json:"safety"`
	Name               string                `json:"name"`
	Urgency            string                `json:"urgency"`
	Enabled            bool                  `json:"enabled"`
	Scope              ruleScope             `json:"scope"`
	Params             map[string]any        `json:"params"`
	ForSeconds         int                   `json:"for_seconds"`
	RemindEverySeconds int                   `json:"remind_every_seconds"`
	NotifyOnClear      bool                  `json:"notify_on_clear"`
	IgnoreNoData       bool                  `json:"ignore_no_data"`
	Runbook            string                `json:"runbook"`
	Channels           []channelRef          `json:"channels"`
	Status             *readmodel.RuleStatus `json:"status"`
	CreatedAt          time.Time             `json:"created_at"`
	UpdatedAt          time.Time             `json:"updated_at"`
}

func ruleParams(ctx context.Context, tx *sqlitex.Tx, r storeconfig.AlertRule) (alert.Params, error) {
	params, err := alert.Stored(alert.Kind(r.Kind), r.ParamsJSON)
	if backup, ok := params.(*alert.BackupStaleParams); ok && err == nil {
		backup.MaxAgeHours, err = storeconfig.StaleAfterHours(ctx, tx)
	}
	return params, err
}

func (v rules) views(ctx context.Context, tx *sqlitex.Tx, id string, now time.Time) ([]ruleView, error) {
	stored, err := storeconfig.AlertRules(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	channels, err := storeconfig.RuleChannels(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	statuses, err := readmodel.RuleStatuses(ctx, tx, id, now)
	if err != nil {
		return nil, err
	}
	out := make([]ruleView, len(stored))
	for i, r := range stored {
		params, err := ruleParams(ctx, tx, r)
		if err != nil {
			return nil, err
		}
		out[i] = ruleView{ID: r.ID, PresetKey: optional(r.PresetKey), Kind: r.Kind, IsSystem: r.System, Safety: r.Safety,
			Name: r.Name, Urgency: r.Urgency, Enabled: r.Enabled, Scope: ruleScope{r.ScopeType, optional(r.ScopeID)},
			Params: params.View(), ForSeconds: r.ForSeconds, RemindEverySeconds: r.RemindEverySeconds,
			NotifyOnClear: r.NotifyOnClear, IgnoreNoData: r.IgnoreNoData, Runbook: r.Runbook, Channels: []channelRef{},
			Status: statuses[r.ID], CreatedAt: utc(r.CreatedAt), UpdatedAt: utc(r.UpdatedAt)}
		for _, c := range channels[r.ID] {
			out[i].Channels = append(out[i].Channels, channelRef(c))
		}
	}
	return out, nil
}

func (v rules) view(ctx context.Context, tx *sqlitex.Tx, id string, now time.Time) (ruleView, error) {
	views, err := v.views(ctx, tx, id, now)
	if err != nil {
		return ruleView{}, err
	}
	if len(views) == 0 {
		return ruleView{}, storeconfig.ErrNotFound
	}
	return views[0], nil
}

type ruleSummary struct {
	Total         int `json:"total"`
	Firing        int `json:"firing"`
	Muted         int `json:"muted"`
	Off           int `json:"off"`
	LogOnlyFiring int `json:"log_only_firing"`
}

func (v rules) list(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	state, urgency, needle := q.Get("state"), q.Get("urgency"), strings.ToLower(q.Get("q"))
	if _, known := urgencyRank[urgency]; !slices.Contains(ruleStates, state) || urgency != "" && !known {
		return errBody
	}
	var views []ruleView
	if err := v.read(r, func(tx *sqlitex.Tx) (err error) {
		views, err = v.views(r.Context(), tx, "", v.clock.Now())
		return err
	}); err != nil {
		return err
	}
	summary := ruleSummary{Total: len(views)}
	for _, rule := range views {
		switch rule.Status.State {
		case "firing":
			summary.Firing++
			if rule.Urgency == "log" {
				summary.LogOnlyFiring++
			}
		case "muted":
			summary.Muted++
		case "off":
			summary.Off++
		}
	}
	views = slices.DeleteFunc(views, func(rule ruleView) bool {
		return state != "" && rule.Status.State != state || urgency != "" && rule.Urgency != urgency ||
			!strings.Contains(strings.ToLower(rule.Name), needle)
	})
	page, err := paginate(r, views, func(rule ruleView) string {
		quiet := 1
		if rule.Status.State == "firing" {
			quiet = 0
		}
		return fmt.Sprintf("%d%d%s\x00%s", quiet, urgencyRank[rule.Urgency], strings.ToLower(rule.Name), rule.ID)
	})
	if err != nil {
		return err
	}
	return respond(w, http.StatusOK, struct {
		Items      []ruleView  `json:"items"`
		NextCursor *string     `json:"next_cursor"`
		Summary    ruleSummary `json:"summary"`
	}{page.Items, page.NextCursor, summary})
}

func (v rules) get(w http.ResponseWriter, r *http.Request) error {
	var view ruleView
	if err := v.read(r, func(tx *sqlitex.Tx) (err error) {
		view, err = v.view(r.Context(), tx, r.PathValue("rule_id"), v.clock.Now())
		return err
	}); err != nil {
		return err
	}
	return respond(w, http.StatusOK, view)
}

type presetRule struct {
	Name               string         `json:"name"`
	Kind               alert.Kind     `json:"kind"`
	PresetKey          string         `json:"preset_key"`
	Urgency            string         `json:"urgency"`
	Enabled            bool           `json:"enabled"`
	Scope              ruleScope      `json:"scope"`
	Params             map[string]any `json:"params"`
	ForSeconds         int            `json:"for_seconds"`
	RemindEverySeconds int            `json:"remind_every_seconds"`
	NotifyOnClear      bool           `json:"notify_on_clear"`
	IgnoreNoData       bool           `json:"ignore_no_data"`
	Runbook            string         `json:"runbook"`
}

type presetView struct {
	Key               string      `json:"key"`
	Name              string      `json:"name"`
	Description       string      `json:"description"`
	DefaultEnabled    bool        `json:"default_enabled"`
	Available         bool        `json:"available"`
	UnavailableReason *string     `json:"unavailable_reason"`
	InstalledRuleID   *string     `json:"installed_rule_id"`
	Rule              *presetRule `json:"rule,omitzero"`
}

func (v rules) presets(w http.ResponseWriter, r *http.Request) error {
	var stored []storeconfig.AlertRule
	if err := v.read(r, func(tx *sqlitex.Tx) (err error) {
		stored, err = storeconfig.AlertRules(r.Context(), tx, "")
		return err
	}); err != nil {
		return err
	}
	installed := map[string]*string{}
	for _, rule := range stored {
		installed[rule.PresetKey] = &rule.ID
	}
	var items []presetView
	for _, p := range alert.Presets {
		view := presetView{Key: p.Key, Name: p.Name, Description: p.Description, DefaultEnabled: p.Enabled,
			Available: p.Unavailable == "", UnavailableReason: optional(p.Unavailable), InstalledRuleID: installed[p.Key]}
		if view.Available {
			params, err := alert.Stored(p.Kind, p.Params)
			if err != nil {
				return err
			}
			scope := "all"
			if p.Kind == alert.BackupStale {
				scope = "hub"
			}
			view.Rule = &presetRule{Name: p.Name, Kind: p.Kind, PresetKey: p.Key, Urgency: p.Urgency, Enabled: p.Enabled,
				Scope: ruleScope{Type: scope}, Params: params.View(), ForSeconds: p.ForSeconds, RemindEverySeconds: defaultRemind,
				NotifyOnClear: true, Runbook: p.Runbook}
		}
		items = append(items, view)
	}
	return respond(w, http.StatusOK, map[string]any{"items": items})
}

func (v rules) history(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("rule_id")
	var episodes []readmodel.Episode
	var slots []int
	if err := v.read(r, func(tx *sqlitex.Tx) error {
		found, err := storeconfig.AlertRules(r.Context(), tx, id)
		if err != nil {
			return err
		}
		if len(found) == 0 {
			return storeconfig.ErrNotFound
		}
		episodes, slots, err = readmodel.RuleEpisodes(r.Context(), tx, id, v.clock.Now())
		return err
	}); err != nil {
		return err
	}
	return respond(w, http.StatusOK, map[string]any{"episodes": episodes, "fired_slots_7d": slots})
}
