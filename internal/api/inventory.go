package api

import (
	"context"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/18cygnus/hostwatch/internal/alert"
	"github.com/18cygnus/hostwatch/internal/audit"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/httpx"
	"github.com/18cygnus/hostwatch/internal/ingest"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type inventory struct {
	db     *sqlitex.DB
	ingest *ingest.Service
	engine *alert.Engine
	clock  clock.Clock
	log    *slog.Logger
}

func InventoryHandlers(db *sqlitex.DB, s *ingest.Service, engine *alert.Engine, c clock.Clock, log *slog.Logger) map[string]http.Handler {
	v := inventory{db, s, engine, c, log}
	return jsonHandlers(log, map[string]func(http.ResponseWriter, *http.Request) error{
		"listHosts":             v.listHosts,
		"getHost":               v.sendHost,
		"updateHost":            v.updateHost,
		"deleteHost":            v.deleteHost,
		"listGroups":            v.listGroups,
		"createGroup":           v.createGroup,
		"renameGroup":           v.renameGroup,
		"deleteGroup":           v.deleteGroup,
		"listTags":              v.listTags,
		"createTag":             v.createTag,
		"deleteTag":             v.deleteTag,
		"listEnrollmentTokens":  v.listEnrollmentTokens,
		"createEnrollmentToken": v.createEnrollmentToken,
		"getEnrollmentToken":    v.getEnrollmentToken,
		"revokeEnrollmentToken": v.revokeEnrollmentToken,
		"getHostSeries":         asJSON(v.series),
		"getHostSparklines":     asJSON(v.sparklines),
		"getHostsSummary":       asJSON(v.summary),
	})
}

func jsonHandlers(log *slog.Logger, fns map[string]func(http.ResponseWriter, *http.Request) error) map[string]http.Handler {
	out := map[string]http.Handler{}
	for id, fn := range fns {
		out[id] = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			err := fn(w, r)
			if errors.Is(err, storeconfig.ErrNotFound) {
				err = refuse(http.StatusNotFound, "not_found")
			}
			var known refusal
			switch {
			case errors.As(err, &known):
				httpx.WriteProblem(w, r, httpx.Problem(known))
			case err != nil:
				account{log: log}.fail(w, r, err)
			}
		})
	}
	return out
}

func asJSON(fn func(*http.Request) (any, error)) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		body, err := fn(r)
		if err != nil {
			return err
		}
		return respond(w, http.StatusOK, body)
	}
}

type refusal httpx.Problem

func (r refusal) Error() string { return "api: " + r.Code }

func refuse(status int, code string) error { return refusal{Status: status, Code: code} }

func (v inventory) read(r *http.Request, fn func(*sqlitex.Tx) error) error {
	return v.db.Hostwatch.Reader.Do(r.Context(), fn)
}

func (v inventory) write(ctx context.Context, fn func(*sqlitex.Tx, time.Time) error) error {
	return v.db.Hostwatch.Writer.Do(ctx, func(tx *sqlitex.Tx) error { return fn(tx, v.clock.Now()) })
}

func unchangedTx(*sqlitex.Tx) error { return nil }

func (v inventory) gate(ctx context.Context) error {
	return v.db.Hostwatch.Writer.Do(ctx, unchangedTx)
}

func audited(tx *sqlitex.Tx, r *http.Request, now time.Time, action, targetType, targetID string, meta map[string]any) error {
	p := principalOf(r)
	return audit.Write(tx, now, audit.Entry{ActorUserID: p.User.ID, ActorLabel: p.Label(), Action: action,
		TargetType: targetType, TargetID: targetID, IP: clientOf(r).IP, Meta: meta})
}

type listPage[T any] struct {
	Items      []T     `json:"items"`
	NextCursor *string `json:"next_cursor"`
}

func pageLimit(r *http.Request) (int, error) {
	raw := r.URL.Query().Get("limit")
	if raw == "" {
		return 50, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > 200 {
		return 0, errBody
	}
	return n, nil
}

func paginate[T any](r *http.Request, all []T, key func(T) string) (listPage[T], error) {
	limit, err := pageLimit(r)
	if err != nil {
		return listPage[T]{}, err
	}
	after, err := base64.RawURLEncoding.DecodeString(r.URL.Query().Get("cursor"))
	if err != nil {
		return listPage[T]{}, errBody
	}
	compare := func(v T, k string) int { return strings.Compare(key(v), k) }
	slices.SortFunc(all, func(a, b T) int { return compare(a, key(b)) })
	start, found := slices.BinarySearchFunc(all, string(after), compare)
	if found {
		start++
	}
	out := listPage[T]{Items: all[start:]}
	if len(out.Items) > limit {
		out.Items = out.Items[:limit]
		next := base64.RawURLEncoding.EncodeToString([]byte(key(out.Items[limit-1])))
		out.NextCursor = &next
	}
	return out, nil
}
