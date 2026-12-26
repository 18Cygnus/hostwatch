package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"

	"github.com/18cygnus/hostwatch/internal/auth"
)

var contract = func() *openapi3.T {
	doc, err := openapi3.NewLoader().LoadFromFile("../../spec/openapi.yaml")
	if err != nil {
		panic(err)
	}
	return doc
}()

func (w *world) call(t *testing.T, path string, r request) *httptest.ResponseRecorder {
	t.Helper()
	if r.url == "" {
		r.url = path
	}
	rec := w.do(r)
	item := contract.Paths.Value(path)
	op := item.GetOperation(r.method)
	input := &openapi3filter.ResponseValidationInput{
		RequestValidationInput: &openapi3filter.RequestValidationInput{
			Request: httptest.NewRequest(r.method, r.url, nil),
			Route:   &routers.Route{Spec: contract, Path: path, PathItem: item, Method: r.method, Operation: op},
		},
		Status: rec.Code, Header: rec.Header(), Body: io.NopCloser(bytes.NewReader(rec.Body.Bytes())),
		Options: &openapi3filter.Options{IncludeResponseStatus: true},
	}
	if err := openapi3filter.ValidateResponse(t.Context(), input); err != nil {
		t.Errorf("%s %s breaks the contract: %d %s: %v", r.method, path, rec.Code, rec.Body, err)
	}
	return rec
}

func into[T any](t *testing.T, rec *httptest.ResponseRecorder, status int) (out T) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("got %d %s, want %d", rec.Code, rec.Body, status)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

type loginReply struct {
	User      map[string]any `json:"user"`
	CSRFToken string         `json:"csrf_token"`
	Session   map[string]any `json:"session"`
}

func credentials(email, pw string) string {
	return fmt.Sprintf(`{"email":%q,"password":%q}`, email, pw)
}

func (w *world) logIn(t *testing.T, email, pw string) cred {
	t.Helper()
	rec := w.call(t, "/api/v1/auth/login", request{method: "POST", body: credentials(email, pw)})
	out := into[loginReply](t, rec, 200)
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatal(cookies)
	}
	return cred{cookie: cookies[0].Value, csrf: out.CSRFToken}
}

func TestFR_AUTH_02_4_AC_SEC_18_CookieAttributesFollowPublicURL(t *testing.T) {
	w := newWorld(t, hubURL)
	w.addUser(t, "ada@example.test", "admin")
	for public, want := range map[string]string{
		hubURL:                     "hw_session=%s; Path=/; Max-Age=2592000; HttpOnly; SameSite=Lax",
		"https://hub.example.test": "__Host-hw_session=%s; Path=/; Max-Age=2592000; HttpOnly; Secure; SameSite=Lax",
	} {
		w.setPublicURL(t, public)
		rec := w.call(t, "/api/v1/auth/login", request{method: "POST", body: credentials("ada@example.test", password), header: map[string]string{"Origin": public}})
		into[loginReply](t, rec, 200)
		cookie := rec.Result().Cookies()[0]
		if got := rec.Header().Get("Set-Cookie"); got != fmt.Sprintf(want, cookie.Value) {
			t.Error(public, got)
		}
	}
}

func TestFR_AUTH_01_2_AC_SEC_01_FailuresLookIdenticalOverHTTP(t *testing.T) {
	w := newWorld(t, hubURL)
	w.addUser(t, "ada@example.test", "admin")
	w.addUser(t, "eve@example.test", "viewer")
	w.exec(t, "UPDATE users SET disabled_at = 1 WHERE email = 'eve@example.test'")
	var seen []string
	for i, c := range [][2]string{{"nobody@example.test", password}, {"ada@example.test", "a wrong passphrase"}, {"eve@example.test", password}} {
		rec := w.call(t, "/api/v1/auth/login", request{method: "POST", body: credentials(c[0], c[1]), peer: fmt.Sprintf("198.51.100.%d:1", i)})
		body, id := rec.Body.String(), rec.Header().Get("X-Request-Id")
		header := rec.Header().Clone()
		header.Del("X-Request-Id")
		seen = append(seen, fmt.Sprint(rec.Code, header, strings.ReplaceAll(body, id, "")))
		if rec.Code != 401 || code(rec) != "invalid_credentials" || len(rec.Result().Cookies()) != 0 {
			t.Error(c[0], rec.Code, body)
		}
	}
	if seen[0] != seen[1] || seen[1] != seen[2] {
		t.Fatal(seen)
	}
}

func TestFR_AUTH_04_1_4_AC_SEC_01_SixthAttemptIs429AndAddressesComeFromTrustedProxiesOnly(t *testing.T) {
	w := newWorld(t, hubURL, "10.0.0.0/8")
	w.addUser(t, "ada@example.test", "admin")
	attempt := func(peer, forwarded, pw string) *httptest.ResponseRecorder {
		h := map[string]string{"Origin": hubURL, "X-Forwarded-For": forwarded}
		return w.call(t, "/api/v1/auth/login", request{method: "POST", body: credentials("ada@example.test", pw), peer: peer, header: h})
	}
	for i := range 5 {
		if got := attempt("203.0.113.9:1", fmt.Sprintf("192.0.2.%d", i), "a wrong passphrase"); got.Code != 401 {
			t.Fatal(got.Code)
		}
	}
	locked := attempt("203.0.113.9:1", "192.0.2.200", password)
	if locked.Code != 429 || code(locked) != "rate_limited" || locked.Header().Get("Retry-After") != "30" ||
		locked.Header().Get("RateLimit-Limit") != "5" || locked.Header().Get("RateLimit-Remaining") != "0" {
		t.Fatal(locked.Code, locked.Header())
	}
	for range 5 {
		attempt("10.0.0.1:1", "192.0.2.1", "a wrong passphrase")
	}
	if got := attempt("10.0.0.1:1", "192.0.2.1", password); got.Code != 429 {
		t.Fatal(got.Code)
	}
	if got := attempt("10.0.0.1:1", "192.0.2.2", password); got.Code != 200 {
		t.Fatal("clients behind the proxy share a lock: ", got.Code)
	}
	for i := range 5 {
		attempt(fmt.Sprintf("[2001:db8:1:2::%d]:1", i+1), "", "a wrong passphrase")
	}
	if got := attempt("[2001:db8:1:2:ffff::9]:1", "", password); got.Code != 429 {
		t.Fatal("IPv6 must be keyed by /64: ", got.Code)
	}
}

func TestFR_AUTH_05_3_BusyHashingIs503WithRetryAfter(t *testing.T) {
	a := account{log: slog.New(slog.DiscardHandler)}
	rec := httptest.NewRecorder()
	a.fail(rec, httptest.NewRequest("POST", "/api/v1/auth/login", nil), auth.ErrBusy)
	if rec.Code != 503 || code(rec) != "unavailable" || rec.Header().Get("Retry-After") != "1" {
		t.Fatal(rec.Code, rec.Header(), rec.Body)
	}
}

func TestLoginRejectsMalformedRequests(t *testing.T) {
	w := newWorld(t, hubURL)
	for body, status := range map[string]int{
		``:   400,
		`{`:  400,
		`[]`: 400,
		`{"email":"a@example.test","password":"x","admin":true}`:             400,
		`{"email":"a@example.test","email":"b@example.test","password":"x"}`: 400,
		`{}`:                              422,
		credentials("a@example.test", ""): 422,
		credentials("a@example.test", strings.Repeat("a", 129)):   422,
		credentials(strings.Repeat("a", 250)+"@a.test", password): 422,
	} {
		rec := w.call(t, "/api/v1/auth/login", request{method: "POST", body: body})
		if rec.Code != status {
			t.Error(body, rec.Code, rec.Body)
		}
	}
}

func TestFR_AUTH_03_10_AccountRoutesEndToEnd(t *testing.T) {
	w := newWorld(t, hubURL)
	w.addUser(t, "ada@example.test", "admin")
	a, b := w.logIn(t, "ada@example.test", password), w.logIn(t, "ada@example.test", password)

	me := into[map[string]any](t, w.call(t, "/api/v1/me", request{method: "GET", as: a}), 200)
	if me["csrf_token"] != a.csrf || fmt.Sprint(me["permissions"]) != "map[can_write:true role:admin token_scope:<nil>]" || me["session"].(map[string]any)["current"] != true {
		t.Fatal(me)
	}

	updated := into[map[string]any](t, w.call(t, "/api/v1/me", request{method: "PATCH", as: a, body: `{"display_name":"Ada L","onboarding_dismissed":true}`}), 200)
	if updated["display_name"] != "Ada L" || updated["onboarding_dismissed_at"] == nil {
		t.Fatal(updated)
	}
	updated = into[map[string]any](t, w.call(t, "/api/v1/me", request{method: "PATCH", as: a, body: `{"onboarding_dismissed":false}`}), 200)
	if updated["display_name"] != "Ada L" || updated["onboarding_dismissed_at"] != nil {
		t.Fatal(updated)
	}
	for _, bad := range []string{`{"display_name":""}`, `{"display_name":"` + strings.Repeat("a", 101) + `"}`} {
		into[any](t, w.call(t, "/api/v1/me", request{method: "PATCH", as: a, body: bad}), 422)
	}

	type list struct {
		Items []map[string]any `json:"items"`
	}
	sessions := into[list](t, w.call(t, "/api/v1/me/sessions", request{method: "GET", as: a}), 200).Items
	if len(sessions) != 2 || sessions[0]["ip"] != "203.0.113.9" {
		t.Fatal(sessions)
	}
	otherID := ""
	for _, s := range sessions {
		if s["current"] == false {
			otherID = s["id"].(string)
		}
	}
	into[any](t, w.call(t, "/api/v1/me/sessions/{session_id}", request{method: "DELETE", url: "/api/v1/me/sessions/ses_nope", as: a}), 404)
	if rec := w.call(t, "/api/v1/me/sessions/{session_id}", request{method: "DELETE", url: "/api/v1/me/sessions/" + otherID, as: a}); rec.Code != 204 || len(rec.Result().Cookies()) != 0 {
		t.Fatal(rec.Code, rec.Result().Cookies())
	}
	into[any](t, w.call(t, "/api/v1/me", request{method: "GET", as: b}), 401)

	b = w.logIn(t, "ada@example.test", password)
	if rec := w.call(t, "/api/v1/me/sessions", request{method: "DELETE", as: a}); rec.Code != 204 {
		t.Fatal(rec.Code)
	}
	into[any](t, w.call(t, "/api/v1/me", request{method: "GET", as: b}), 401)

	wrong := w.call(t, "/api/v1/me/password", request{method: "POST", as: a, body: `{"current_password":"a wrong passphrase","new_password":"another passphrase"}`})
	if code(wrong) != "invalid_credentials" || wrong.Code != 401 {
		t.Fatal(wrong.Code, wrong.Body)
	}
	into[any](t, w.call(t, "/api/v1/me/password", request{method: "POST", as: a, body: `{"current_password":"` + password + `","new_password":"short"}`}), 422)
	changed := w.call(t, "/api/v1/me/password", request{method: "POST", as: a, body: `{"current_password":"` + password + `","new_password":"another passphrase"}`})
	if changed.Code != 204 || len(changed.Result().Cookies()) != 1 || changed.Result().Cookies()[0].Value == a.cookie || changed.Result().Cookies()[0].MaxAge != 2592000 {
		t.Fatal(changed.Code, changed.Result().Cookies())
	}
	into[any](t, w.call(t, "/api/v1/me", request{method: "GET", as: a}), 401)
	a.cookie = changed.Result().Cookies()[0].Value
	profile := w.call(t, "/api/v1/me", request{method: "GET", as: a})
	into[any](t, profile, 200)
	if strings.Contains(profile.Body.String(), "argon2") || strings.Contains(profile.Body.String(), "password_hash") {
		t.Fatal("FR-AUTH-10: the hash is in the response")
	}

	out := w.call(t, "/api/v1/auth/logout", request{method: "POST", as: a})
	if out.Code != 204 || !strings.Contains(out.Header().Get("Set-Cookie"), "Max-Age=0") {
		t.Fatal(out.Code, out.Header())
	}
	into[any](t, w.call(t, "/api/v1/me", request{method: "GET", as: a}), 401)

	current := w.logIn(t, "ada@example.test", "another passphrase")
	id := into[map[string]any](t, w.call(t, "/api/v1/me", request{method: "GET", as: current}), 200)["session"].(map[string]any)["id"].(string)
	own := w.call(t, "/api/v1/me/sessions/{session_id}", request{method: "DELETE", url: "/api/v1/me/sessions/" + id, as: current})
	if own.Code != 204 || !strings.Contains(own.Header().Get("Set-Cookie"), "Max-Age=0") {
		t.Fatal(own.Code, own.Header())
	}
}

type tokenReply struct {
	Token  map[string]any `json:"token"`
	Secret string         `json:"secret"`
}

func TestFR_AUTH_07_1_2_5_TokenRoutesEndToEnd(t *testing.T) {
	w := newWorld(t, hubURL)
	w.addUser(t, "ada@example.test", "admin")
	w.addUser(t, "eve@example.test", "viewer")
	ada, eve := w.logIn(t, "ada@example.test", password), w.logIn(t, "eve@example.test", password)

	denied := w.call(t, "/api/v1/me/tokens", request{method: "POST", as: eve, body: `{"name":"x","scope":"write"}`})
	if denied.Code != 403 || code(denied) != "scope_exceeds_role" || w.denials(t) != 1 {
		t.Fatal(denied.Code, denied.Body, w.denials(t))
	}
	for _, bad := range []string{`{"scope":"read"}`, `{"name":"x","scope":"admin"}`, `{"name":"x","scope":"read","expires_in_days":0}`, `{"name":"x","scope":"read","expires_in_days":3651}`} {
		into[any](t, w.call(t, "/api/v1/me/tokens", request{method: "POST", as: ada, body: bad}), 422)
	}
	read := into[tokenReply](t, w.call(t, "/api/v1/me/tokens", request{method: "POST", as: ada, body: `{"name":"ci","scope":"read","expires_in_days":1}`}), 201)
	me := into[map[string]any](t, w.call(t, "/api/v1/me", request{method: "GET", as: cred{bearer: read.Secret}}), 200)
	if me["csrf_token"] != nil || me["session"] != nil || fmt.Sprint(me["permissions"]) != "map[can_write:false role:admin token_scope:read]" {
		t.Fatal(me)
	}
	refused := w.call(t, "/api/v1/me/tokens", request{method: "GET", as: cred{bearer: read.Secret}})
	if refused.Code != 403 || code(refused) != "session_required" {
		t.Fatal(refused.Code, refused.Body)
	}

	listed := func() []map[string]any {
		return into[struct {
			Items []map[string]any `json:"items"`
		}](t, w.call(t, "/api/v1/me/tokens", request{method: "GET", as: ada}), 200).Items
	}
	items := listed()
	if len(items) != 1 || items[0]["last_used_at"] == nil || items[0]["effective_scope"] != "read" || strings.Contains(fmt.Sprint(items), read.Secret) {
		t.Fatal(items)
	}
	w.clock.Advance(24 * time.Hour)
	expired := w.call(t, "/api/v1/me", request{method: "GET", as: cred{bearer: read.Secret}})
	if expired.Code != 401 || code(expired) != "unauthenticated" || expired.Header().Get("WWW-Authenticate") != `Bearer realm="hostwatch"` {
		t.Fatal(expired.Code, expired.Header())
	}

	write := into[tokenReply](t, w.call(t, "/api/v1/me/tokens", request{method: "POST", as: ada, body: `{"name":"w","scope":"write","expires_in_days":null}`}), 201)
	id := write.Token["id"].(string)
	into[any](t, w.call(t, "/api/v1/me/tokens/{token_id}", request{method: "DELETE", url: "/api/v1/me/tokens/" + id, as: eve}), 404)
	for range 2 {
		if rec := w.call(t, "/api/v1/me/tokens/{token_id}", request{method: "DELETE", url: "/api/v1/me/tokens/" + id, as: ada}); rec.Code != 204 {
			t.Fatal(rec.Code)
		}
	}
	into[any](t, w.call(t, "/api/v1/me", request{method: "GET", as: cred{bearer: write.Secret}}), 401)
}

func (w *world) dump(t *testing.T) string {
	t.Helper()
	var out strings.Builder
	for _, table := range w.strings(t, "SELECT name FROM sqlite_schema WHERE type = 'table' ORDER BY name") {
		columns := w.strings(t, "SELECT 'quote(\"' || name || '\")' FROM pragma_table_info('"+table+"')")
		for _, row := range w.strings(t, "SELECT "+strings.Join(columns, " || '|' || ")+" FROM \""+table+"\"") {
			out.WriteString(table + "|" + row + "\n")
		}
	}
	return out.String()
}

func TestFR_AUTH_06_3_GETNeverChangesData(t *testing.T) {
	w := newWorld(t, hubURL)
	w.addUser(t, "ada@example.test", "admin")
	a := w.logIn(t, "ada@example.test", password)
	gets := 0
	real := AccountHandlers(w.auth, w.clock, slog.New(slog.DiscardHandler))
	for _, rt := range routes {
		if rt.Method != "GET" || real[rt.OperationID] == nil {
			continue
		}
		gets++
		before := w.dump(t)
		url := strings.Replace(rt.Path, "{user_id}", w.userID(t, "ada@example.test"), 1)
		into[any](t, w.call(t, rt.Path, request{method: "GET", url: url, as: a}), 200)
		if after := w.dump(t); after != before {
			t.Error(rt.OperationID, "changed data")
		}
	}
	if gets != 7 {
		t.Fatal("GET routes with a handler: ", gets)
	}
}

func (w *world) auditRows(t *testing.T) []string {
	t.Helper()
	return w.strings(t, `SELECT action || ' ' || outcome || ' ' || (actor_user_id IS NOT NULL) || ' ' || coalesce(target_type, '-') || ' ' || (target_id IS NOT NULL)
		FROM audit_events ORDER BY rowid`)
}

func TestFR_AUTH_09_1_2_S1_11_S1_12_EveryActionLeavesOneRowAndNoSecret(t *testing.T) {
	w := newWorld(t, hubURL)
	w.addUser(t, "ada@example.test", "admin")
	secrets := []string{password, "a wrong passphrase", "another passphrase"}
	var errorBodies strings.Builder
	keep := func(c cred) cred { secrets = append(secrets, c.cookie, c.csrf); return c }
	do := func(path string, r request, status int) *httptest.ResponseRecorder {
		rec := w.call(t, path, r)
		if rec.Code != status {
			t.Fatalf("%s %s: got %d %s, want %d", r.method, path, rec.Code, rec.Body, status)
		}
		if status >= 400 {
			errorBodies.WriteString(rec.Body.String())
		}
		return rec
	}

	do("/api/v1/auth/login", request{method: "POST", body: credentials("ada@example.test", "a wrong passphrase")}, 401)
	a := keep(w.logIn(t, "ada@example.test", password))
	b := keep(w.logIn(t, "ada@example.test", password))
	bID := into[map[string]any](t, w.call(t, "/api/v1/me", request{method: "GET", as: b}), 200)["session"].(map[string]any)["id"].(string)
	do("/api/v1/me/sessions/{session_id}", request{method: "DELETE", url: "/api/v1/me/sessions/" + bID, as: a}, 204)
	do("/api/v1/me/sessions", request{method: "DELETE", as: a}, 204)
	do("/api/v1/me", request{method: "PATCH", as: a, body: `{"display_name":"Ada"}`}, 200)
	token := into[tokenReply](t, w.call(t, "/api/v1/me/tokens", request{method: "POST", as: a, body: `{"name":"ci","scope":"read"}`}), 201)
	secrets = append(secrets, token.Secret)
	do("/api/v1/me/tokens", request{method: "GET", as: cred{bearer: token.Secret}}, 403)
	do("/api/v1/me/tokens/{token_id}", request{method: "DELETE", url: "/api/v1/me/tokens/" + token.Token["id"].(string), as: a}, 204)
	do("/api/v1/me/password", request{method: "POST", as: a, body: `{"current_password":"a wrong passphrase","new_password":"another passphrase"}`}, 401)
	changed := do("/api/v1/me/password", request{method: "POST", as: a, body: `{"current_password":"` + password + `","new_password":"another passphrase"}`}, 204)
	a.cookie = changed.Result().Cookies()[0].Value
	secrets = append(secrets, a.cookie)
	forged := a
	forged.csrf = b.csrf
	do("/api/v1/me", request{method: "PATCH", as: forged, body: `{}`}, 403)
	do("/api/v1/auth/logout", request{method: "POST", as: a}, 204)
	do("/api/v1/me", request{method: "GET", as: a}, 401)

	want := []string{
		"user.login_failed denied 1 user 1",
		"user.login ok 1 session 1",
		"user.login ok 1 session 1",
		"me.session_revoke ok 1 session 1",
		"me.sessions_revoke_others ok 1 user 1",
		"me.update ok 1 user 1",
		"token.create ok 1 api_token 1",
		"authz.denied denied 1 operation 1",
		"token.revoke ok 1 api_token 1",
		"me.password_change denied 1 user 1",
		"me.password_change ok 1 user 1",
		"authz.denied denied 1 operation 1",
		"user.logout ok 1 session 1",
	}
	if got := w.auditRows(t); !slices.Equal(got, want) {
		t.Fatalf("audit:\n%s", strings.Join(got, "\n"))
	}

	db := w.dump(t)
	for _, secret := range secrets {
		for place, text := range map[string]string{"log": w.logs.String(), "errors": errorBodies.String()} {
			if strings.Contains(text, secret) {
				t.Errorf("%q is in the %s", secret, place)
			}
		}
		for _, line := range strings.Split(db, "\n") {
			isCSRFColumn := strings.HasPrefix(line, "sessions|") && strings.Count(line, secret) == 1 && strings.Split(line, "|")[4] == "'"+secret+"'"
			if strings.Contains(line, secret) && !isCSRFColumn {
				t.Errorf("%q is stored in clear: %s", secret, line)
			}
		}
	}
	if len(secrets) < 8 || !strings.Contains(w.logs.String(), "request_id") {
		t.Fatal("the scan did not see what it should")
	}
}

func TestFR_AUTH_09_S1_11_AFailedAuditWriteLetsNothingThrough(t *testing.T) {
	w := newWorld(t, hubURL)
	w.addUser(t, "ada@example.test", "admin")
	w.addUser(t, "eve@example.test", "viewer")
	ada, eve := w.logIn(t, "ada@example.test", password), w.logIn(t, "eve@example.test", password)
	token := into[tokenReply](t, w.call(t, "/api/v1/me/tokens", request{method: "POST", as: ada, body: `{"name":"ci","scope":"read"}`}), 201)
	w.exec(t, "CREATE TRIGGER no_audit BEFORE INSERT ON audit_events BEGIN SELECT RAISE(ABORT, 'no audit'); END")
	w.clock.Advance(time.Hour)
	tables := func() string {
		var kept []string
		for _, line := range strings.Split(w.dump(t), "\n") {
			if strings.HasPrefix(line, "users|") || strings.HasPrefix(line, "api_tokens|") || strings.HasPrefix(line, "sessions|") {
				kept = append(kept, line)
			}
		}
		return strings.Join(kept, "\n")
	}
	w.call(t, "/api/v1/me", request{method: "GET", as: ada})
	before := tables()
	for name, r := range map[string]struct {
		path string
		request
	}{
		"login":    {"/api/v1/auth/login", request{method: "POST", body: credentials("ada@example.test", password)}},
		"logout":   {"/api/v1/auth/logout", request{method: "POST", as: ada}},
		"profile":  {"/api/v1/me", request{method: "PATCH", as: ada, body: `{"display_name":"x"}`}},
		"password": {"/api/v1/me/password", request{method: "POST", as: ada, body: `{"current_password":"` + password + `","new_password":"another passphrase"}`}},
		"token":    {"/api/v1/me/tokens", request{method: "POST", as: ada, body: `{"name":"y","scope":"read"}`}},
		"revoke":   {"/api/v1/me/tokens/{token_id}", request{method: "DELETE", url: "/api/v1/me/tokens/" + token.Token["id"].(string), as: ada}},
		"others":   {"/api/v1/me/sessions", request{method: "DELETE", as: ada}},
	} {
		rec := w.call(t, r.path, r.request)
		if rec.Code != 500 || code(rec) != "internal" || len(rec.Result().Cookies()) != 0 || strings.Contains(rec.Body.String(), "audit") {
			t.Error(name, rec.Code, rec.Body)
		}
	}
	if after := tables(); after != before {
		t.Fatal("an action happened without its audit row")
	}
	denied := w.do(request{method: "POST", url: "/api/v1/me/tokens", as: eve, body: `{"name":"y","scope":"write"}`})
	if denied.Code == 201 {
		t.Fatal(denied.Code)
	}
	if !strings.Contains(w.logs.String(), "no audit") {
		t.Fatal("the failure was not logged")
	}
}

func TestStoreFailureIsA500WithoutDetails(t *testing.T) {
	w := newWorld(t, hubURL)
	w.addUser(t, "ada@example.test", "admin")
	a := w.logIn(t, "ada@example.test", password)
	w.db.Close()
	for _, r := range []request{{method: "GET", url: "/api/v1/me", as: a}, {method: "GET", url: "/api/v1/me", as: cred{bearer: "hwt_TESTTESTTEST"}}, {method: "POST", url: "/api/v1/auth/login", body: credentials("ada@example.test", password)}} {
		rec := w.do(r)
		if rec.Code != 500 || code(rec) != "internal" || strings.Contains(rec.Body.String(), "sql") {
			t.Error(r.url, rec.Code, rec.Body)
		}
	}
}

func TestAC_SEC_02_CookieFromBeforeLoginDiesAtLogin(t *testing.T) {
	w := newWorld(t, hubURL)
	w.addUser(t, "ada@example.test", "admin")
	old := w.logIn(t, "ada@example.test", password)
	fresh := w.call(t, "/api/v1/auth/login", request{method: "POST", body: credentials("ada@example.test", password), as: cred{cookie: old.cookie}})
	into[loginReply](t, fresh, 200)
	if got := fresh.Result().Cookies()[0].Value; got == old.cookie {
		t.Fatal("the session id was reused")
	}
	into[any](t, w.call(t, "/api/v1/me", request{method: "GET", as: old}), 401)
}

func TestFR_AUTH_08_S1_11_AClientThatHangsUpIsStillAudited(t *testing.T) {
	w := newWorld(t, hubURL)
	w.addUser(t, "eve@example.test", "viewer")
	eve := w.logIn(t, "eve@example.test", password)
	p, err := w.auth.Session(t.Context(), eve.cookie)
	if err != nil {
		t.Fatal(err)
	}
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	w.auth.Denied(gone, p, "createGroup", "forbidden", auth.Client{})
	if w.denials(t) != 1 {
		t.Fatal("the row was lost")
	}
}

type whileReading struct {
	body io.Reader
	do   func()
}

func (r *whileReading) Read(p []byte) (int, error) {
	if r.do != nil {
		r.do()
		r.do = nil
	}
	return r.body.Read(p)
}

func TestFR_AUTH_07_S1_09_SessionRevokedWhileTheBodyIsSentGetsNoToken(t *testing.T) {
	w := newWorld(t, hubURL)
	w.addUser(t, "ada@example.test", "admin")
	stolen := w.logIn(t, "ada@example.test", password)
	body := &whileReading{strings.NewReader(`{"name":"late","scope":"write"}`), func() {
		w.exec(t, "UPDATE sessions SET revoked_at = 1, revoked_reason = 'password_change'")
	}}
	req := httptest.NewRequest("POST", "/api/v1/me/tokens", body)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", hubURL)
	req.Header.Set("X-CSRF-Token", stolen.csrf)
	req.AddCookie(&http.Cookie{Name: "hw_session", Value: stolen.cookie})
	rec := httptest.NewRecorder()
	w.handler.ServeHTTP(rec, req)
	if rec.Code != 401 || code(rec) != "unauthenticated" || len(w.strings(t, "SELECT id FROM api_tokens")) != 0 {
		t.Fatal(rec.Code, rec.Body)
	}
}

func TestFR_AUTH_04_SuccessfulLoginsAreCappedPerAddress(t *testing.T) {
	w := newWorld(t, hubURL)
	w.addUser(t, "ada@example.test", "viewer")
	for range 60 {
		w.logIn(t, "ada@example.test", password)
	}
	rec := w.call(t, "/api/v1/auth/login", request{method: "POST", body: credentials("ada@example.test", password)})
	if rec.Code != 429 || code(rec) != "rate_limited" || rec.Header().Get("Retry-After") != "1" || len(w.strings(t, "SELECT id FROM sessions")) != 60 {
		t.Fatal(rec.Code, rec.Header())
	}
	w.clock.Advance(time.Second)
	w.logIn(t, "ada@example.test", password)
}

func TestAClientThatHangsUpIsNotLoggedAsAnError(t *testing.T) {
	w := newWorld(t, hubURL)
	w.addUser(t, "ada@example.test", "admin")
	a := w.logIn(t, "ada@example.test", password)
	send := func(method, path string, during bool) int {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		body := io.Reader(strings.NewReader(credentials("ada@example.test", password)))
		if during {
			body = &whileReading{body, cancel}
		} else {
			cancel()
		}
		req := httptest.NewRequestWithContext(ctx, method, path, body)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", hubURL)
		req.AddCookie(&http.Cookie{Name: "hw_session", Value: a.cookie})
		rec := httptest.NewRecorder()
		w.handler.ServeHTTP(rec, req)
		return rec.Code
	}
	send("GET", "/api/v1/me", false)
	send("POST", "/api/v1/auth/login", true)
	if log := w.logs.String(); strings.Contains(log, "level=ERROR") {
		t.Fatal(log)
	}
}

func TestFR_AUTH_10_PatchMeRefusesNull(t *testing.T) {
	w := newWorld(t, hubURL)
	w.addUser(t, "ada@example.test", "admin")
	a := w.logIn(t, "ada@example.test", password)
	before := w.dump(t)
	for _, body := range []string{`null`, `[]`, `{"display_name":null}`, `{"onboarding_dismissed":null}`, `{"display_name":"x","extra":1}`, `{"display_name":1}`} {
		rec := w.call(t, "/api/v1/me", request{method: "PATCH", as: a, body: body})
		if rec.Code != 400 || code(rec) != "bad_request" {
			t.Error(body, rec.Code, rec.Body)
		}
	}
	if w.dump(t) != before {
		t.Error("a refused body changed data")
	}
}

func TestAC_SEC_02_HostCookieFromBeforeLoginDiesAtLogin(t *testing.T) {
	const public = "https://hub.example.test"
	w := newWorld(t, public)
	w.addUser(t, "ada@example.test", "admin")
	logIn := func(old string) string {
		header := map[string]string{"Origin": public}
		if old != "" {
			header["Cookie"] = "__Host-hw_session=" + old
		}
		rec := w.call(t, "/api/v1/auth/login", request{method: "POST", body: credentials("ada@example.test", password), header: header})
		into[loginReply](t, rec, 200)
		return rec.Result().Cookies()[0].Value
	}
	old := logIn("")
	logIn(old)
	if _, err := w.auth.Session(t.Context(), old); !errors.Is(err, auth.ErrUnauthenticated) {
		t.Fatal("the old session lives on: ", err)
	}
}

func TestFR_HUB_01_SignedInCallersHaveTheirOwnRateBucket(t *testing.T) {
	w := newWorld(t, hubURL)
	admin, _ := w.people(t)
	for i := range 70 {
		if got := w.do(request{method: "GET", url: "/api/v1/me", as: admin}); got.Code != 200 || got.Header().Get("RateLimit-Limit") != "100" {
			t.Fatal(i, got.Code, got.Header())
		}
	}
	if got := w.do(request{method: "GET", url: "/api/v1/me"}); got.Code != 401 {
		t.Fatal("the signed-in caller spent the address bucket: ", got.Code)
	}
}

func TestFR_AUTH_07_OnlyTheBearerSchemeInAnyCaseCarriesAToken(t *testing.T) {
	w := newWorld(t, hubURL)
	admin, _ := w.people(t)
	token := w.tokenFor(t, admin, "read").bearer
	for header, status := range map[string]int{"Bearer " + token: 200, "bearer " + token: 200, "BEARER " + token: 200,
		"Basic " + token: 401, "Token " + token: 401, token: 401} {
		if got := w.do(request{method: "GET", url: "/api/v1/me", header: map[string]string{"Authorization": header}}); got.Code != status {
			t.Error(header[:6], got.Code)
		}
	}
}

func TestFR_AUTH_07_2_TokenListShowsTheScopeThatStillApplies(t *testing.T) {
	w := newWorld(t, hubURL)
	w.addUser(t, "ada@example.test", "admin")
	w.addUser(t, "root@example.test", "admin")
	ada := w.logIn(t, "ada@example.test", password)
	into[tokenReply](t, w.call(t, "/api/v1/me/tokens", request{method: "POST", as: ada, body: `{"name":"w","scope":"write"}`}), 201)
	w.exec(t, "UPDATE users SET role = 'viewer' WHERE email = 'ada@example.test'")
	items := into[struct {
		Items []map[string]any `json:"items"`
	}](t, w.call(t, "/api/v1/me/tokens", request{method: "GET", as: ada}), 200).Items
	if len(items) != 1 || items[0]["scope"] != "write" || items[0]["effective_scope"] != "read" {
		t.Fatal(items)
	}
}

func TestFR_AUTH_04_LockedPasswordChangeSaysWhenToRetry(t *testing.T) {
	w := newWorld(t, hubURL)
	w.addUser(t, "ada@example.test", "admin")
	a := w.logIn(t, "ada@example.test", password)
	change := func() *httptest.ResponseRecorder {
		return w.call(t, "/api/v1/me/password", request{method: "POST", as: a, body: `{"current_password":"a wrong passphrase","new_password":"another passphrase"}`})
	}
	for range 5 {
		into[any](t, change(), 401)
	}
	got := change()
	if got.Code != 429 || got.Header().Get("Retry-After") != "30" || got.Header().Get("RateLimit-Limit") != "5" || got.Header().Get("RateLimit-Remaining") != "0" {
		t.Fatal(got.Code, got.Header())
	}
}

func TestAFailedRequestIsLogged(t *testing.T) {
	w := newWorld(t, hubURL)
	w.addUser(t, "ada@example.test", "admin")
	a := w.logIn(t, "ada@example.test", password)
	w.exec(t, "CREATE TRIGGER no_audit BEFORE INSERT ON audit_events BEGIN SELECT RAISE(ABORT, 'no audit'); END")
	into[any](t, w.call(t, "/api/v1/me", request{method: "PATCH", as: a, body: `{}`}), 500)
	if log := w.logs.String(); !strings.Contains(log, `level=ERROR msg="request failed"`) || !strings.Contains(log, "no audit") {
		t.Fatal(log)
	}
}

func TestFR_AUTH_02_3_GETAnswersWithoutWaitingForABodyAndClosesTheConnection(t *testing.T) {
	w := newWorld(t, hubURL)
	w.addUser(t, "ada@example.test", "admin")
	a := w.logIn(t, "ada@example.test", password)
	s := httptest.NewServer(w.handler)
	t.Cleanup(s.Close)
	for _, c := range []struct{ request, path, header, sent, status string }{
		{"GET", "/api/v1/me", "Content-Type: application/json\r\nContent-Length: 10\r\n", "{", "200"},
		{"GET", "/api/v1/me/sessions", "Content-Length: 10\r\n", "", "200"},
		{"HEAD", "/api/v1/me/tokens", "Content-Type: text/plain\r\nContent-Length: 1000000\r\n", "x", "200"},
		{"GET", "/api/v1/me", "Transfer-Encoding: chunked\r\n", "5\r\nabc", "200"},
		{"GET", "/api/v1/me", "Expect: 100-continue\r\nContent-Type: application/json\r\nContent-Length: 10\r\n", "", "200"},
	} {
		conn, err := net.Dial("tcp", s.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		conn.SetDeadline(time.Now().Add(5 * time.Second))
		fmt.Fprintf(conn, "%s %s HTTP/1.1\r\nHost: hub.example.test\r\nCookie: hw_session=%s\r\n%s\r\n%s", c.request, c.path, a.cookie, c.header, c.sent)
		reply, err := io.ReadAll(conn)
		conn.Close()
		if err != nil || !strings.HasPrefix(string(reply), "HTTP/1.1 "+c.status) || !strings.Contains(string(reply), "Connection: close\r\n") {
			t.Errorf("%s %s with a held body: %v\n%.200s", c.request, c.path, err, reply)
		}
	}
	rec := w.do(request{method: "GET", url: "/api/v1/me", as: a})
	if rec.Code != 200 || rec.Header().Get("Connection") != "" {
		t.Fatal("a GET without a body must keep the connection: ", rec.Code, rec.Header())
	}
}
