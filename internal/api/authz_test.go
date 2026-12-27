package api

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/18cygnus/hostwatch/internal/auth"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/httpx"
	"github.com/18cygnus/hostwatch/internal/ids"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

const (
	hubURL   = "http://hub.example.test"
	password = "correct horse battery"
)

type operation struct {
	method, path, id, minRole, scope string
	sessionOnly, takesBody           bool
	responses                        *openapi3.Responses
	security                         openapi3.SecurityRequirements
}

func (o operation) write() bool { return o.method != http.MethodGet }

func (o operation) url() string {
	return regexp.MustCompile(`\{[^}]+\}`).ReplaceAllString(o.path, "x1")
}

func operations(t *testing.T) (out []operation) {
	t.Helper()
	doc, err := openapi3.NewLoader().LoadFromFile("../../spec/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for path, item := range doc.Paths.Map() {
		for method, op := range item.Operations() {
			o := operation{method: method, path: path, id: op.OperationID,
				takesBody: op.RequestBody != nil, responses: op.Responses,
				minRole: op.Extensions["x-hw-min-role"].(string), scope: op.Extensions["x-hw-token-scope"].(string),
				sessionOnly: op.Extensions["x-hw-session-only"].(bool)}
			if op.Security != nil {
				o.security = *op.Security
			}
			out = append(out, o)
		}
	}
	slices.SortFunc(out, func(a, b operation) int { return strings.Compare(a.id, b.id) })
	if len(out) != len(routes) {
		t.Fatalf("openapi has %d operations, the table %d", len(out), len(routes))
	}
	return out
}

type world struct {
	db      *sqlitex.DB
	dbDir   string
	clock   *clock.Fake
	auth    *auth.Service
	logs    *strings.Builder
	trusted []netip.Prefix
	handler http.Handler
}

type lockedWriter struct {
	w  io.Writer
	mu chan struct{}
}

func (l lockedWriter) Write(p []byte) (int, error) {
	l.mu <- struct{}{}
	defer func() { <-l.mu }()
	return l.w.Write(p)
}

func newWorld(t *testing.T, publicURL string, trusted ...string) *world {
	t.Helper()
	dir := t.TempDir()
	db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: dir, Readers: 2})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	w := &world{db: db, dbDir: dir, clock: testkit.NewClock(), logs: &strings.Builder{}}
	for _, p := range trusted {
		w.trusted = append(w.trusted, netip.MustParsePrefix(p))
	}
	log := slog.New(slog.NewTextHandler(lockedWriter{w.logs, make(chan struct{}, 1)}, &slog.HandlerOptions{Level: slog.LevelDebug}))
	w.auth = auth.New(db.Hostwatch, w.clock, log, httpx.FailureAudits(w.clock))
	w.setPublicURL(t, publicURL)
	w.handler = w.serve(log, AccountHandlers(w.auth, w.clock, log))
	return w
}

func (w *world) serve(log *slog.Logger, real map[string]http.Handler) http.Handler {
	handlers := allHandlers(routes, okHandler)
	for id, h := range real {
		handlers[id] = h
	}
	m := mux(Config{Clock: w.clock, Authorize: Authorize(w.auth, w.clock, log), Fallback: http.NotFoundHandler()}, routes, nil, handlers)
	return httpx.Wrap(m, httpx.Options{Log: log, Clock: w.clock, TrustedProxies: w.trusted, PublicURL: func() string { return "" }})
}

func (w *world) stubbed() *world {
	c := *w
	c.handler = w.serve(slog.New(slog.DiscardHandler), nil)
	return &c
}

func (w *world) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	err := w.db.Hostwatch.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
		_, err := tx.Exec(query, args...)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func (w *world) strings(t *testing.T, query string) (out []string) {
	t.Helper()
	err := w.db.Hostwatch.Reader.Do(context.Background(), func(tx *sqlitex.Tx) error {
		rows, err := tx.QueryContext(context.Background(), query)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				return err
			}
			out = append(out, s)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (w *world) setPublicURL(t *testing.T, url string) {
	t.Helper()
	w.exec(t, "UPDATE hub_settings SET public_url = NULLIF(?, '')", url)
}

func (w *world) addUser(t *testing.T, email, role string) {
	t.Helper()
	hash, err := w.auth.HashPassword(t.Context(), password)
	if err != nil {
		t.Fatal(err)
	}
	u := storeconfig.User{ID: ids.New(ids.User, w.clock.Now()), Email: email, DisplayName: role, Role: role,
		PasswordHash: hash, CreatedVia: "cli", CreatedAt: w.clock.Now()}
	err = w.db.Hostwatch.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
		return storeconfig.InsertUser(context.Background(), tx, u)
	})
	if err != nil {
		t.Fatal(err)
	}
}

type cred struct {
	name, cookie, csrf, bearer, role, scope string
}

func (c cred) session() bool { return c.cookie != "" }

func (w *world) sessionFor(t *testing.T, email, role string) cred {
	t.Helper()
	got, _, err := w.auth.Login(t.Context(), email, password, nil, auth.Client{IP: "203.0.113.9", Key: "203.0.113.9"})
	if err != nil {
		t.Fatal(err)
	}
	return cred{name: role + " session", cookie: got.Secret, csrf: got.Session.CSRFToken, role: role}
}

func (w *world) tokenFor(t *testing.T, c cred, scope string) cred {
	t.Helper()
	p, err := w.auth.Session(t.Context(), c.cookie)
	if err != nil {
		t.Fatal(err)
	}
	_, secret, err := w.auth.CreateToken(t.Context(), p, scope, scope, 0, auth.Client{})
	if err != nil {
		t.Fatal(err)
	}
	return cred{name: c.role + " " + scope + " token", bearer: secret, role: c.role, scope: scope}
}

func (w *world) people(t *testing.T) (admin, viewer cred) {
	t.Helper()
	w.addUser(t, "ada@example.test", "admin")
	w.addUser(t, "eve@example.test", "viewer")
	return w.sessionFor(t, "ada@example.test", "admin"), w.sessionFor(t, "eve@example.test", "viewer")
}

type request struct {
	method, url, body, peer string
	as                      cred
	header                  map[string]string
}

func (w *world) do(r request) *httptest.ResponseRecorder {
	var body io.Reader
	if r.body != "" {
		body = strings.NewReader(r.body)
	}
	req := httptest.NewRequest(r.method, r.url, body)
	req.Host = "hub.example.test"
	req.RemoteAddr = "203.0.113.9:1234"
	if r.peer != "" {
		req.RemoteAddr = r.peer
	}
	if r.body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if r.as.cookie != "" {
		req.AddCookie(&http.Cookie{Name: "hw_session", Value: r.as.cookie})
	}
	if r.as.csrf != "" {
		req.Header.Set("X-CSRF-Token", r.as.csrf)
	}
	if r.as.bearer != "" {
		req.Header.Set("Authorization", "Bearer "+r.as.bearer)
	}
	if r.method != http.MethodGet && r.header == nil {
		req.Header.Set("Origin", hubURL)
	}
	for k, v := range r.header {
		switch {
		case k == "Host":
			req.Host = v
		case k == "Cookie" && v != "":
			req.Header.Add(k, v)
		case v != "":
			req.Header.Set(k, v)
		}
	}
	rec := httptest.NewRecorder()
	w.handler.ServeHTTP(rec, req)
	return rec
}

func code(rec *httptest.ResponseRecorder) string {
	_, rest, found := strings.Cut(rec.Body.String(), `"code":"`)
	if !found {
		return ""
	}
	name, _, _ := strings.Cut(rest, `"`)
	return name
}

func (w *world) denials(t *testing.T) int {
	t.Helper()
	return len(w.strings(t, "SELECT id FROM audit_events WHERE action = 'authz.denied' AND outcome = 'denied'"))
}

func expected(o operation, c cred) (int, string) {
	switch {
	case o.minRole == "public":
		return 200, ""
	case o.minRole != "viewer" && o.minRole != "admin", c.role == "":
		return 401, "unauthenticated"
	case o.sessionOnly && !c.session():
		return 403, "session_required"
	case o.minRole == "admin" && c.role != "admin":
		return 403, "forbidden"
	case !c.session() && o.scope == "write" && c.scope != "write":
		return 403, "scope_insufficient"
	}
	return 200, ""
}

func TestFR_AUTH_08_2_AC_SEC_04_S1_02_EveryRouteAgainstEveryCredential(t *testing.T) {
	w := newWorld(t, hubURL)
	admin, viewer := w.people(t)
	stale := w.sessionFor(t, "ada@example.test", "admin")
	w.exec(t, "UPDATE sessions SET expires_at = 1 WHERE csrf_token = ?", stale.csrf)
	stale.name, stale.role = "expired session", ""
	credentials := []cred{
		{name: "nothing"}, admin, viewer, stale,
		w.tokenFor(t, admin, "read"), w.tokenFor(t, admin, "write"), w.tokenFor(t, viewer, "read"),
		{name: "enrollment token", bearer: "hwe_TESTTESTTEST"}, {name: "agent secret", bearer: "hwa_TESTTESTTEST"},
	}
	for _, o := range operations(t) {
		for _, c := range credentials {
			before := w.denials(t)
			got := w.stubbed().do(request{method: o.method, url: o.url(), as: c})
			status, problem := expected(o, c)
			if got.Code != status || code(got) != problem {
				t.Errorf("%s as %s: %d %s, want %d %s", o.id, c.name, got.Code, code(got), status, problem)
			}
			audited := 0
			if status == 403 && (o.write() || o.scope == "write" || problem == "session_required") {
				audited = 1
			}
			if n := w.denials(t) - before; n != audited {
				t.Errorf("%s as %s: %d audit rows, want %d", o.id, c.name, n, audited)
			}
		}
	}
}

func TestFR_AUTH_08_1_EveryAPIRouteDeclaresARole(t *testing.T) {
	for _, o := range operations(t) {
		if strings.HasPrefix(o.path, "/api/v1/") && !slices.Contains([]string{"public", "viewer", "admin"}, o.minRole) {
			t.Error(o.id, o.minRole)
		}
	}
}

func TestFR_AUTH_07_3_6_TokensCannotManageAccessOrReachAgentRoutes(t *testing.T) {
	w := newWorld(t, hubURL)
	admin, _ := w.people(t)
	token := w.tokenFor(t, admin, "write")
	for _, url := range []string{"POST /api/v1/me/tokens", "POST /api/v1/invites", "PATCH /api/v1/users/x1", "POST /api/v1/me/password",
		"GET /api/v1/admin/api-tokens", "DELETE /api/v1/admin/api-tokens/x1"} {
		method, path, _ := strings.Cut(url, " ")
		if got := w.stubbed().do(request{method: method, url: path, as: token}); got.Code != 403 {
			t.Error(url, got.Code)
		}
	}
	for _, path := range []string{"/agent/v1/push", "/agent/v1/enroll"} {
		if got := w.stubbed().do(request{method: "POST", url: path, as: token}); got.Code != 401 {
			t.Error(path, got.Code)
		}
	}
}

var sensitiveRoutes = []string{"updateHubSettings", "updateBackupSettings", "createChannel", "updateChannel", "createEnrollmentToken",
	"downloadBackup", "updateUser", "createInvite", "listMyTokens", "createMyToken", "revokeMyToken", "listAllApiTokens", "revokeAnyApiToken"}

func TestFR_AUTH_11_1_2_3_SensitiveRoutesNeedAnAdminSession(t *testing.T) {
	w := newWorld(t, hubURL)
	admin, _ := w.people(t)
	tokens := []cred{w.tokenFor(t, admin, "write"), w.tokenFor(t, admin, "read")}
	seen := 0
	for _, o := range operations(t) {
		if !slices.Contains(sensitiveRoutes, o.id) {
			continue
		}
		seen++
		for _, token := range tokens {
			before := w.denials(t)
			got := w.stubbed().do(request{method: o.method, url: o.url(), as: token})
			if got.Code != 403 || code(got) != "session_required" || w.denials(t) != before+1 {
				t.Error(o.id, token.name, got.Code, code(got))
			}
		}
		if got := w.stubbed().do(request{method: o.method, url: o.url(), as: admin}); got.Code != 200 {
			t.Error(o.id, "admin session", got.Code, code(got))
		}
	}
	if seen != len(sensitiveRoutes) {
		t.Fatal("routes missing from openapi: ", seen)
	}
}

func TestFR_AUTH_11_4_ViewerSessionCannotDownloadABackup(t *testing.T) {
	w := newWorld(t, hubURL)
	_, viewer := w.people(t)
	got := w.stubbed().do(request{method: "GET", url: "/api/v1/backups/x1/download", as: viewer})
	if got.Code != 403 || code(got) != "forbidden" || w.denials(t) != 1 {
		t.Fatal(got.Code, code(got), w.denials(t))
	}
}

func TestFR_AUTH_11_5_WriteTokenStillRunsChecksAndBackups(t *testing.T) {
	w := newWorld(t, hubURL)
	admin, _ := w.people(t)
	token := w.tokenFor(t, admin, "write")
	for _, path := range []string{"/api/v1/checks", "/api/v1/backups"} {
		if got := w.stubbed().do(request{method: "POST", url: path, as: token}); got.Code != 200 {
			t.Error(path, got.Code, code(got))
		}
	}
}

func TestFR_AUTH_11_6_ContractMarksSensitiveRoutesSessionOnly(t *testing.T) {
	for _, o := range operations(t) {
		if !slices.Contains(sensitiveRoutes, o.id) {
			continue
		}
		apiToken := slices.ContainsFunc(o.security, func(r openapi3.SecurityRequirement) bool { _, ok := r["apiToken"]; return ok })
		if !o.sessionOnly || apiToken {
			t.Error(o.id, o.sessionOnly, apiToken)
		}
	}
}

func TestFR_AUTH_09_3_AuditIsReadOnlyAndForAdmins(t *testing.T) {
	w := newWorld(t, hubURL)
	_, viewer := w.people(t)
	var found []string
	for _, o := range operations(t) {
		if strings.Contains(o.path, "audit") {
			found = append(found, o.method+" "+o.path+" "+o.minRole)
		}
	}
	if !slices.Equal(found, []string{"GET /api/v1/audit-events admin"}) {
		t.Fatal(found)
	}
	for _, c := range []cred{viewer, w.tokenFor(t, viewer, "read")} {
		if got := w.stubbed().do(request{method: "GET", url: "/api/v1/audit-events", as: c}); got.Code != 403 {
			t.Error(c.name, got.Code)
		}
	}
}

type originCase struct {
	header map[string]string
	ok     bool
}

var originCases = map[string]originCase{
	"own origin":                  {map[string]string{"Origin": hubURL}, true},
	"own origin, default port":    {map[string]string{"Origin": "http://HUB.example.test:80"}, true},
	"evil origin":                 {map[string]string{"Origin": "https://evil.example"}, false},
	"other scheme":                {map[string]string{"Origin": "https://hub.example.test"}, false},
	"other port":                  {map[string]string{"Origin": hubURL + ":8080"}, false},
	"null origin":                 {map[string]string{"Origin": "null"}, false},
	"own origin but cross-site":   {map[string]string{"Origin": hubURL, "Sec-Fetch-Site": "cross-site"}, false},
	"evil origin, good referer":   {map[string]string{"Origin": "https://evil.example", "Referer": hubURL + "/"}, false},
	"only fetch metadata, same":   {map[string]string{"Sec-Fetch-Site": "same-origin"}, true},
	"only fetch metadata, none":   {map[string]string{"Sec-Fetch-Site": "none"}, false},
	"only fetch metadata, site":   {map[string]string{"Sec-Fetch-Site": "same-site"}, false},
	"only fetch metadata, cross":  {map[string]string{"Sec-Fetch-Site": "cross-site", "Referer": hubURL + "/"}, false},
	"only referer":                {map[string]string{"Referer": hubURL + "/settings?x=1"}, true},
	"only evil referer":           {map[string]string{"Referer": "https://evil.example/" + hubURL}, false},
	"none of the three":           {map[string]string{}, false},
	"spoofed Host does not count": {map[string]string{"Origin": "http://evil.example", "Host": "evil.example"}, false},
}

func (w *world) checkOrigin(t *testing.T, o operation, c cred, name string, oc originCase) {
	t.Helper()
	got := w.do(request{method: o.method, url: o.url(), as: c, header: oc.header})
	if oc.ok != (got.Code == 200) || (!oc.ok && code(got) != "origin_mismatch") {
		t.Errorf("%s, %s: %d %s", o.id, name, got.Code, code(got))
	}
}

func TestFR_AUTH_06_1_2_4_AC_SEC_03_S1_03_EveryWriteRouteChecksOriginAndToken(t *testing.T) {
	w := newWorld(t, hubURL)
	admin, _ := w.people(t)
	other := w.sessionFor(t, "ada@example.test", "admin")
	token := w.tokenFor(t, admin, "write")
	for _, o := range operations(t) {
		if !o.write() || o.minRole != "public" && o.minRole != "viewer" && o.minRole != "admin" {
			continue
		}
		as := admin
		if o.minRole == "public" {
			as = cred{}
		}
		for name, oc := range originCases {
			w.stubbed().checkOrigin(t, o, as, name, oc)
		}
		if o.minRole == "public" {
			continue
		}
		for name, wrong := range map[string]string{"missing": "", "of another session": other.csrf} {
			c := admin
			c.csrf = wrong
			if got := w.stubbed().do(request{method: o.method, url: o.url(), as: c}); got.Code != 403 || code(got) != "csrf_failed" {
				t.Errorf("%s with a CSRF token %s: %d %s", o.id, name, got.Code, code(got))
			}
		}
		got := w.stubbed().do(request{method: o.method, url: o.url(), as: token, header: map[string]string{"Origin": ""}})
		if c := code(got); c == "csrf_failed" || c == "origin_mismatch" || o.sessionOnly != (got.Code == 403) {
			t.Errorf("%s with a bearer token: %d %s", o.id, got.Code, c)
		}
		mixed := admin
		mixed.bearer = "hwt_TESTTESTTEST"
		if got := w.stubbed().do(request{method: o.method, url: o.url(), as: mixed}); got.Code != 401 {
			t.Errorf("%s: the header must win over the cookie: %d", o.id, got.Code)
		}
	}
}

var createGroup = operation{method: "POST", path: "/api/v1/groups", id: "createGroup"}

func TestFR_AUTH_06_5_S1_04_LoopbackOriginNeedsADirectLoopbackPeer(t *testing.T) {
	direct := newWorld(t, hubURL)
	proxied := newWorld(t, hubURL, "127.0.0.0/8", "::1/128")
	for _, w := range []*world{direct, proxied} {
		admin, _ := w.people(t)
		for _, peer := range []string{"127.0.0.1:5000", "[::1]:5000"} {
			for _, origin := range []string{"http://127.0.0.1:8080", "http://localhost:9999", "http://[::1]:8080", "http://localhost"} {
				got := w.stubbed().do(request{method: "POST", url: createGroup.path, peer: peer, as: admin, header: map[string]string{"Origin": origin}})
				if (w == direct) != (got.Code == 200) {
					t.Error(peer, origin, w == direct, got.Code, code(got))
				}
			}
		}
		for _, c := range [][2]string{{"127.0.0.1:5000", "https://127.0.0.1:8080"}, {"127.0.0.1:5000", "http://127.0.0.2:8080"}, {"203.0.113.9:5000", "http://127.0.0.1:8080"}} {
			got := w.stubbed().do(request{method: "POST", url: createGroup.path, peer: c[0], as: admin, header: map[string]string{"Origin": c[1]}})
			if got.Code != 403 {
				t.Error(c, got.Code)
			}
		}
	}
}

func TestFR_AUTH_06_1_DuringSetupTheOriginIsTheRequestItself(t *testing.T) {
	w := newWorld(t, "", "127.0.0.0/8")
	op := operation{method: "POST", path: "/api/v1/setup/bootstrap", id: "bootstrapHub"}
	for name, oc := range map[string]originCase{
		"request origin":         {map[string]string{"Origin": "http://hub.example.test"}, true},
		"other host":             {map[string]string{"Origin": "http://evil.example"}, false},
		"other scheme":           {map[string]string{"Origin": "https://hub.example.test"}, false},
		"untrusted proto header": {map[string]string{"Origin": "https://hub.example.test", "X-Forwarded-Proto": "https"}, false},
	} {
		w.stubbed().checkOrigin(t, op, cred{}, name, oc)
	}
	got := w.stubbed().do(request{method: "POST", url: op.path, peer: "127.0.0.1:1",
		header: map[string]string{"Origin": "https://hub.example.test", "X-Forwarded-Proto": "https"}})
	if got.Code != 200 {
		t.Fatal("trusted proxy: ", got.Code, code(got))
	}
}

func TestFR_AUTH_06_S1_05_PublicURLChangesApplyWithoutRestart(t *testing.T) {
	w := newWorld(t, hubURL)
	admin, _ := w.people(t)
	s := w.stubbed()
	post := func(origin, cookieName string) int {
		req := httptest.NewRequest("POST", createGroup.path, nil)
		req.AddCookie(&http.Cookie{Name: cookieName, Value: admin.cookie})
		req.Header.Set("X-CSRF-Token", admin.csrf)
		req.Header.Set("Origin", origin)
		rec := httptest.NewRecorder()
		s.handler.ServeHTTP(rec, req)
		return rec.Code
	}
	if got := post(hubURL, "hw_session"); got != 200 {
		t.Fatal(got)
	}
	w.setPublicURL(t, "https://new.example.test")
	for _, c := range []struct {
		origin, cookie string
		status         int
	}{
		{hubURL, "__Host-hw_session", 403},
		{"https://new.example.test", "__Host-hw_session", 200},
		{"https://new.example.test", "hw_session", 401},
	} {
		if got := post(c.origin, c.cookie); got != c.status {
			t.Error(c, got)
		}
	}
}

func TestFR_AUTH_08_S1_11_DenialFloodIsAuditedUpToALimitThenRefused(t *testing.T) {
	w := newWorld(t, hubURL)
	_, viewer := w.people(t)
	s := w.stubbed()
	statuses := map[int]int{}
	for range 150 {
		statuses[s.do(request{method: "POST", url: createGroup.path, as: viewer}).Code]++
	}
	if w.denials(t) != 100 || statuses[403] != 100 || statuses[429] != 50 {
		t.Fatal(w.denials(t), statuses)
	}
	w.clock.Advance(time.Second)
	if got := s.do(request{method: "POST", url: createGroup.path, as: viewer}); got.Code != 403 {
		t.Fatal(got.Code)
	}
}

func TestFR_AUTH_08_S1_11_RefusalsWithoutAKnownCallerAreNotAudited(t *testing.T) {
	w := newWorld(t, hubURL)
	for i := range 20 {
		got := w.do(request{method: "POST", url: "/api/v1/auth/login", peer: fmt.Sprintf("198.51.100.%d:1", i),
			header: map[string]string{"Origin": "https://evil.example"}})
		if got.Code != 403 || code(got) != "origin_mismatch" {
			t.Fatal(got.Code, code(got))
		}
	}
	if rows := w.strings(t, "SELECT action FROM audit_events"); len(rows) != 0 {
		t.Fatal("anyone can fill the database: ", len(rows))
	}
}

func TestFR_AUTH_07_2_ReadTokensOpenOnlyRoutesOfScopeRead(t *testing.T) {
	w := newWorld(t, hubURL)
	admin, _ := w.people(t)
	token := w.tokenFor(t, admin, "read")
	authorize := Authorize(w.auth, w.clock, slog.New(slog.DiscardHandler))
	for scope, open := range map[string]bool{"read": true, "write": false, "none": false, "Write": false, "": false} {
		req := httptest.NewRequest("POST", "/x", nil)
		req.Header.Set("Authorization", "Bearer "+token.bearer)
		_, _, refused := authorize(httptest.NewRecorder(), req, Route{"POST", "/x", "x", "admin", false, scope, "default"})
		if open != (refused == nil) || !open && refused.Code != "scope_insufficient" {
			t.Errorf("scope %q: %+v", scope, refused)
		}
	}
}
