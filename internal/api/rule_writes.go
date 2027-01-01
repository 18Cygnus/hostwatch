package api

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/18cygnus/hostwatch/internal/alert"
	"github.com/18cygnus/hostwatch/internal/httpx"
	"github.com/18cygnus/hostwatch/internal/ids"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/readmodel"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type ruleBody struct {
	Name               notNull[string]                    `json:"name"`
	Urgency            notNull[string]                    `json:"urgency"`
	Enabled            notNull[bool]                      `json:"enabled"`
	Scope              notNull[ruleScope]                 `json:"scope"`
	Params             notNull[map[string]jsontext.Value] `json:"params"`
	ForSeconds         jsontext.Value                     `json:"for_seconds"`
	RemindEverySeconds jsontext.Value                     `json:"remind_every_seconds"`
	NotifyOnClear      notNull[bool]                      `json:"notify_on_clear"`
	IgnoreNoData       notNull[bool]                      `json:"ignore_no_data"`
	Runbook            notNull[string]                    `json:"runbook"`
	ChannelIDs         notNull[[]string]                  `json:"channel_ids"`
}

func (b ruleBody) sent() (fields []string) {
	for field, sent := range map[string]bool{"name": b.Name.value != nil, "urgency": b.Urgency.value != nil,
		"enabled": b.Enabled.value != nil, "scope": b.Scope.value != nil, "params": b.Params.value != nil,
		"for_seconds": b.ForSeconds != nil, "remind_every_seconds": b.RemindEverySeconds != nil,
		"notify_on_clear": b.NotifyOnClear.value != nil, "ignore_no_data": b.IgnoreNoData.value != nil,
		"runbook": b.Runbook.value != nil, "channel_ids": b.ChannelIDs.value != nil} {
		if sent {
			fields = append(fields, field)
		}
	}
	slices.Sort(fields)
	return fields
}

func set[T any](into *T, sent notNull[T]) {
	if sent.value != nil {
		*into = *sent.value
	}
}

func (b ruleBody) apply(r *storeconfig.AlertRule, params alert.Params) error {
	var bad invalid
	set(&r.Name, b.Name)
	set(&r.Urgency, b.Urgency)
	set(&r.Enabled, b.Enabled)
	set(&r.NotifyOnClear, b.NotifyOnClear)
	set(&r.IgnoreNoData, b.IgnoreNoData)
	set(&r.Runbook, b.Runbook)
	bad.length("name", r.Name, 100)
	bad.noNUL("name", r.Name)
	bad.require(utf8.RuneCountInString(r.Runbook) <= 4000, "runbook", "too_long", "Must be at most 4000 characters.")
	bad.noNUL("runbook", r.Runbook)
	_, known := urgencyRank[r.Urgency]
	bad.require(known, "urgency", "invalid_format", "Must be wake, today or log.")
	for _, n := range []struct {
		field string
		raw   jsontext.Value
		into  *int
		most  int
	}{{"for_seconds", b.ForSeconds, &r.ForSeconds, 7200}, {"remind_every_seconds", b.RemindEverySeconds, &r.RemindEverySeconds, 604800}} {
		if n.raw == nil {
			continue
		}
		value, code := alert.Integer(n.raw, 0, n.most)
		bad.require(code == "", n.field, code, fmt.Sprintf("Must be a whole number from 0 to %d.", n.most))
		bad.require(code != "" || n.field != "remind_every_seconds" || value == 0 || value >= storeconfig.MinRemindSeconds,
			n.field, "out_of_range", fmt.Sprintf("Must be 0 or at least %d.", storeconfig.MinRemindSeconds))
		*n.into = value
	}
	problem := "validation_failed"
	if scope := b.Scope.value; scope != nil {
		r.ScopeType, r.ScopeID = scope.Type, ""
		targeted := scope.Type == "group" || scope.Type == "host" || scope.Type == "check"
		if !alert.Kind(r.Kind).Scopes(scope.Type) {
			problem = "scope_mismatch"
			bad.require(false, "scope.type", "invalid_format", "This kind of rule does not take that scope.")
		} else if targeted {
			bad.require(scope.ID != nil && *scope.ID != "", "scope.id", "required", "Required.")
		} else {
			bad.require(scope.ID == nil, "scope.id", "invalid_format", "Must be null for this scope.")
		}
		if scope.ID != nil {
			r.ScopeID = *scope.ID
		}
	}
	var sent map[string]jsontext.Value
	if b.Params.value != nil {
		sent = *b.Params.value
	}
	if params != nil {
		for _, f := range alert.Apply(params, sent) {
			problem = "invalid_params"
			bad = append(bad, httpx.FieldError(f))
		}
	}
	if len(bad) > 0 {
		return refusal{Status: http.StatusUnprocessableEntity, Code: problem, Errors: bad}
	}
	if params == nil {
		return nil
	}
	data, err := json.Marshal(params)
	r.ParamsJSON = string(data)
	return err
}

func fieldRefused(field, code, message string) error {
	return invalid{{Field: field, Code: code, Message: message}}
}

var errNoDestination = refusal{Status: http.StatusUnprocessableEntity, Code: "no_destination",
	Detail: "A wake or today rule needs at least one channel."}

func checkScope(ctx context.Context, tx *sqlitex.Tx, r storeconfig.AlertRule) error {
	if r.ScopeID == "" {
		return nil
	}
	found, err := storeconfig.ScopeExists(ctx, tx, r.ScopeType, r.ScopeID)
	if err == nil && !found {
		err = fieldRefused("scope.id", "invalid_format", "No such "+r.ScopeType+".")
	}
	return err
}

func checkChannels(ctx context.Context, tx *sqlitex.Tx, wanted []string) error {
	unique := slices.Compact(slices.Sorted(slices.Values(wanted)))
	if len(wanted) > 20 || len(unique) != len(wanted) {
		return fieldRefused("channel_ids", "out_of_range", "Must be at most 20 different channels.")
	}
	known, err := storeconfig.ChannelIDs(ctx, tx)
	if err != nil {
		return err
	}
	for _, id := range wanted {
		if !slices.Contains(known, id) {
			return fieldRefused("channel_ids", "invalid_format", "No such channel.")
		}
	}
	return nil
}

func (v rules) create(w http.ResponseWriter, r *http.Request) error {
	var body notNull[struct {
		ruleBody
		Kind      notNull[string] `json:"kind"`
		PresetKey *string         `json:"preset_key"`
	}]
	if err := decode(r, &body); err != nil {
		return err
	}
	in := body.value
	var missing invalid
	missing.require(in.Kind.value != nil, "kind", "required", "Required.")
	missing.require(in.Name.value != nil, "name", "required", "Required.")
	if err := missing.err(); err != nil {
		return err
	}
	kind := alert.Kind(*in.Kind.value)
	if !kind.Valid() {
		return fieldRefused("kind", "invalid_format", "No such kind.")
	}
	if kind == alert.BackupStale {
		return fieldRefused("kind", "invalid_format", "The hub has one backup rule and it already exists.")
	}
	preset := kind.Default()
	rule := storeconfig.AlertRule{Kind: string(kind), Urgency: preset.Urgency, ForSeconds: preset.ForSeconds, Enabled: true,
		ScopeType: "all", RemindEverySeconds: storeconfig.DefaultRemindSeconds, NotifyOnClear: true, Health: "ok"}
	params := alert.Defaults(kind)
	if key := in.PresetKey; key != nil {
		var known bool
		if preset, known = alert.PresetFor(*key); !known {
			return refuse(http.StatusUnprocessableEntity, "unknown_preset")
		}
		if preset.Kind != kind {
			return fieldRefused("kind", "invalid_format", "The preset has another kind.")
		}
		stored, err := preset.Decode()
		if err != nil {
			return err
		}
		params, rule.PresetKey, rule.Safety, rule.Runbook = stored, preset.Key, preset.Safety, preset.Runbook
		rule.Urgency, rule.ForSeconds, rule.RemindEverySeconds = preset.Urgency, preset.ForSeconds, preset.RemindSeconds()
	}
	if err := in.apply(&rule, params); err != nil {
		return err
	}
	ctx := r.Context()
	var view ruleView
	if err := v.write(ctx, func(tx *sqlitex.Tx, now time.Time) error {
		if rule.PresetKey != "" {
			installed, err := storeconfig.AlertRules(ctx, tx, "")
			if err != nil {
				return err
			}
			if slices.ContainsFunc(installed, func(o storeconfig.AlertRule) bool { return o.PresetKey == rule.PresetKey }) {
				return fieldRefused("preset_key", "invalid_format", "This preset is already installed.")
			}
		}
		if err := checkScope(ctx, tx, rule); err != nil {
			return err
		}
		var channels []string
		var err error
		switch {
		case in.ChannelIDs.value != nil:
			channels = *in.ChannelIDs.value
			err = checkChannels(ctx, tx, channels)
		case rule.Urgency != "log":
			channels, err = storeconfig.DefaultChannels(ctx, tx, rule.Urgency)
		}
		if err != nil {
			return err
		}
		if rule.Urgency != "log" && len(channels) == 0 {
			return errNoDestination
		}
		rule.ID, rule.LastEditorID = ids.New(ids.Rule, now), principalOf(r).User.ID
		rule.CreatedAt, rule.UpdatedAt = now.Unix(), now.Unix()
		if err := storeconfig.SaveAlertRule(ctx, tx, rule); err != nil {
			return err
		}
		if err := storeconfig.BindRuleChannels(ctx, tx, rule.ID, channels, now.Unix()); err != nil {
			return err
		}
		if view, err = v.view(ctx, tx, rule.ID, now); err != nil {
			return err
		}
		return audited(tx, r, now, "alert_rule.create", "alert_rule", rule.ID, map[string]any{"fields": in.sent(), "kind": rule.Kind})
	}); err != nil {
		return err
	}
	v.changed(ctx, view.ID, view.Status.State, nil)
	return respond(w, http.StatusCreated, view)
}

func (v rules) changed(ctx context.Context, ruleID, state string, closed []storeconfig.IncidentRef) {
	v.engine.Closed(ctx, closed)
	v.publish("rule.state_changed", alert.RuleStateChanged{RuleID: ruleID, State: state})
}

func closeRules(ctx context.Context, tx *sqlitex.Tx, r *http.Request, ruleOrScopeID, reason, what string, now time.Time) ([]storeconfig.IncidentRef, error) {
	return storeconfig.CloseRuleIncidents(ctx, tx, ruleOrScopeID, storeconfig.Closing{Reason: reason, Event: "resolved",
		Text: "Closed because the rule was " + what, ActorUserID: principalOf(r).User.ID, ActorLabel: actorName(r), At: now})
}

func metricOf(p alert.Params) string {
	if metric, ok := p.(*alert.MetricThresholdParams); ok {
		return metric.Metric
	}
	return ""
}

func (v rules) update(w http.ResponseWriter, r *http.Request) error {
	var body notNull[ruleBody]
	if err := decode(r, &body); err != nil {
		return err
	}
	in, ctx, id := body.value, r.Context(), r.PathValue("rule_id")
	var (
		view   ruleView
		closed []storeconfig.IncidentRef
		fields []string
	)
	if err := v.write(ctx, func(tx *sqlitex.Tx, now time.Time) error {
		found, err := alert.Rules(ctx, tx, id)
		if err != nil {
			return err
		}
		if len(found) == 0 {
			return storeconfig.ErrNotFound
		}
		old, params := found[0].AlertRule, found[0].Params
		if old.System {
			var bad invalid
			for _, field := range in.sent() {
				bad.require(field == "urgency" || field == "channel_ids", field, "unknown_field", "A system rule only takes urgency and channel_ids.")
			}
			if err := bad.err(); err != nil {
				return err
			}
		}
		before := old.ParamsJSON
		switch {
		case params != nil:
			data, err := json.Marshal(params)
			if err != nil {
				return err
			}
			before = string(data)
		case in.Params.value != nil:
			params = alert.Defaults(alert.Kind(old.Kind))
		}
		rule, metric := old, metricOf(params)
		if err := in.apply(&rule, params); err != nil {
			return err
		}
		if in.Scope.value != nil || rule.Enabled && !old.Enabled {
			if err := checkScope(ctx, tx, rule); err != nil {
				return err
			}
			if rule.Health == "broken" {
				rule.Health, rule.HealthMessage = "ok", ""
			}
		}
		bound, err := storeconfig.RuleChannels(ctx, tx, id)
		if err != nil {
			return err
		}
		var current []string
		for _, c := range bound[id] {
			current = append(current, c.ID)
		}
		channels := current
		if sent := in.ChannelIDs.value; sent != nil {
			if err := checkChannels(ctx, tx, *sent); err != nil {
				return err
			}
			channels = *sent
		}
		if rule.Urgency != "log" && len(channels) == 0 && (old.Urgency == "log" || in.ChannelIDs.value != nil) {
			return errNoDestination
		}
		rebound := !slices.Equal(slices.Sorted(slices.Values(current)), slices.Sorted(slices.Values(channels)))
		for field, changed := range map[string]bool{"name": rule.Name != old.Name, "urgency": rule.Urgency != old.Urgency,
			"enabled": rule.Enabled != old.Enabled, "scope": rule.ScopeType != old.ScopeType || rule.ScopeID != old.ScopeID,
			"params": rule.ParamsJSON != before, "for_seconds": rule.ForSeconds != old.ForSeconds,
			"remind_every_seconds": rule.RemindEverySeconds != old.RemindEverySeconds,
			"notify_on_clear":      rule.NotifyOnClear != old.NotifyOnClear, "ignore_no_data": rule.IgnoreNoData != old.IgnoreNoData,
			"runbook": rule.Runbook != old.Runbook, "channel_ids": rebound} {
			if changed {
				fields = append(fields, field)
			}
		}
		if len(fields) == 0 {
			view, err = v.view(ctx, tx, id, now)
			return err
		}
		slices.Sort(fields)
		if old.Enabled && !rule.Enabled {
			if closed, err = closeRules(ctx, tx, r, id, "rule_disabled", "switched off", now); err != nil {
				return err
			}
		}
		rule.LastEditorID, rule.UpdatedAt = principalOf(r).User.ID, now.Unix()
		if err := storeconfig.SaveAlertRule(ctx, tx, rule); err != nil {
			return err
		}
		if rebound {
			if err := storeconfig.BindRuleChannels(ctx, tx, id, channels, now.Unix()); err != nil {
				return err
			}
		}
		if rule.Enabled != old.Enabled || rule.ScopeType != old.ScopeType || rule.ScopeID != old.ScopeID || metricOf(params) != metric {
			v.engine.Reset(id)
		}
		if view, err = v.view(ctx, tx, id, now); err != nil {
			return err
		}
		meta := map[string]any{"fields": fields, "incidents_closed": len(closed)}
		if rule.Enabled != old.Enabled {
			meta["enabled"] = rule.Enabled
		}
		if rebound {
			meta["channel_ids"] = channels
		}
		return audited(tx, r, now, "alert_rule.update", "alert_rule", id, meta)
	}); err != nil {
		return err
	}
	if len(fields) > 0 {
		v.changed(ctx, id, view.Status.State, closed)
	}
	return respond(w, http.StatusOK, view)
}

func (v rules) delete(w http.ResponseWriter, r *http.Request) error {
	ctx, id := r.Context(), r.PathValue("rule_id")
	var closed []storeconfig.IncidentRef
	if err := v.write(ctx, func(tx *sqlitex.Tx, now time.Time) error {
		found, err := storeconfig.AlertRules(ctx, tx, id)
		if err != nil {
			return err
		}
		if len(found) == 0 {
			return storeconfig.ErrNotFound
		}
		if found[0].System {
			return refuse(http.StatusConflict, "system_rule")
		}
		closed, err = closeRules(ctx, tx, r, id, "rule_deleted", "deleted", now)
		if err != nil {
			return err
		}
		if err := storeconfig.DeleteAlertRule(ctx, tx, id); err != nil {
			return err
		}
		if err := audited(tx, r, now, "alert_rule.delete", "alert_rule", id, map[string]any{"name": found[0].Name, "incidents_closed": len(closed)}); err != nil {
			return err
		}
		v.engine.Reset(id)
		return nil
	}); err != nil {
		return err
	}
	v.changed(ctx, id, "off", closed)
	return noContent(w)
}

type firingHost struct {
	Host  readmodel.HostRef `json:"host"`
	Value float64           `json:"value"`
}

func (v rules) preview(w http.ResponseWriter, r *http.Request) error {
	var body notNull[struct {
		Kind       notNull[string]                    `json:"kind"`
		Scope      notNull[ruleScope]                 `json:"scope"`
		Params     notNull[map[string]jsontext.Value] `json:"params"`
		ForSeconds jsontext.Value                     `json:"for_seconds"`
		Urgency    notNull[string]                    `json:"urgency"`
	}]
	if err := decode(r, &body); err != nil {
		return err
	}
	in := body.value
	var missing invalid
	missing.require(in.Kind.value != nil, "kind", "required", "Required.")
	missing.require(in.Params.value != nil, "params", "required", "Required.")
	if err := missing.err(); err != nil {
		return err
	}
	kind := alert.Kind(*in.Kind.value)
	if !kind.Valid() {
		return fieldRefused("kind", "invalid_format", "No such kind.")
	}
	rule := storeconfig.AlertRule{Name: "preview", Kind: string(kind), Urgency: kind.Default().Urgency, ScopeType: kind.Scope()}
	params := alert.Defaults(kind)
	draft := ruleBody{Scope: in.Scope, Params: in.Params, ForSeconds: in.ForSeconds, Urgency: in.Urgency}
	if err := draft.apply(&rule, params); err != nil {
		return err
	}
	var hosts []*readmodel.Host
	if err := v.read(r, func(tx *sqlitex.Tx) (err error) {
		if hosts, err = readmodel.Hosts(r.Context(), tx, "", v.clock.Now()); err != nil {
			return err
		}
		return readmodel.Disks(r.Context(), tx, hosts, v.engine.FullIn)
	}); err != nil {
		return err
	}
	slices.SortFunc(hosts, func(a, b *readmodel.Host) int { return strings.Compare(a.Name, b.Name) })
	metric, _ := params.(*alert.MetricThresholdParams)
	firing, inScope := []firingHost{}, 0
	for _, h := range hosts {
		if rule.ScopeType != "all" && rule.ScopeID != h.ID && rule.ScopeID != h.Group.ID {
			continue
		}
		inScope++
		if metric == nil || h.Paused || h.Latest == nil {
			continue
		}
		if value, breached := metric.Breach(h.Latest); breached {
			firing = append(firing, firingHost{readmodel.HostRef{ID: h.ID, Name: h.Name}, value})
		}
	}
	hostScope := rule.ScopeType == "all" || rule.ScopeType == "group" || rule.ScopeType == "host"
	return respond(w, http.StatusOK, map[string]any{"firing_now": firing, "no_hosts_in_scope": hostScope && inScope == 0})
}
