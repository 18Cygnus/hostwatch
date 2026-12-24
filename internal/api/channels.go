package api

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/18cygnus/hostwatch/internal/auth"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/httpx"
	"github.com/18cygnus/hostwatch/internal/ids"
	"github.com/18cygnus/hostwatch/internal/netguard"
	"github.com/18cygnus/hostwatch/internal/notify"
	"github.com/18cygnus/hostwatch/internal/secrets"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/readmodel"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const (
	sendTimeout    = 10 * time.Second
	resolveTimeout = 5 * time.Second
	testEvery      = 12 * time.Second
	testBurst      = 5
)

type channels struct {
	inventory
	auth    *auth.Service
	key     secrets.Key
	guard   *netguard.Guard
	publish func(string, any)
	tests   *httpx.Limiter
}

func ChannelHandlers(db *sqlitex.DB, s *auth.Service, key secrets.Key, guard *netguard.Guard, publish func(string, any), c clock.Clock, log *slog.Logger) map[string]http.Handler {
	v := channels{inventory{db: db, clock: c, log: log}, s, key, guard, publish, httpx.NewLimiter(c, testEvery, testBurst, limiterSize)}
	return jsonHandlers(log, map[string]func(http.ResponseWriter, *http.Request) error{
		"listChannels":  v.list,
		"getChannel":    v.get,
		"createChannel": v.create,
		"updateChannel": v.update,
		"deleteChannel": v.delete,
		"testChannel":   v.test,
	})
}

type channelView struct {
	ID               string            `json:"id"`
	Name             string            `json:"name"`
	Type             string            `json:"type"`
	Enabled          bool              `json:"enabled"`
	DefaultUrgencies []string          `json:"default_urgencies"`
	NeedsReentry     bool              `json:"needs_reentry"`
	Summary          string            `json:"summary"`
	Config           map[string]string `json:"config,omitzero"`
	RevealedTopic    string            `json:"revealed_topic,omitzero"`
	SecretHints      map[string]string `json:"secret_hints,omitzero"`
	LastTestAt       *time.Time        `json:"last_test_at"`
	LastTestOK       *bool             `json:"last_test_ok"`
	LastSuccessAt    *time.Time        `json:"last_success_at"`
	LastError        *string           `json:"last_error"`
	LastErrorAt      *time.Time        `json:"last_error_at"`
	RuleCount        int               `json:"rule_count"`
	CreatedAt        time.Time         `json:"created_at"`
	UpdatedAt        time.Time         `json:"updated_at"`
}

func instant(seconds int64) *time.Time {
	if seconds == 0 {
		return nil
	}
	t := utc(seconds)
	return &t
}

func (v channels) open(c storeconfig.Channel) (notify.Config, bool) {
	config, known := notify.New(c.Type)
	if !known {
		return nil, false
	}
	data, err := v.key.Open(secrets.ChannelConfig(c.ID), c.ConfigEnc)
	return config, err == nil && json.Unmarshal(data, config) == nil
}

func (v channels) view(r *http.Request, c storeconfig.Channel) channelView {
	out := channelView{ID: c.ID, Name: c.Name, Type: c.Type, Enabled: c.Enabled, DefaultUrgencies: c.DefaultUrgencies,
		NeedsReentry: c.NeedsReentry, Summary: c.Summary, LastTestAt: instant(c.LastTestAt), LastTestOK: c.LastTestOK,
		LastSuccessAt: instant(c.LastSuccessAt), LastError: optional(c.LastError), LastErrorAt: instant(c.LastErrorAt),
		RuleCount: c.Rules, CreatedAt: utc(c.CreatedAt), UpdatedAt: utc(c.UpdatedAt)}
	if principalOf(r).User.Role == "admin" {
		out.SecretHints = c.Hints
		if config, ok := v.open(c); ok {
			out.Config = config.Public()
		}
	}
	return out
}

func (v channels) one(ctx context.Context, tx *sqlitex.Tx, id string) (storeconfig.Channel, error) {
	found, err := storeconfig.Channels(ctx, tx, id)
	if err != nil || len(found) == 0 {
		return storeconfig.Channel{}, cmp.Or(err, storeconfig.ErrNotFound)
	}
	return found[0], nil
}

func (v channels) list(w http.ResponseWriter, r *http.Request) error {
	var stored []storeconfig.Channel
	if err := v.read(r, func(tx *sqlitex.Tx) (err error) {
		stored, err = storeconfig.Channels(r.Context(), tx, "")
		return err
	}); err != nil {
		return err
	}
	page, err := paginate(r, stored, func(c storeconfig.Channel) string { return strings.ToLower(c.Name) + "\x00" + c.ID })
	if err != nil {
		return err
	}
	items := make([]channelView, len(page.Items))
	for i, c := range page.Items {
		items[i] = v.view(r, c)
	}
	return respond(w, http.StatusOK, listPage[channelView]{items, page.NextCursor})
}

func (v channels) get(w http.ResponseWriter, r *http.Request) error {
	var stored storeconfig.Channel
	if err := v.read(r, func(tx *sqlitex.Tx) (err error) {
		stored, err = v.one(r.Context(), tx, r.PathValue("channel_id"))
		return err
	}); err != nil {
		return err
	}
	return respond(w, http.StatusOK, v.view(r, stored))
}

type channelBody struct {
	Name             notNull[string]         `json:"name"`
	Enabled          notNull[bool]           `json:"enabled"`
	DefaultUrgencies notNull[[]string]       `json:"default_urgencies"`
	Config           notNull[jsontext.Value] `json:"config"`
}

func (b channelBody) apply(c *storeconfig.Channel) error {
	var bad invalid
	set(&c.Name, b.Name)
	set(&c.Enabled, b.Enabled)
	bad.length("name", c.Name, 100)
	bad.noNUL("name", c.Name)
	if sent := b.DefaultUrgencies.value; sent != nil {
		unique := slices.Compact(slices.Sorted(slices.Values(*sent)))
		bad.require(len(unique) == len(*sent) && !slices.ContainsFunc(unique, func(u string) bool { return u != "wake" && u != "today" }),
			"default_urgencies", "invalid_format", "Must be wake, today or both.")
		c.DefaultUrgencies = unique
	}
	return bad.err()
}

func (b channelBody) config(into notify.Config) (sent map[string]jsontext.Value, err error) {
	raw := *b.Config.value
	if json.Unmarshal(raw, &sent) != nil || json.Unmarshal(raw, into, json.RejectUnknownMembers(true)) != nil {
		return nil, errBody
	}
	into.Normalize()
	return sent, nil
}

func unusable(code string, issues ...notify.Issue) error {
	out := refusal{Status: http.StatusUnprocessableEntity, Code: code}
	for _, i := range issues {
		out.Errors = append(out.Errors, httpx.FieldError{Field: "config." + i.Field, Code: i.Code, Message: i.Message})
	}
	return out
}

func (v channels) reachable(ctx context.Context, config notify.Config) error {
	field, to := config.Destination()
	if to == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, resolveTimeout)
	defer cancel()
	err := v.guard.CheckURL(ctx, to)
	var refused *netguard.Error
	switch {
	case errors.Is(err, netguard.ErrCredentials):
		return unusable("target_has_credentials", notify.Issue{Field: field, Code: "invalid_format", Message: "Must not carry a user name or password."})
	case errors.Is(err, netguard.ErrInvalidTarget):
		return unusable("invalid_config", notify.Issue{Field: field, Code: "invalid_format", Message: "Must be an http or https URL with an ASCII host name."})
	case errors.As(err, &refused) && refused.Code == netguard.BlockedTarget:
		return unusable("target_blocked", notify.Issue{Field: field, Code: "invalid_format", Message: "The hub does not connect to this address."})
	}
	return nil
}

func (v channels) seal(c *storeconfig.Channel, config notify.Config) error {
	if issues := config.Check(); len(issues) > 0 {
		return unusable("invalid_config", issues...)
	}
	data, err := json.Marshal(config)
	if err != nil {
		return err
	}
	c.ConfigEnc, c.KeyID, c.NeedsReentry = v.key.Seal(secrets.ChannelConfig(c.ID), data), v.key.ID(), false
	c.Summary, c.Hints = config.Summary(), map[string]string{}
	for name, secret := range config.Secrets() {
		hint := []rune(secret)
		if len(hint) < 8 {
			hint = nil
		}
		c.Hints[name] = string(hint[max(0, len(hint)-4):])
	}
	return nil
}

func freeChannelName(ctx context.Context, tx *sqlitex.Tx, c storeconfig.Channel) error {
	stored, err := storeconfig.Channels(ctx, tx, "")
	if err == nil && slices.ContainsFunc(stored, func(o storeconfig.Channel) bool { return o.ID != c.ID && strings.EqualFold(o.Name, c.Name) }) {
		err = refuse(http.StatusConflict, "channel_name_taken")
	}
	return err
}

func (v channels) authorized(r *http.Request, fn func(*sqlitex.Tx, time.Time) error) error {
	ctx := r.Context()
	return v.write(ctx, func(tx *sqlitex.Tx, now time.Time) error {
		if err := v.stillSignedIn(r); err != nil {
			return err
		}
		return fn(tx, now)
	})
}

func (v channels) stillSignedIn(r *http.Request) error {
	valid, err := v.auth.Valid(r.Context(), principalOf(r))
	if err == nil && !valid {
		err = auth.ErrUnauthenticated
	}
	return err
}

type rulesBound struct {
	ids      []string
	statuses map[string]*readmodel.RuleStatus
}

func (b *rulesBound) read(ctx context.Context, tx *sqlitex.Tx, now time.Time, ids []string) (err error) {
	b.ids = ids
	b.statuses, err = readmodel.RuleStatuses(ctx, tx, "", now)
	return err
}

func (v channels) changed(rules rulesBound) {
	for _, id := range rules.ids {
		v.publish("rule.state_changed", ruleStateChanged{id, rules.statuses[id].State})
	}
	v.publish("hub.status_changed", struct{}{})
}

func (v channels) create(w http.ResponseWriter, r *http.Request) error {
	var body notNull[struct {
		channelBody
		Type notNull[string] `json:"type"`
	}]
	if err := decode(r, &body); err != nil {
		return err
	}
	in, ctx := body.value, r.Context()
	var missing invalid
	missing.require(in.Name.value != nil, "name", "required", "Required.")
	missing.require(in.Type.value != nil, "type", "required", "Required.")
	missing.require(in.Config.value != nil, "config", "required", "Required.")
	if err := missing.err(); err != nil {
		return err
	}
	config, known := notify.New(*in.Type.value)
	if !known {
		return fieldRefused("type", "invalid_format", "No such channel type.")
	}
	now := v.clock.Now()
	stored := storeconfig.Channel{ID: ids.New(ids.Channel, now), Type: *in.Type.value, Enabled: true, CreatedBy: principalOf(r).User.ID}
	if err := in.apply(&stored); err != nil {
		return err
	}
	if _, err := in.config(config); err != nil {
		return err
	}
	ntfy, isNtfy := config.(*notify.Ntfy)
	if isNtfy && ntfy.Topic == "" {
		ntfy.Topic = rand.Text()[:16]
	}
	if err := v.reachable(ctx, config); err != nil {
		return err
	}
	if err := v.seal(&stored, config); err != nil {
		return err
	}
	var view channelView
	var rules rulesBound
	if err := v.authorized(r, func(tx *sqlitex.Tx, now time.Time) error {
		if err := freeChannelName(ctx, tx, stored); err != nil {
			return err
		}
		stored.CreatedAt, stored.UpdatedAt = now.Unix(), now.Unix()
		if err := storeconfig.SaveChannel(ctx, tx, stored); err != nil {
			return err
		}
		bound, err := storeconfig.BindUrgencies(ctx, tx, stored.ID, stored.DefaultUrgencies, now.Unix())
		if err != nil {
			return err
		}
		if _, _, err := storeconfig.ScanSecrets(tx, v.key.ID()); err != nil {
			return err
		}
		if err := rules.read(ctx, tx, now, bound); err != nil {
			return err
		}
		saved, err := v.one(ctx, tx, stored.ID)
		if err != nil {
			return err
		}
		view = v.view(r, saved)
		return audited(tx, r, now, "channel.create", "channel", stored.ID,
			map[string]any{"name": stored.Name, "type": stored.Type, "rules_bound": len(bound)})
	}); err != nil {
		return err
	}
	if isNtfy {
		view.RevealedTopic = ntfy.Topic
	}
	v.changed(rules)
	return respond(w, http.StatusCreated, view)
}

func (v channels) reconfigure(c *storeconfig.Channel, patch channelBody) (revealed string, changed bool, err error) {
	old, readable := v.open(*c)
	config, _ := notify.New(c.Type)
	if readable {
		config, _ = v.open(*c)
	}
	sent, err := patch.config(config)
	if err != nil {
		return "", false, err
	}
	field, to := config.Destination()
	if _, from := old.Destination(); !readable || from != to {
		required := slices.Collect(maps.Keys(c.Hints))
		if field != "" {
			required = append(required, field)
		}
		slices.Sort(required)
		var again []notify.Issue
		for _, name := range slices.Compact(required) {
			if _, ok := sent[name]; !ok {
				again = append(again, notify.Issue{Field: name, Code: "required", Message: "Send it again: the address changed or the stored secrets cannot be read."})
			}
		}
		if len(again) > 0 {
			return "", false, unusable("secret_required", again...)
		}
	}
	var before []byte
	topic := ""
	if readable {
		if ntfy, ok := old.(*notify.Ntfy); ok {
			topic = ntfy.Topic
		}
		if before, err = json.Marshal(old); err != nil {
			return "", false, err
		}
	}
	after, err := json.Marshal(config)
	if err != nil || string(before) == string(after) {
		return "", false, err
	}
	if ntfy, ok := config.(*notify.Ntfy); ok && ntfy.Topic != topic {
		revealed = ntfy.Topic
	}
	return revealed, true, v.seal(c, config)
}

func (v channels) update(w http.ResponseWriter, r *http.Request) error {
	var body notNull[channelBody]
	if err := decode(r, &body); err != nil {
		return err
	}
	in, ctx, id := body.value, r.Context(), r.PathValue("channel_id")
	if in.Config.value != nil {
		var kind string
		if err := v.read(r, func(tx *sqlitex.Tx) error {
			stored, err := v.one(ctx, tx, id)
			kind = stored.Type
			return err
		}); err != nil {
			return err
		}
		probe, _ := notify.New(kind)
		sent, err := in.config(probe)
		if err != nil {
			return err
		}
		if field, _ := probe.Destination(); sent[field] != nil {
			if err := v.reachable(ctx, probe); err != nil {
				return err
			}
		}
	}
	var view channelView
	var rules rulesBound
	var fields []string
	var revealed string
	if err := v.authorized(r, func(tx *sqlitex.Tx, now time.Time) error {
		old, err := v.one(ctx, tx, id)
		if err != nil {
			return err
		}
		next := old
		if err := in.apply(&next); err != nil {
			return err
		}
		if err := freeChannelName(ctx, tx, next); err != nil {
			return err
		}
		var rewritten bool
		if in.Config.value != nil {
			if revealed, rewritten, err = v.reconfigure(&next, *in); err != nil {
				return err
			}
		}
		for field, changed := range map[string]bool{"name": next.Name != old.Name, "enabled": next.Enabled != old.Enabled,
			"default_urgencies": !slices.Equal(next.DefaultUrgencies, old.DefaultUrgencies), "config": rewritten} {
			if changed {
				fields = append(fields, field)
			}
		}
		if len(fields) == 0 {
			view = v.view(r, old)
			return nil
		}
		slices.Sort(fields)
		next.UpdatedAt = now.Unix()
		if err := storeconfig.SaveChannel(ctx, tx, next); err != nil {
			return err
		}
		added := slices.DeleteFunc(slices.Clone(next.DefaultUrgencies), func(u string) bool { return slices.Contains(old.DefaultUrgencies, u) })
		bound, err := storeconfig.BindUrgencies(ctx, tx, id, added, now.Unix())
		if err != nil {
			return err
		}
		if rewritten {
			if _, _, err := storeconfig.ScanSecrets(tx, v.key.ID()); err != nil {
				return err
			}
		}
		if err := rules.read(ctx, tx, now, bound); err != nil {
			return err
		}
		saved, err := v.one(ctx, tx, id)
		if err != nil {
			return err
		}
		view = v.view(r, saved)
		return audited(tx, r, now, "channel.update", "channel", id, map[string]any{"fields": fields, "rules_bound": len(bound)})
	}); err != nil {
		return err
	}
	if len(fields) > 0 {
		v.changed(rules)
	}
	view.RevealedTopic = revealed
	return respond(w, http.StatusOK, view)
}

func (v channels) delete(w http.ResponseWriter, r *http.Request) error {
	ctx, id := r.Context(), r.PathValue("channel_id")
	var affected []storeconfig.BoundRule
	var rules rulesBound
	if err := v.authorized(r, func(tx *sqlitex.Tx, now time.Time) error {
		stored, err := v.one(ctx, tx, id)
		if err != nil {
			return err
		}
		if affected, err = storeconfig.ChannelRules(ctx, tx, id); err != nil {
			return err
		}
		if err := storeconfig.DeleteChannel(ctx, tx, id); err != nil {
			return err
		}
		if _, _, err := storeconfig.ScanSecrets(tx, v.key.ID()); err != nil {
			return err
		}
		var bound []string
		for _, rule := range affected {
			bound = append(bound, rule.ID)
		}
		if err := rules.read(ctx, tx, now, bound); err != nil {
			return err
		}
		return audited(tx, r, now, "channel.delete", "channel", id,
			map[string]any{"name": stored.Name, "type": stored.Type, "rules_unbound": len(bound)})
	}); err != nil {
		return err
	}
	v.changed(rules)
	return respond(w, http.StatusOK, map[string]any{"affected_rules": affected})
}

type testResult struct {
	OK         bool      `json:"ok"`
	LatencyMS  int64     `json:"latency_ms"`
	HTTPStatus *int      `json:"http_status"`
	Error      *string   `json:"error"`
	TestedAt   time.Time `json:"tested_at"`
}

func (v channels) test(w http.ResponseWriter, r *http.Request) error {
	ctx, id := r.Context(), r.PathValue("channel_id")
	var stored storeconfig.Channel
	if err := v.read(r, func(tx *sqlitex.Tx) (err error) {
		stored, err = v.one(ctx, tx, id)
		return err
	}); err != nil {
		return err
	}
	if !stored.Enabled {
		return refuse(http.StatusConflict, "channel_disabled")
	}
	config, readable := v.open(stored)
	if !readable {
		return refuse(http.StatusConflict, "secret_needs_reentry")
	}
	publicURL, err := storeconfig.PublicURL(ctx, v.db.Hostwatch.Reader)
	if err != nil {
		return err
	}
	if err := v.stillSignedIn(r); err != nil {
		return err
	}
	if quota := v.tests.Take(id); !quota.OK {
		quota.SetHeaders(w.Header())
		return refusal{Status: http.StatusTooManyRequests, Code: "rate_limited",
			Detail: "This channel was just tested several times. Wait before the next test."}
	}
	message := notify.Message{Event: notify.Test, Urgency: "today", Title: "hostwatch test: " + stored.Name, Link: publicURL}
	if stored.Wakes {
		message.Urgency = "wake"
	}
	detached := context.WithoutCancel(ctx)
	sending, cancel := context.WithTimeout(detached, sendTimeout)
	defer cancel()
	started := v.clock.Now()
	status, failure := notify.Send(sending, v.guard, config, message)
	finished := v.clock.Now()
	result := testResult{OK: failure == nil, LatencyMS: finished.Sub(started).Milliseconds(), TestedAt: stamp(finished)}
	if status != 0 {
		result.HTTPStatus = &status
	}
	reason := ""
	if failure != nil {
		reason = failure.Error()
		result.Error = &reason
	}
	if err := v.write(detached, func(tx *sqlitex.Tx, now time.Time) error {
		if err := storeconfig.RecordChannelTest(detached, tx, stored, reason, finished.Unix()); err != nil {
			return err
		}
		return audited(tx, r, now, "channel.test", "channel", id, map[string]any{"ok": result.OK, "error": reason})
	}); err != nil {
		return err
	}
	v.publish("hub.status_changed", struct{}{})
	return respond(w, http.StatusOK, result)
}
