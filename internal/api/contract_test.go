package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"

	"github.com/18cygnus/hostwatch/internal/backup"
	"github.com/18cygnus/hostwatch/internal/httpx"
	"github.com/18cygnus/hostwatch/internal/ids"
	"github.com/18cygnus/hostwatch/internal/secrets"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

func (w *world) answering(h http.HandlerFunc) *world {
	c := *w
	open := func(_ http.ResponseWriter, r *http.Request, _ Route) (*http.Request, string, *httpx.Problem) {
		return r, "", nil
	}
	m := mux(Config{Clock: w.clock, Authorize: open, Fallback: http.NotFoundHandler()}, routes, nil, allHandlers(routes, h))
	c.handler = httpx.Wrap(m, httpx.Options{Log: slog.New(slog.DiscardHandler), Clock: w.clock, PublicURL: func() string { return "" }})
	return &c
}

func isProblem(t *testing.T, what string, rec *httptest.ResponseRecorder, status int, problem string) {
	t.Helper()
	var body struct {
		Status     int    `json:"status"`
		Code       string `json:"code"`
		RequestID  string `json:"request_id"`
		RetryAfter int    `json:"retry_after_seconds"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Errorf("%s: %d %q: %v", what, rec.Code, rec.Body, err)
		return
	}
	if rec.Code != status || body.Status != status || body.Code != problem || body.RequestID == "" || body.RequestID != rec.Header().Get("X-Request-Id") {
		t.Errorf("%s: %d %s, want %d %s", what, rec.Code, rec.Body, status, problem)
	}
	if status == 429 || status == 503 {
		if seconds, err := strconv.Atoi(rec.Header().Get("Retry-After")); err != nil || seconds < 1 || seconds != body.RetryAfter {
			t.Errorf("%s: Retry-After %q, retry_after_seconds %d", what, rec.Header().Get("Retry-After"), body.RetryAfter)
		}
	}
}

func TestAC_API_14_EveryOperationsSharedErrorsMatchTheContract(t *testing.T) {
	w := newWorld(t, hubURL)
	admin, viewer := w.people(t)
	reads, writes := w.tokenFor(t, admin, "read"), w.tokenFor(t, admin, "write")
	for _, o := range operations(t) {
		agent := strings.HasPrefix(o.path, "/agent/")
		for status, response := range o.responses.Map() {
			problem := response.Value.Content["application/problem+json"]
			if status >= "400" && (len(response.Value.Content) != 1 || problem == nil || problem.Schema.Ref != "#/components/schemas/Problem") {
				t.Errorf("%s %s: the contract does not give a Problem", o.id, status)
			}
		}
		owed := map[int]bool{401: o.minRole != "public", 403: !agent && (o.write() || o.minRole == "admin" || o.sessionOnly),
			413: o.takesBody, 415: o.takesBody && !agent, 429: true, 500: true}
		for _, status := range []int{401, 403, 413, 415, 429, 500, 503} {
			what := o.id + " " + strconv.Itoa(status)
			if o.responses.Status(status) == nil {
				if owed[status] {
					t.Errorf("%s: the hub answers it and the contract does not say so", what)
				}
				continue
			}
			from, r, problem := w.stubbed(), request{method: o.method, url: o.url()}, ""
			handler := func(problem string) *world {
				return w.answering(func(out http.ResponseWriter, in *http.Request) {
					httpx.WriteProblem(out, in, httpx.Problem{Status: status, Code: problem})
				})
			}
			switch status {
			case 401:
				problem = "unauthenticated"
				if o.minRole == "public" || agent {
					from = handler(problem)
				} else {
					r.as = cred{bearer: "hwt_TESTTESTTEST"}
				}
			case 403:
				switch {
				case o.sessionOnly:
					problem, r.as = "session_required", writes
				case o.scope == "write" && o.minRole != "public":
					problem, r.as = "scope_insufficient", reads
				case o.minRole == "admin":
					problem, r.as = "forbidden", viewer
				default:
					problem, r.as, r.header = "origin_mismatch", admin, map[string]string{"Origin": "https://evil.example"}
				}
			case 413, 415:
				problem = "payload_too_large"
				r.body = strings.Repeat(" ", 256<<10+1)
				if status == 415 {
					problem, r.body = "unsupported_media_type", "x"
					r.header = map[string]string{"Origin": hubURL, "Content-Type": "text/plain"}
				}
				if agent || !o.write() {
					from = handler(problem)
				}
			case 429:
				problem = "rate_limited"
				production := maps.Clone(classes)
				for name, class := range production {
					class.burst = 1
					classes[name] = class
				}
				from = w.stubbed()
				maps.Copy(classes, production)
				from.do(r)
			case 500:
				problem = "internal"
				from = w.answering(func(http.ResponseWriter, *http.Request) { panic("on purpose") })
			case 503:
				problem = "unavailable"
				from = w.answering(Unavailable)
			}
			rec := from.call(t, o.path, r)
			isProblem(t, what, rec, status, problem)
			if status == 401 && r.as.bearer != "" && rec.Header().Get("WWW-Authenticate") != `Bearer realm="hostwatch"` {
				t.Errorf("%s: challenge %q", what, rec.Header().Get("WWW-Authenticate"))
			}
			if status == 429 && (rec.Header().Get("RateLimit-Limit") != "1" || rec.Header().Get("RateLimit-Remaining") != "0" || rec.Header().Get("RateLimit-Reset") == "") {
				t.Errorf("%s: %v", what, rec.Header())
			}
		}
	}
}

func newContractWorld(t *testing.T) *checkWorld {
	t.Helper()
	w := newCheckWorld(t)
	key, err := secrets.Create(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	handlers := AccountHandlers(w.auth, w.clock, log)
	for _, set := range []map[string]http.Handler{
		InventoryHandlers(w.db, w.agents, w.engine, w.clock, log),
		CheckHandlers(w.db, w.scheduler, testkit.Guard(), w.publish, w.engine, w.clock, log),
		SilenceHandlers(w.db, func() {}, w.clock, log),
		ChannelHandlers(w.db, key, testkit.Guard(), w.publish, func() {}, w.clock, log),
		{"getHealth": Health(log, func(context.Context) error { return nil })},
	} {
		maps.Copy(handlers, set)
	}
	w.handler = w.serve(log, handlers)
	return w
}

func TestAC_API_14_RefusedInputAndUnknownIdsMatchTheContract(t *testing.T) {
	w, setup := newContractWorld(t), newSetupWorld(t, "")
	now := w.clock.Now()
	check := w.add(t, "web").ID
	group := w.group(t, "Production").ID
	window := into[windowOut](t, w.send(t, "POST", "/api/v1/maintenance-windows", "",
		`{"name":"patching","kind":"once","starts_at":"`+now.Add(time.Hour).UTC().Format(time.RFC3339)+`","ends_at":"`+now.Add(2*time.Hour).UTC().Format(time.RFC3339)+`",`+everything+`}`, 201), 201).ID
	rule := w.strings(t, "SELECT id FROM alert_rules ORDER BY id LIMIT 1")[0]
	incident := w.ruleIncident(t, "a", rule, "open", now)

	const unknown = `{"nope":1}`
	for _, c := range []struct {
		in           *world
		method, path string
		url, body    string
		status       int
		problem      string
	}{
		{w.world, "GET", "/api/v1/users", "/api/v1/users?limit=0", "", 400, "bad_request"},
		{w.world, "GET", "/api/v1/invites", "/api/v1/invites?limit=x", "", 400, "bad_request"},
		{w.world, "GET", "/api/v1/admin/api-tokens", "/api/v1/admin/api-tokens?limit=201", "", 400, "bad_request"},
		{w.world, "GET", "/api/v1/groups", "/api/v1/groups?cursor=!", "", 400, "bad_request"},
		{w.world, "GET", "/api/v1/tags", "/api/v1/tags?limit=0", "", 400, "bad_request"},
		{w.world, "GET", "/api/v1/channels", "/api/v1/channels?limit=0", "", 400, "bad_request"},
		{w.world, "GET", "/api/v1/maintenance-windows", "/api/v1/maintenance-windows?limit=0", "", 400, "bad_request"},
		{w.world, "GET", "/api/v1/checks", "/api/v1/checks?state=broken", "", 400, "bad_request"},
		{w.world, "GET", "/api/v1/checks/summary", "/api/v1/checks/summary?range=1y", "", 400, "bad_request"},
		{w.world, "GET", "/api/v1/checks/sparklines", "/api/v1/checks/sparklines?points=0", "", 400, "bad_request"},
		{w.world, "GET", "/api/v1/checks/{check_id}/results", "/api/v1/checks/" + check + "/results?limit=0", "", 400, "bad_request"},
		{w.world, "GET", "/api/v1/checks/{check_id}/series", "/api/v1/checks/" + check + "/series?range=2h", "", 400, "bad_request"},
		{w.world, "GET", "/api/v1/hosts/summary", "/api/v1/hosts/summary?group_id=x1", "", 400, "bad_request"},
		{w.world, "POST", "/api/v1/tags", "", unknown, 400, "bad_request"},
		{w.world, "POST", "/api/v1/me/tokens", "", unknown, 400, "bad_request"},
		{w.world, "POST", "/api/v1/me/password", "", unknown, 400, "bad_request"},
		{w.world, "POST", "/api/v1/invites/preview", "", unknown, 400, "bad_request"},
		{w.world, "POST", "/api/v1/invites/accept", "", unknown, 400, "bad_request"},
		{w.world, "PATCH", "/api/v1/groups/{group_id}", "/api/v1/groups/" + group, unknown, 400, "bad_request"},
		{w.world, "POST", "/api/v1/alert-rules/{rule_id}/mute", "/api/v1/alert-rules/" + rule + "/mute", unknown, 400, "bad_request"},
		{w.world, "PATCH", "/api/v1/maintenance-windows/{window_id}", "/api/v1/maintenance-windows/" + window, unknown, 400, "bad_request"},
		{setup.world, "POST", bootstrapPath, "", unknown, 400, "bad_request"},
		{setup.world, "POST", recoveryPath, "", unknown, 400, "bad_request"},

		{w.world, "PATCH", "/api/v1/groups/{group_id}", "/api/v1/groups/" + group, `{"name":""}`, 422, "validation_failed"},
		{w.world, "POST", "/api/v1/alert-rules/{rule_id}/mute", "/api/v1/alert-rules/" + rule + "/mute", `{}`, 422, "validation_failed"},
		{w.world, "POST", "/api/v1/incidents/{incident_id}/mute", "/api/v1/incidents/" + incident + "/mute", `{}`, 422, "validation_failed"},
		{w.world, "POST", "/api/v1/invites/preview", "", `{}`, 410, "invite_gone"},
		{setup.world, "POST", recoveryPath, "", `{}`, 401, "invalid_setup_code"},

		{w.world, "GET", "/api/v1/channels/{channel_id}", "/api/v1/channels/" + ids.New(ids.Channel, now), "", 404, "not_found"},
		{w.world, "GET", "/api/v1/checks/{check_id}", "/api/v1/checks/" + ids.New(ids.Check, now), "", 404, "not_found"},
		{w.world, "GET", "/api/v1/checks/{check_id}/results", "/api/v1/checks/" + ids.New(ids.Check, now) + "/results", "", 404, "not_found"},
		{w.world, "GET", "/api/v1/checks/{check_id}/series", "/api/v1/checks/" + ids.New(ids.Check, now) + "/series?range=24h", "", 404, "not_found"},
		{w.world, "GET", "/api/v1/enrollment-tokens/{enrollment_token_id}", "/api/v1/enrollment-tokens/" + ids.New(ids.Token, now), "", 404, "not_found"},
	} {
		as := w.admin
		if c.in == setup.world {
			as = cred{}
		}
		rec := c.in.call(t, c.path, request{method: c.method, url: c.url, body: c.body, as: as})
		isProblem(t, c.method+" "+c.url+" "+c.path+" "+c.body, rec, c.status, c.problem)
	}
}

func TestAC_SEC_04_ReadTokenOfAnAdminGetsContractAnswers(t *testing.T) {
	w := newContractWorld(t)
	made, reads := w.token(t, `{}`), w.tokenFor(t, w.admin, "read")
	user := w.strings(t, "SELECT id FROM users WHERE role = 'viewer'")[0]
	for path, url := range map[string]string{
		"/api/v1/users/{user_id}":                         "/api/v1/users/" + user,
		"/api/v1/enrollment-tokens":                       "/api/v1/enrollment-tokens",
		"/api/v1/enrollment-tokens/{enrollment_token_id}": "/api/v1/enrollment-tokens/" + made.Token.ID,
	} {
		rec := w.call(t, path, request{method: "GET", url: url, as: reads})
		if rec.Code != 200 || strings.Contains(rec.Body.String(), made.Secret) {
			t.Error(url, rec.Code, rec.Body)
		}
	}
}

func TestFR_HUB_05_HealthAnswersMatchTheContract(t *testing.T) {
	w := newContractWorld(t)
	rec := w.call(t, "/healthz", request{method: "GET"})
	if rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body)
	}
}

func TestFR_HUB_07_TheStreamAnswerMatchesTheContract(t *testing.T) {
	w := newHubWorld(t)
	admin, _ := w.people(t)
	stream := subscribe(t, http.DefaultClient, w.listen(t).URL, admin, "")
	stream.opened(t)
	item := contract.Paths.Value("/api/v1/stream")
	err := openapi3filter.ValidateResponse(t.Context(), &openapi3filter.ResponseValidationInput{
		RequestValidationInput: &openapi3filter.RequestValidationInput{
			Request: stream.res.Request,
			Route:   &routers.Route{Spec: contract, Path: "/api/v1/stream", PathItem: item, Method: "GET", Operation: item.Get},
		},
		Status: stream.res.StatusCode, Header: stream.res.Header,
		Options: &openapi3filter.Options{IncludeResponseStatus: true, ExcludeResponseBody: true},
	})
	if err != nil || item.Get.Responses.Status(200).Value.Content[stream.res.Header.Get("Content-Type")] == nil || stream.res.Header.Get("Cache-Control") != "no-store" {
		t.Fatal(stream.res.StatusCode, stream.res.Header, err)
	}
}

func TestFR_BACKUP_06_AC_API_14_AFolderThatDoesNotAnswerIsA503OfTheContract(t *testing.T) {
	w := newWorld(t, hubURL)
	admin, _ := w.people(t)
	from := w.answering(func(out http.ResponseWriter, in *http.Request) {
		var hung refusal
		if !errors.As(unopened(out, backup.ErrHung), &hung) {
			t.Error("a folder that hangs is not a refusal")
		}
		httpx.WriteProblem(out, in, httpx.Problem(hung))
	})
	for _, o := range operations(t) {
		if o.id == "downloadBackup" || o.id == "verifyBackup" {
			isProblem(t, o.id, from.call(t, o.path, request{method: o.method, url: o.url(), as: admin}), 503, "unavailable")
		}
	}
}

func TestAC_API_14_NoOperationPromisesA422ItNeverAnswers(t *testing.T) {
	for _, o := range operations(t) {
		if (o.id == "getRecoveryKey" || o.id == "previewInvite") && o.responses.Status(422) != nil {
			t.Errorf("%s answers a bad body with 400 and declares 422", o.id)
		}
	}
}
