package api

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/18cygnus/hostwatch/internal/alert"
	uptime "github.com/18cygnus/hostwatch/internal/check"
	"github.com/18cygnus/hostwatch/internal/httpx"
	"github.com/18cygnus/hostwatch/internal/ids"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type nullable[T any] struct {
	set   bool
	value *T
}

func (n *nullable[T]) UnmarshalJSONFrom(d *jsontext.Decoder) error {
	n.set = true
	return json.UnmarshalDecode(d, &n.value)
}

type checkBody struct {
	Name           notNull[string]  `json:"name"`
	Target         notNull[string]  `json:"target"`
	HostID         nullable[string] `json:"host_id"`
	GroupID        notNull[string]  `json:"group_id"`
	Interval       jsontext.Value   `json:"interval_seconds"`
	Timeout        jsontext.Value   `json:"timeout_seconds"`
	Retries        jsontext.Value   `json:"retries"`
	Method         notNull[string]  `json:"http_method"`
	ExpectedStatus notNull[string]  `json:"expected_status"`
	Keyword        nullable[string] `json:"keyword"`
	MaxRedirects   jsontext.Value   `json:"max_redirects"`
	VerifyTLS      notNull[bool]    `json:"verify_tls"`
	SlowMS         jsontext.Value   `json:"slow_ms"`
	Paused         notNull[bool]    `json:"paused"`
}

func (b checkBody) sent() (fields []string) {
	for field, sent := range map[string]bool{"name": b.Name.value != nil, "target": b.Target.value != nil, "host_id": b.HostID.set,
		"group_id": b.GroupID.value != nil, "interval_seconds": b.Interval != nil, "timeout_seconds": b.Timeout != nil,
		"retries": b.Retries != nil, "http_method": b.Method.value != nil, "expected_status": b.ExpectedStatus.value != nil,
		"keyword": b.Keyword.set, "max_redirects": b.MaxRedirects != nil, "verify_tls": b.VerifyTLS.value != nil,
		"slow_ms": b.SlowMS != nil, "paused": b.Paused.value != nil} {
		if sent {
			fields = append(fields, field)
		}
	}
	slices.Sort(fields)
	return fields
}

func (b checkBody) apply(c *storeconfig.Check) error {
	var bad invalid
	set(&c.Name, b.Name)
	set(&c.Target, b.Target)
	set(&c.Method, b.Method)
	set(&c.ExpectedStatus, b.ExpectedStatus)
	set(&c.VerifyTLS, b.VerifyTLS)
	if b.Keyword.set {
		c.Keyword = ""
		if b.Keyword.value != nil {
			c.Keyword = *b.Keyword.value
		}
	}
	bad.length("name", c.Name, 100)
	bad.require(!strings.ContainsFunc(c.Name, unicode.IsControl), "name", "invalid_format", "Must not contain a control character.")
	bad.length("target", c.Target, 2048)
	bad.noNUL("target", c.Target)
	bad.require(utf8.RuneCountInString(c.Keyword) <= 200, "keyword", "too_long", "Must be at most 200 characters.")
	bad.noNUL("keyword", c.Keyword)
	bad.require(c.Method == http.MethodGet || c.Method == http.MethodHead, "http_method", "invalid_format", "Must be GET or HEAD.")
	bad.require(c.Keyword == "" || c.Method != http.MethodHead, "keyword", "invalid_format", "Needs GET: a HEAD answer has no body.")
	bad.require(len(c.ExpectedStatus) <= 200 && uptime.ValidStatusRule(c.ExpectedStatus), "expected_status", "invalid_format",
		"Must be codes from 100 to 599 as a range a-b or a comma list.")
	for _, n := range []struct {
		field       string
		raw         jsontext.Value
		into        *int
		least, most int
	}{{"interval_seconds", b.Interval, &c.IntervalSeconds, 30, 300}, {"timeout_seconds", b.Timeout, &c.TimeoutSeconds, 1, 60},
		{"retries", b.Retries, &c.Retries, 0, 5}, {"max_redirects", b.MaxRedirects, &c.MaxRedirects, 0, 5}} {
		if n.raw == nil {
			continue
		}
		value, code := alert.Integer(n.raw, n.least, n.most)
		bad.require(code == "", n.field, code, fmt.Sprintf("Must be a whole number from %d to %d.", n.least, n.most))
		if code == "" {
			*n.into = value
		}
	}
	bad.require(slices.Contains([]int{30, 60, 300}, c.IntervalSeconds), "interval_seconds", "out_of_range", "Must be 30, 60 or 300.")
	bad.require(c.TimeoutSeconds < c.IntervalSeconds, "timeout_seconds", "out_of_range", "Must be below interval_seconds.")
	switch {
	case b.SlowMS == nil:
	case b.SlowMS.Kind() == 'n':
		c.SlowMS = nil
	default:
		value, code := alert.Integer(b.SlowMS, 1, math.MaxInt32)
		bad.require(code == "", "slow_ms", code, "Must be a whole number of at least 1.")
		c.SlowMS = &value
	}
	return bad.err()
}

func place(ctx context.Context, tx *sqlitex.Tx, c *storeconfig.Check, b checkBody) error {
	if b.HostID.set {
		var id, group string
		if b.HostID.value == nil {
			group, c.RemovedHostName = storeconfig.External, ""
		} else {
			var err error
			id = *b.HostID.value
			group, err = storeconfig.HostGroup(ctx, tx, id)
			if errors.Is(err, storeconfig.ErrNotFound) {
				return fieldRefused("host_id", "invalid_format", "No such host.")
			}
			if err != nil {
				return err
			}
			c.RemovedHostName = ""
		}
		if id != c.HostID {
			c.HostID, c.GroupID = id, group
		}
	}
	if wanted := b.GroupID.value; wanted != nil {
		if _, err := groupByID(ctx, tx, *wanted); err != nil {
			return unknownGroup(err)
		}
		c.GroupID = *wanted
	}
	return nil
}

func (v checksAPI) targetAllowed(ctx context.Context, c storeconfig.Check) error {
	err := uptime.CheckTarget(ctx, v.guard, uptime.Type(c.Type), c.Target)
	if err == nil {
		return nil
	}
	code, message := "invalid_target", "Not a valid target for this type of check."
	switch {
	case errors.Is(err, uptime.ErrBlocked):
		code, message = "target_blocked", "The hub does not connect to this address."
	case errors.Is(err, uptime.ErrCredentials):
		code, message = "target_has_credentials", "Remove the user name and password from the URL."
	}
	return refusal{Status: http.StatusUnprocessableEntity, Code: code, Detail: message,
		Errors: []httpx.FieldError{{Field: "target", Code: "invalid_format", Message: message}}}
}

func (v checksAPI) updated(c checkView) {
	v.publish("check.updated", uptime.Updated{CheckID: c.ID, Status: c.Status, LastResult: c.LastResult})
}

func (v checksAPI) create(w http.ResponseWriter, r *http.Request) error {
	var body notNull[struct {
		checkBody
		Type notNull[string] `json:"type"`
	}]
	if err := decode(r, &body); err != nil {
		return err
	}
	in, ctx := body.value, r.Context()
	var missing invalid
	missing.require(in.Name.value != nil, "name", "required", "Required.")
	missing.require(in.Type.value != nil, "type", "required", "Required.")
	missing.require(in.Target.value != nil, "target", "required", "Required.")
	if err := missing.err(); err != nil {
		return err
	}
	c := storeconfig.NewCheck(v.clock.Now().Unix())
	c.Type = *in.Type.value
	if !slices.Contains([]uptime.Type{uptime.HTTP, uptime.TCP, uptime.ICMP}, uptime.Type(c.Type)) {
		return fieldRefused("type", "invalid_format", "Must be http, tcp or icmp.")
	}
	if err := in.apply(&c); err != nil {
		return err
	}
	if err := v.targetAllowed(ctx, c); err != nil {
		return err
	}
	if in.Paused.value != nil && *in.Paused.value {
		c.PausedAt = &c.CreatedAt
	}
	if err := v.write(ctx, func(tx *sqlitex.Tx, now time.Time) error {
		if err := place(ctx, tx, &c, in.checkBody); err != nil {
			return err
		}
		c.ID, c.CreatedBy = ids.New(ids.Check, now), principalOf(r).User.ID
		if err := storeconfig.SaveCheck(ctx, tx, c); err != nil {
			return err
		}
		return audited(tx, r, now, "check.create", "check", c.ID, map[string]any{"name": c.Name, "type": c.Type})
	}); err != nil {
		return err
	}
	v.engine.Checked(c.HostID)
	view, err := v.view(context.WithoutCancel(ctx), c.ID)
	if err != nil {
		return err
	}
	v.updated(view)
	return respond(w, http.StatusCreated, view)
}

func (v checksAPI) update(w http.ResponseWriter, r *http.Request) error {
	var body notNull[checkBody]
	if err := decode(r, &body); err != nil {
		return err
	}
	in, ctx, id := body.value, r.Context(), r.PathValue("check_id")
	old, err := storeconfig.CheckByID(ctx, v.db.Hostwatch.Reader, id)
	if err != nil {
		return err
	}
	wanted := old
	if err := in.apply(&wanted); err != nil {
		return err
	}
	if wanted.Target != old.Target {
		if err := v.targetAllowed(ctx, wanted); err != nil {
			return err
		}
	}
	var c storeconfig.Check
	var closed []storeconfig.IncidentRef
	var moved bool
	var pausedAt, resumedAt int64
	if err := v.write(ctx, func(tx *sqlitex.Tx, now time.Time) error {
		var err error
		if c, err = storeconfig.OneCheck(ctx, tx, id); err != nil {
			return err
		}
		before := c
		if err := in.apply(&c); err != nil {
			return err
		}
		moved = c.Target != before.Target
		if err := place(ctx, tx, &c, *in); err != nil {
			return err
		}
		if pause := in.Paused.value; pause != nil && !*pause {
			if c.PausedAt != nil {
				pausedAt, resumedAt = *c.PausedAt, now.Unix()
			}
			c.PausedAt = nil
		} else if pause != nil && c.PausedAt == nil {
			at := now.Unix()
			c.PausedAt = &at
			if closed, err = storeconfig.CloseCheckIncidents(ctx, tx, id, storeconfig.Closing{Reason: "check_paused", Event: "resolved",
				Text: "Closed because the check was paused", ActorUserID: principalOf(r).User.ID, ActorLabel: actorName(r), At: now}); err != nil {
				return err
			}
		}
		c.UpdatedAt = now.Unix()
		if err := storeconfig.SaveCheck(ctx, tx, c); err != nil {
			return err
		}
		meta := map[string]any{"fields": in.sent()}
		if in.Paused.value != nil {
			meta["paused"] = *in.Paused.value
		}
		if err := audited(tx, r, now, "check.update", "check", id, meta); err != nil {
			return err
		}
		if moved || (c.PausedAt == nil) != (before.PausedAt == nil) {
			v.engine.Reset(id)
		}
		return nil
	}); err != nil {
		return err
	}
	if moved {
		if err := storemetrics.ResetCheckState(context.WithoutCancel(ctx), v.db.Metrics.Writer, id, v.clock.Now().Unix()); err != nil {
			v.log.Error("the state of a check with a new target was not reset", "check_id", id, "error", err)
		}
	} else if resumedAt > pausedAt {
		if err := storemetrics.SkipCheckPause(context.WithoutCancel(ctx), v.db.Metrics.Writer, id, pausedAt, resumedAt); err != nil {
			v.log.Error("the time a resumed check was paused still counts in how long it has been in its state", "check_id", id, "error", err)
		}
	}
	v.engine.Closed(ctx, closed)
	v.engine.Checked(c.HostID)
	view, err := v.view(context.WithoutCancel(ctx), id)
	if err != nil {
		return err
	}
	v.updated(view)
	return respond(w, http.StatusOK, view)
}

func (v checksAPI) delete(w http.ResponseWriter, r *http.Request) error {
	ctx, id := r.Context(), r.PathValue("check_id")
	view, err := v.view(ctx, id)
	if err != nil {
		return err
	}
	var closed []storeconfig.IncidentRef
	if err := v.write(ctx, func(tx *sqlitex.Tx, now time.Time) error {
		c, err := storeconfig.OneCheck(ctx, tx, id)
		if err != nil {
			return err
		}
		if closed, err = storeconfig.CloseCheckIncidents(ctx, tx, id, storeconfig.Closing{Reason: "check_deleted", Event: "check_deleted",
			Text: "Closed because the check was deleted", ActorUserID: principalOf(r).User.ID, ActorLabel: actorName(r), At: now}); err != nil {
			return err
		}
		if err := storeconfig.DeleteCheck(ctx, tx, id); err != nil {
			return err
		}
		if err := audited(tx, r, now, "check.delete", "check", id, map[string]any{"name": c.Name}); err != nil {
			return err
		}
		v.engine.Reset(id)
		return nil
	}); err != nil {
		return err
	}
	v.engine.Closed(ctx, closed)
	v.updated(view)
	return noContent(w)
}

func (v checksAPI) run(w http.ResponseWriter, r *http.Request) error {
	httpx.NoWriteDeadline(w)
	id := r.PathValue("check_id")
	if _, err := storeconfig.CheckByID(r.Context(), v.db.Hostwatch.Reader, id); err != nil {
		return err
	}
	if err := v.db.Hostwatch.Writer.Check(r.Context()); err != nil {
		return err
	}
	if quota := v.perTarget.Take(id); !quota.OK {
		quota.SetHeaders(w.Header())
		return refuse(http.StatusTooManyRequests, "rate_limited")
	}
	result, err := v.scheduler.RunNow(id)
	switch {
	case errors.Is(err, uptime.ErrRunning):
		return refusal{Status: http.StatusConflict, Code: "check_run_in_progress", Detail: "This check is being run. Wait for its result."}
	case errors.Is(err, uptime.ErrPaused):
		return refusal{Status: http.StatusConflict, Code: "check_paused", Detail: "Resume the check to run it."}
	case errors.Is(err, uptime.ErrStopped):
		return refuse(http.StatusServiceUnavailable, "unavailable")
	case err != nil && !errors.Is(err, uptime.ICMPNotPermitted) && !errors.Is(err, uptime.HubOffline):
		return err
	}
	ctx := v.db.Hostwatch.Writer.Unguarded(context.WithoutCancel(r.Context()))
	if auditErr := v.write(ctx, func(tx *sqlitex.Tx, now time.Time) error {
		return audited(tx, r, now, "check.run", "check", id, nil)
	}); auditErr != nil {
		return auditErr
	}
	switch {
	case errors.Is(err, uptime.HubOffline):
		return refusal{Status: http.StatusConflict, Code: "hub_offline", Detail: "The hub has no internet or cannot look up names. Check its network, its DNS and its internet line."}
	case err != nil:
		return refusal{Status: http.StatusConflict, Code: "icmp_not_permitted",
			Detail: "Ping is not permitted on this machine. Add the group of the hub to net.ipv4.ping_group_range, or give the hub CAP_NET_RAW."}
	}
	return respond(w, http.StatusOK, result)
}
