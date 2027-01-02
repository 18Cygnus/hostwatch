package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"mime"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/httpx"
)

//go:generate go run ../../scripts/gen-routes ../../spec/openapi.yaml routes_gen.go

const (
	maxBody       = 256 << 10
	maxPublicBody = 16 << 10
	limiterSize   = 10000

	chargedByHandler = "download"
)

type Route struct {
	Method, Path, OperationID, MinRole string
	SessionOnly                        bool
	Scope, RateLimit                   string
}

type Config struct {
	Clock     clock.Clock
	Authorize func(http.ResponseWriter, *http.Request, Route) (r *http.Request, principal string, refused *httpx.Problem)
	Fallback  http.Handler
	Closing   context.Context
}

var classes = map[string]struct {
	interval time.Duration
	burst    int
}{
	"health":       {500 * time.Millisecond, 120},
	"default":      {time.Second, 60},
	"default_user": {100 * time.Millisecond, 200},
	"read_user":    {20 * time.Millisecond, 200},
	"auth":         {time.Second, 60},
	"setup":        {6 * time.Second, 10},
	"sensitive":    {6 * time.Minute, 10},
	"test":         {6 * time.Second, 10},
	"expensive":    {10 * time.Second, 6},
	"download":     {12 * time.Minute, 5},
	"stream":       {3 * time.Second, 20},
	"agent_enroll": {6 * time.Second, 10},
	"agent_push":   {2 * time.Second, 5},
}

func Mux(c Config, handlers ...map[string]http.Handler) http.Handler {
	return mux(c, routes, pending, handlers...)
}

func mux(c Config, table []Route, pending []string, handlers ...map[string]http.Handler) http.Handler {
	if c.Closing == nil {
		c.Closing = context.Background()
	}
	limiters := map[string]*httpx.Limiter{}
	for name, class := range classes {
		limiters[name] = httpx.NewLimiter(c.Clock, class.interval, class.burst, limiterSize)
	}
	take := func(w http.ResponseWriter, r *http.Request, class, principal string) bool {
		if principal == "" || class == "auth" {
			principal = httpx.ClientKey(r.Context())
		} else if class == "default" {
			class = "default_user"
			if r.Method == http.MethodGet || r.Method == http.MethodHead {
				class = "read_user"
			}
		}
		quota := limiters[class].Take(principal)
		quota.SetHeaders(w.Header())
		if !quota.OK {
			httpx.WriteProblem(w, r, httpx.Problem{Status: http.StatusTooManyRequests, Code: "rate_limited"})
		}
		return quota.OK
	}

	m := http.NewServeMux()
	guard := func(rt Route, next http.Handler) http.HandlerFunc {
		limit := int64(maxBody)
		if rt.MinRole == "public" {
			limit = maxPublicBody
		}
		return func(w http.ResponseWriter, r *http.Request) {
			reads := r.Method == http.MethodGet || r.Method == http.MethodHead
			checkBody := !reads && !strings.HasPrefix(rt.Path, "/agent/") && r.ContentLength != 0
			if checkBody {
				if r.ContentLength > limit {
					httpx.WriteProblem(w, r, httpx.Problem{Status: http.StatusRequestEntityTooLarge, Code: "payload_too_large"})
					return
				}
				if mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mediaType != "application/json" {
					httpx.WriteProblem(w, r, httpx.Problem{Status: http.StatusUnsupportedMediaType, Code: "unsupported_media_type"})
					return
				}
			}
			r, principal, refused := c.Authorize(w, r, rt)
			locked := refused != nil && refused.Status == http.StatusTooManyRequests
			class := rt.RateLimit
			if class == chargedByHandler {
				class = "default"
			}
			if !locked && !take(w, r, class, principal) {
				return
			}
			if refused != nil {
				httpx.WriteProblem(w, r, *refused)
				return
			}
			if checkBody {
				if !buffer(w, r, limit) {
					return
				}
				if r, _, refused = c.Authorize(w, r, rt); refused != nil {
					httpx.WriteProblem(w, r, *refused)
					return
				}
			}
			next.ServeHTTP(w, r)
		}
	}

	all := map[string]http.Handler{}
	for _, set := range handlers {
		for id, h := range set {
			if _, ok := all[id]; ok {
				panic("api: " + id + " has two handlers")
			}
			all[id] = h
		}
	}
	known := map[string]bool{}
	for _, rt := range table {
		known[rt.OperationID] = true
		h, waiting := all[rt.OperationID], slices.Contains(pending, rt.OperationID)
		switch {
		case waiting && h != nil:
			panic("api: " + rt.OperationID + " has a handler but is still pending")
		case waiting:
			continue
		case h == nil:
			panic("api: " + rt.OperationID + " has no handler")
		}
		if _, ok := classes[rt.RateLimit]; !ok {
			panic(fmt.Sprintf("api: %s has unknown rate class %s", rt.OperationID, rt.RateLimit))
		}
		if rt.RateLimit == "stream" || rt.RateLimit == "download" {
			h = httpx.Stream(c.Closing, h)
		}
		m.Handle(rt.Method+" "+rt.Path, guard(rt, h))
	}
	for _, id := range slices.Concat(pending, slices.Collect(maps.Keys(all))) {
		if !known[id] {
			panic("api: " + id + " is not in the route table")
		}
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		unmatched, pattern := m.Handler(r)
		if pattern != "" {
			m.ServeHTTP(w, r)
			return
		}
		probe := &statusProbe{header: http.Header{}}
		unmatched.ServeHTTP(probe, r)
		problem := httpx.Problem{Status: http.StatusNotFound, Code: "not_found"}
		if probe.status == http.StatusMethodNotAllowed {
			problem = httpx.Problem{Status: http.StatusMethodNotAllowed, Code: "method_not_allowed"}
			w.Header().Set("Allow", probe.header.Get("Allow"))
		} else if !strings.HasPrefix(r.URL.Path, "/api/") && !strings.HasPrefix(r.URL.Path, "/agent/") {
			c.Fallback.ServeHTTP(w, r)
			return
		}
		if take(w, r, "default", "") {
			httpx.WriteProblem(w, r, problem)
		}
	})
}

func buffer(w http.ResponseWriter, r *http.Request, limit int64) bool {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		httpx.WriteProblem(w, r, httpx.Problem{Status: http.StatusRequestEntityTooLarge, Code: "payload_too_large"})
	case err != nil:
		httpx.WriteProblem(w, r, httpx.Problem{Status: http.StatusBadRequest, Code: "bad_request", Detail: "The request body could not be read."})
	default:
		r.Body = io.NopCloser(bytes.NewReader(data))
	}
	return err == nil
}

type statusProbe struct {
	header http.Header
	status int
}

func (p *statusProbe) Header() http.Header         { return p.header }
func (p *statusProbe) WriteHeader(status int)      { p.status = status }
func (p *statusProbe) Write(b []byte) (int, error) { return len(b), nil }

func Health(log *slog.Logger, ready func(context.Context) error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := ready(r.Context()); err != nil {
			log.Warn("not ready", "error", err)
			Unavailable(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"status":"ok"}`)
	})
}

func Unavailable(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Retry-After", "5")
	httpx.WriteProblem(w, r, httpx.Problem{Status: http.StatusServiceUnavailable, Code: "unavailable"})
}
