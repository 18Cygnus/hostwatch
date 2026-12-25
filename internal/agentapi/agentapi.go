package agentapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/httpx"
	"github.com/18cygnus/hostwatch/internal/ingest"
	"github.com/18cygnus/hostwatch/internal/proto"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
)

const (
	decodeSlots = 2
	largeSlots  = 16
	largeBody   = 16 << 10
)

type API struct {
	ingest   *ingest.Service
	clock    clock.Clock
	log      *slog.Logger
	decoding chan struct{}
	large    chan struct{}
	audits   func(address string) bool
}

func New(s *ingest.Service, c clock.Clock, log *slog.Logger) *API {
	return &API{ingest: s, clock: c, log: log, decoding: make(chan struct{}, decodeSlots), large: make(chan struct{}, largeSlots), audits: httpx.FailureAudits(c)}
}

func (a *API) Handlers() map[string]http.Handler {
	return map[string]http.Handler{"agentEnroll": http.HandlerFunc(a.enroll), "agentPush": http.HandlerFunc(a.push), "getInstallScript": http.HandlerFunc(a.installScript)}
}

type hostKey struct{}

func challenge(w http.ResponseWriter) { w.Header().Set("WWW-Authenticate", `Bearer realm="hostwatch"`) }

func (a *API) Authorize(w http.ResponseWriter, r *http.Request, minRole string) (*http.Request, string, *httpx.Problem) {
	if minRole != "agent" {
		return r, "", nil
	}
	id, ok := a.ingest.Host(bearer(r))
	if !ok {
		challenge(w)
		return r, "", &httpx.Problem{Status: http.StatusUnauthorized, Code: "invalid_credentials"}
	}
	return r.WithContext(context.WithValue(r.Context(), hostKey{}, id)), id, nil
}

func bearer(r *http.Request) string {
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return token
}

func (a *API) push(w http.ResponseWriter, r *http.Request) {
	received := a.clock.Now()
	hostID, _ := r.Context().Value(hostKey{}).(string)
	a.ingest.Touch(r.Context(), hostID, received)
	reported := false
	defer func() {
		if !reported {
			a.ingest.Poke(hostID, nil)
		}
	}()
	var request proto.PushRequest
	if problem := a.decode(w, r, &request); problem != nil {
		httpx.WriteProblem(w, r, *problem)
		return
	}
	response, err := a.ingest.Push(r.Context(), hostID, httpx.ClientIP(r.Context()).String(), received, &request)
	if err != nil {
		httpx.WriteProblem(w, r, a.problem(w, r, err))
		return
	}
	reported = true
	respond(w, http.StatusOK, response)
}

func (a *API) enroll(w http.ResponseWriter, r *http.Request) {
	token, ip := bearer(r), httpx.ClientIP(r.Context()).String()
	refuse := func(err error) {
		problem := a.problem(w, r, err)
		if problem.Status < http.StatusInternalServerError && a.audits(httpx.ClientKey(r.Context())) {
			if err := a.ingest.EnrollRefused(r.Context(), ip, problem.Code); err != nil {
				a.log.Error("refused enrollment not audited", "error", err)
			}
		}
		httpx.WriteProblem(w, r, problem)
	}
	if err := a.ingest.CheckToken(r.Context(), token); err != nil {
		refuse(err)
		return
	}
	var request proto.EnrollRequest
	if problem := a.decode(w, r, &request); problem != nil {
		httpx.WriteProblem(w, r, *problem)
		return
	}
	response, err := a.ingest.Enroll(r.Context(), token, ip, &request)
	if err != nil {
		refuse(err)
		return
	}
	respond(w, http.StatusCreated, response)
}

func (a *API) decode(w http.ResponseWriter, r *http.Request, v interface{ Validate() error }) *httpx.Problem {
	var data bytes.Buffer
	_, err := data.ReadFrom(io.LimitReader(r.Body, largeBody+1))
	if err == nil && data.Len() > largeBody {
		select {
		case a.large <- struct{}{}:
			defer func() { <-a.large }()
		default:
			return unavailable(w)
		}
		_, err = data.ReadFrom(io.LimitReader(r.Body, proto.MaxBodyBytes-largeBody))
	}
	switch {
	case errors.Is(err, os.ErrDeadlineExceeded):
		return unavailable(w)
	case err != nil:
		return &httpx.Problem{Status: http.StatusBadRequest, Code: "bad_request", Detail: "The request body could not be read."}
	}
	select {
	case a.decoding <- struct{}{}:
		defer func() { <-a.decoding }()
	case <-r.Context().Done():
		return unavailable(w)
	}
	if err = proto.Decode(&data, r.Header.Get("Content-Encoding"), v); err == nil {
		err = v.Validate()
	}
	var invalid *proto.ValidationError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, proto.ErrTooLarge):
		return &httpx.Problem{Status: http.StatusRequestEntityTooLarge, Code: "payload_too_large"}
	case errors.Is(err, proto.ErrUnsupportedProtocol):
		return &httpx.Problem{Status: http.StatusUpgradeRequired, Code: "unsupported_protocol", Detail: "This agent is too old or too new for the hub. Update it."}
	case errors.As(err, &invalid):
		return &httpx.Problem{Status: http.StatusUnprocessableEntity, Code: "validation_failed", Detail: "One or more fields are invalid.",
			Errors: []httpx.FieldError{{Field: invalid.Field, Code: invalid.Code, Message: invalid.Reason}}}
	}
	a.log.Debug("agent body rejected", "request_id", httpx.RequestID(r.Context()), "error", truncate(err.Error(), 200))
	return &httpx.Problem{Status: http.StatusBadRequest, Code: "bad_request", Detail: "The request body is not valid."}
}

func unavailable(w http.ResponseWriter) *httpx.Problem {
	w.Header().Set("Retry-After", "5")
	return &httpx.Problem{Status: http.StatusServiceUnavailable, Code: "unavailable"}
}

func truncate(s string, n int) string { return s[:min(len(s), n)] }

var refusals = []struct {
	err    error
	status int
	code   string
}{
	{ingest.ErrUnknownHost, http.StatusUnauthorized, "invalid_credentials"},
	{ingest.ErrInvalidToken, http.StatusUnauthorized, "invalid_credentials"},
	{ingest.ErrTokenExpired, http.StatusUnauthorized, "enrollment_token_expired"},
	{ingest.ErrTokenRevoked, http.StatusUnauthorized, "enrollment_token_revoked"},
	{ingest.ErrInvalidTimestamp, http.StatusBadRequest, "invalid_timestamp"},
	{ingest.ErrMaxHosts, http.StatusConflict, "max_hosts_reached"},
	{ingest.ErrGroupNotFound, http.StatusUnprocessableEntity, "group_not_found"},
}

func (a *API) problem(w http.ResponseWriter, r *http.Request, err error) httpx.Problem {
	if errors.Is(err, storemetrics.ErrQueueFull) {
		return *unavailable(w)
	}
	for _, refusal := range refusals {
		if errors.Is(err, refusal.err) {
			if refusal.status == http.StatusUnauthorized {
				challenge(w)
			}
			return httpx.Problem{Status: refusal.status, Code: refusal.code}
		}
	}
	a.log.Error("agent request failed", "request_id", httpx.RequestID(r.Context()), "error", err)
	return httpx.Problem{Status: http.StatusInternalServerError, Code: "internal"}
}

func respond(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(body)
}
