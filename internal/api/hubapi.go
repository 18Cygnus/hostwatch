package api

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/18cygnus/hostwatch/internal/audit"
	"github.com/18cygnus/hostwatch/internal/auth"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/config"
	"github.com/18cygnus/hostwatch/internal/httpx"
	"github.com/18cygnus/hostwatch/internal/ids"
	"github.com/18cygnus/hostwatch/internal/secrets"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/readmodel"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/version"
)

const maxPage = 200

const forgetTimeout = 2 * time.Second

type hubAPI struct {
	account
	db      *sqlitex.DB
	key     secrets.Key
	guard   outbound
	tests   *httpx.Limiter
	held    func() string
	started time.Time
}

func HubHandlers(db *sqlitex.DB, s *auth.Service, key secrets.Key, guard outbound, held func() string, c clock.Clock, log *slog.Logger) map[string]http.Handler {
	h := hubAPI{account{s, c, log}, db, key, guard, httpx.NewLimiter(c, testEvery, testBurst, limiterSize), held, c.Now()}
	out := jsonHandlers(log, map[string]func(http.ResponseWriter, *http.Request) error{"testHeartbeat": h.testHeartbeat})
	maps.Copy(out, h.handlers(map[string]func(http.ResponseWriter, *http.Request) error{
		"getHubStatus":      h.status,
		"getHubSettings":    h.settings,
		"updateHubSettings": h.updateSettings,
		"listAuditEvents":   h.auditEvents,
		"listEvents":        h.events,
	}))
	return out
}

func (h hubAPI) status(w http.ResponseWriter, r *http.Request) error {
	publicURL, err := storeconfig.PublicURL(r.Context(), h.db.Hostwatch.Reader)
	if err != nil {
		return err
	}
	var out jsontext.Value
	now := h.clock.Now()
	in := readmodel.StatusInput{Now: now.Unix(), StartedAt: h.started.Unix(), Uptime: int64(now.Sub(h.started) / time.Second),
		Version: version.Version, Insecure: InsecurePublicURL(publicURL), Admin: principalOf(r).User.Role == "admin", Held: h.held()}
	read := func(tx *sqlitex.Tx) (err error) {
		out, err = readmodel.HubStatus(r.Context(), tx, in)
		return err
	}
	if err = h.db.Hostwatch.Reader.Do(r.Context(), read); err != nil && r.Context().Err() == nil {
		h.log.Warn("the hub status is shown without metrics.db", "error", err)
		in.WithoutMetrics = true
		err = h.db.Hostwatch.Reader.Do(r.Context(), read)
	}
	if err != nil {
		return err
	}
	return respond(w, http.StatusOK, out)
}

func (h hubAPI) settings(w http.ResponseWriter, r *http.Request) error {
	var out jsontext.Value
	err := h.db.Hostwatch.Reader.Do(r.Context(), func(tx *sqlitex.Tx) (err error) {
		out, err = storeconfig.HubSettings(r.Context(), tx, principalOf(r).User.Role == "admin")
		return err
	})
	if err != nil {
		return err
	}
	return respond(w, http.StatusOK, out)
}

type rejection struct{ problem, code, message string }

var wrongType = &rejection{}

type rule func(jsontext.Value) (any, *rejection)

func typed[T any](kinds string, check func(T) (any, *rejection)) rule {
	return func(raw jsontext.Value) (any, *rejection) {
		var v T
		if !strings.ContainsRune(kinds, rune(raw.Kind())) || json.Unmarshal(raw, &v) != nil {
			return nil, wrongType
		}
		return check(v)
	}
}

func integer(allowed func(int64) bool, message string) rule {
	return typed("0", func(n int64) (any, *rejection) {
		if !allowed(n) {
			return nil, &rejection{code: "out_of_range", message: message}
		}
		return n, nil
	})
}

func number(least, most int64) rule {
	return integer(func(n int64) bool { return n >= least && n <= most }, fmt.Sprintf("Must be %d to %d.", least, most))
}

func keptDays(least int64) rule {
	return integer(func(n int64) bool { return n == 0 || n >= least && n <= math.MaxInt32 }, fmt.Sprintf("Must be 0, or %d to %d.", least, math.MaxInt32))
}

var (
	flag      = typed("tf", func(v bool) (any, *rejection) { return v, nil })
	clockText = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)
	timeOfDay = typed(`"`, func(v string) (any, *rejection) {
		if !clockText.MatchString(v) {
			return nil, &rejection{code: "invalid_format", message: "Must be HH:MM."}
		}
		return v, nil
	})
)

var settingRules = map[string]rule{
	"public_url": typed(`"`, func(v string) (any, *rejection) {
		origin, ok := config.PublicOrigin(v)
		if !ok {
			return nil, &rejection{code: "invalid_format", message: publicURLRule}
		}
		return origin, nil
	}),
	"timezone": typed(`"`, func(v string) (any, *rejection) {
		if !validTimezone(v) {
			return nil, &rejection{"invalid_timezone", "invalid_format", "Must be an IANA time zone name."}
		}
		return v, nil
	}),
	"on_call_label": typed(`"n`, func(v *string) (any, *rejection) {
		if v != nil && utf8.RuneCountInString(*v) > 100 {
			return nil, &rejection{code: "too_long", message: "Must be at most 100 characters."}
		}
		return v, nil
	}),
	"heartbeat_url": typed(`"n`, func(v *string) (any, *rejection) {
		if v == nil {
			return v, nil
		}
		u, err := url.Parse(*v)
		switch {
		case err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https":
			return nil, &rejection{code: "invalid_format", message: "Must be an http or https URL."}
		case u.User != nil:
			return nil, &rejection{"target_has_credentials", "invalid_format", "Must not carry a user name or password."}
		}
		return v, nil
	}),
	"agent_interval_seconds":       number(10, 60),
	"enrollment_token_ttl_seconds": integer(func(n int64) bool { return n == 900 || n == 3600 || n == 86400 }, "Must be 900, 3600 or 86400."),
	"startup_grace_intervals":      number(0, 20),
	"restore_grace_seconds":        number(0, 86400),
	"max_hosts":                    number(1, 10000),
	"allow_private_targets":        flag,
	"session_idle_hours":           number(1, 8760),
	"session_absolute_hours":       number(1, 8760),
	"invite_ttl_hours":             number(1, 8760),
	"group_wait_seconds":           number(0, 600),
	"group_interval_seconds":       number(0, 86400),
	"quiet_enabled":                flag,
	"quiet_start":                  timeOfDay,
	"quiet_end":                    timeOfDay,
	"digest_time":                  timeOfDay,
	"retention_samples_hours":      number(6, 336),
	"retention_disk_points_hours":  number(6, 336),
	"retention_rollup_1m_days":     number(1, 90),
	"retention_rollup_1h_days":     number(7, 730),
	"retention_check_results_days": number(1, 30),
	"retention_check_rollups_days": number(30, 730),
	"retention_events_days":        number(1, 90),
	"retention_audit_days":         keptDays(90),
	"retention_incident_days":      keptDays(30),
}

func (h hubAPI) updateSettings(w http.ResponseWriter, r *http.Request) error {
	var body map[string]jsontext.Value
	if err := decode(r, &body); err != nil || body == nil {
		return errBody
	}
	fields := slices.Sorted(maps.Keys(body))
	columns, problem := map[string]any{}, "validation_failed"
	var bad invalid
	for _, field := range fields {
		check, known := settingRules[field]
		if !known {
			return errBody
		}
		value, no := check(body[field])
		switch {
		case no == wrongType:
			return errBody
		case no != nil:
			bad.require(false, field, no.code, no.message)
			if no.problem != "" {
				problem = no.problem
			}
		}
		columns[field] = value
	}
	if target, _ := columns["heartbeat_url"].(*string); target != nil && len(bad) == 0 {
		if no := targetRefusal(r.Context(), h.guard, *target); no != nil {
			bad.require(false, "heartbeat_url", no.code, no.message)
			if no.problem != "invalid_config" {
				problem = no.problem
			}
		}
	}
	if len(bad) > 0 {
		httpx.WriteProblem(w, r, httpx.Problem{Status: http.StatusUnprocessableEntity, Code: problem, Errors: bad})
		return nil
	}
	var (
		settings      jsontext.Value
		before, after map[string]any
		changed       []string
		now           = h.clock.Now()
		p             = principalOf(r)
	)
	err := h.db.Hostwatch.Writer.Do(r.Context(), func(tx *sqlitex.Tx) (err error) {
		if err := stillValid(h.auth.ValidIn(r.Context(), tx, p)); err != nil {
			return err
		}
		if settings, before, err = readSettings(r.Context(), tx); err != nil {
			return err
		}
		for _, field := range fields {
			if field == "heartbeat_url" || !unchanged(columns[field], before[field]) {
				changed = append(changed, field)
			} else {
				delete(columns, field)
			}
		}
		after = before
		if len(changed) == 0 {
			return nil
		}
		heartbeat, sealing := columns["heartbeat_url"].(*string)
		if sealing {
			delete(columns, "heartbeat_url")
			columns["heartbeat_url_enc"], columns["heartbeat_key_id"] = nil, nil
			if heartbeat != nil {
				columns["heartbeat_url_enc"], columns["heartbeat_key_id"] = h.key.Seal(secrets.HeartbeatURL(), []byte(*heartbeat)), h.key.ID()
			}
		}
		if err := storeconfig.UpdateHubSettings(r.Context(), tx, columns, now); err != nil {
			return err
		}
		if sealing {
			if _, _, err := storeconfig.ScanSecrets(tx, h.key.ID()); err != nil {
				return err
			}
		}
		if settings, after, err = readSettings(r.Context(), tx); err != nil {
			return err
		}
		meta := map[string]any{"fields": changed}
		if cookieName(address(before)) != cookieName(address(after)) {
			if meta["sessions_revoked"], err = storeconfig.RevokeAllSessions(r.Context(), tx, "admin", now); err != nil {
				return err
			}
		}
		return audit.Write(tx, now, audit.Entry{ActorUserID: p.User.ID, ActorLabel: p.User.Email, Action: "hub.settings_update",
			TargetType: "hub_settings", IP: clientOf(r).IP, Meta: meta})
	})
	if err != nil {
		return err
	}
	if slices.Contains(changed, "heartbeat_url") {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), forgetTimeout)
		defer cancel()
		if err := h.db.Metrics.Writer.Do(ctx, func(tx *sqlitex.Tx) error { return storemetrics.ForgetHeartbeat(ctx, tx) }); err != nil {
			h.log.Warn("the result of the previous heartbeat URL stays shown until the next call", "error", err)
		}
	}
	oldURL, publicURL := address(before), address(after)
	signedOut := cookieName(oldURL) != cookieName(publicURL)
	if signedOut && !strings.HasPrefix(publicURL, "https://") {
		w.Header().Set("Strict-Transport-Security", "max-age=0")
	}
	page, known := originOf(cmp.Or(r.Header.Get("Origin"), r.Referer()))
	target, _ := originOf(publicURL)
	warnings := []string{}
	_, sent := body["public_url"]
	for _, warning := range []struct {
		name  string
		given bool
	}{
		{"public_url_not_https", sent && !strings.HasPrefix(publicURL, "https://")},
		{"public_url_changed_agents_keep_old_url", publicURL != oldURL},
		{"timezone_changed_schedules_shift", after["timezone"] != before["timezone"]},
		{"sessions_revoked_log_in_again", signedOut},
		{"public_url_differs_from_this_page", publicURL != oldURL && known && page != target},
	} {
		if warning.given {
			warnings = append(warnings, warning.name)
		}
	}
	return respond(w, http.StatusOK, struct {
		Settings jsontext.Value `json:"settings"`
		Warnings []string       `json:"warnings"`
	}{settings, warnings})
}

func readSettings(ctx context.Context, tx *sqlitex.Tx) (jsontext.Value, map[string]any, error) {
	raw, err := storeconfig.HubSettings(ctx, tx, true)
	if err != nil {
		return nil, nil, err
	}
	var fields map[string]any
	return raw, fields, json.Unmarshal(raw, &fields)
}

func address(settings map[string]any) string {
	publicURL, _ := settings["public_url"].(string)
	return publicURL
}

func unchanged(value, old any) bool {
	data, err := json.Marshal(value)
	var decoded any
	return err == nil && json.Unmarshal(data, &decoded) == nil && decoded == old
}

type query struct {
	values url.Values
	bad    bool
}

func (q *query) oneOf(name string, ok func(string) bool) string {
	v := q.values.Get(name)
	q.bad = q.bad || q.values.Has(name) && !ok(v)
	return v
}

func (q *query) instant(name string) int64 {
	var out int64
	q.oneOf(name, func(v string) bool {
		t, err := time.Parse(time.RFC3339, v)
		out = t.Add(time.Second - 1).Unix()
		return err == nil
	})
	return out
}

func (q *query) page() readmodel.Page {
	p := readmodel.Page{Limit: 50}
	q.oneOf("limit", func(v string) bool {
		n, err := strconv.Atoi(v)
		p.Limit = n
		return err == nil && n >= 1 && n <= maxPage
	})
	q.oneOf("cursor", func(v string) bool {
		raw, err := base64.RawURLEncoding.DecodeString(v)
		ts, id, ok := strings.Cut(string(raw), ".")
		n, numberErr := strconv.ParseInt(ts, 10, 64)
		p.After = &readmodel.Position{TS: n, ID: id}
		return err == nil && ok && numberErr == nil && id != ""
	})
	return p
}

func prefixed(p ids.Prefix) func(string) bool {
	return func(id string) bool { return ids.Valid(p, id) }
}

func newestPage(w http.ResponseWriter, r *http.Request, db *sqlitex.DB, bad bool,
	read func(*sqlitex.Tx) ([]jsontext.Value, *readmodel.Position, error)) error {
	if bad {
		return errBody
	}
	var items []jsontext.Value
	var next *readmodel.Position
	err := db.Hostwatch.Reader.Do(r.Context(), func(tx *sqlitex.Tx) (err error) {
		items, next, err = read(tx)
		return err
	})
	if err != nil {
		return err
	}
	var cursor *string
	if next != nil {
		text := base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(next.TS, 10) + "." + next.ID))
		cursor = &text
	}
	return respond(w, http.StatusOK, struct {
		Items      []jsontext.Value `json:"items"`
		NextCursor *string          `json:"next_cursor"`
	}{items, cursor})
}

func (h hubAPI) auditEvents(w http.ResponseWriter, r *http.Request) error {
	q := query{values: r.URL.Query()}
	filter := readmodel.AuditFilter{
		Page:        q.page(),
		ActorUserID: q.oneOf("actor_user_id", prefixed(ids.User)),
		Action:      q.values.Get("action"),
		TargetType:  q.values.Get("target_type"),
		TargetID:    q.values.Get("target_id"),
		Outcome:     q.oneOf("outcome", func(v string) bool { return v == "ok" || v == "denied" || v == "error" }),
	}
	filter.From, filter.To = q.instant("from"), q.instant("to")
	return newestPage(w, r, h.db, q.bad, func(tx *sqlitex.Tx) ([]jsontext.Value, *readmodel.Position, error) {
		return readmodel.AuditEvents(r.Context(), tx, filter)
	})
}

func (h hubAPI) events(w http.ResponseWriter, r *http.Request) error {
	q := query{values: r.URL.Query()}
	filter := readmodel.EventFilter{
		Page:    q.page(),
		HostID:  q.oneOf("host_id", prefixed(ids.Host)),
		GroupID: q.oneOf("group_id", prefixed(ids.Group)),
	}
	filter.From = q.instant("since")
	return newestPage(w, r, h.db, q.bad, func(tx *sqlitex.Tx) ([]jsontext.Value, *readmodel.Position, error) {
		return readmodel.Events(r.Context(), tx, filter)
	})
}
