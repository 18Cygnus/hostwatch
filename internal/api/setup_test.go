package api

import (
	"cmp"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/secrets"
)

type setupWorld struct {
	*world
	key  secrets.Key
	code string
}

func newSetupWorld(t *testing.T, suggested string, trusted ...string) *setupWorld {
	t.Helper()
	w := &setupWorld{world: newWorld(t, "", trusted...)}
	var err error
	if w.key, err = secrets.Create(context.Background(), t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if w.code, _, err = w.auth.StartSetup(t.Context()); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(lockedWriter{w.logs, make(chan struct{}, 1)}, nil))
	handlers := AccountHandlers(w.auth, w.clock, log)
	maps.Copy(handlers, SetupHandlers(w.auth, w.clock, log, w.key, suggested))
	w.handler = w.serve(log, handlers)
	return w
}

const (
	statusPath    = "/api/v1/setup/status"
	recoveryPath  = "/api/v1/setup/recovery-key"
	bootstrapPath = "/api/v1/setup/bootstrap"
	wrongCode     = "0000-0000-0000"
)

func codeBody(code string) string { return fmt.Sprintf(`{"setup_code":%q}`, code) }

func (w *setupWorld) recovery(t *testing.T, code, peer string) *httptest.ResponseRecorder {
	t.Helper()
	return w.call(t, recoveryPath, request{method: "POST", body: codeBody(code), peer: peer})
}

func adminFields(code string) map[string]any {
	return map[string]any{"setup_code": code, "recovery_key_saved": true, "email": "ada@example.test", "display_name": "Ada",
		"password": password, "public_url": hubURL, "timezone": "Asia/Jakarta"}
}

func encoded(fields map[string]any) string {
	data, err := json.Marshal(fields)
	if err != nil {
		panic(err)
	}
	return string(data)
}

func (w *setupWorld) bootstrap(t *testing.T, peer string, fields map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	return w.call(t, bootstrapPath, request{method: "POST", body: encoded(fields), peer: peer})
}

func peer(n int) string { return fmt.Sprintf("198.51.%d.%d:1000", n/250, n%250+1) }

func (w *setupWorld) nothingCreated(t *testing.T) {
	t.Helper()
	got := w.strings(t, `SELECT (SELECT count(*) FROM users) || (SELECT count(*) FROM sessions) ||
		(SELECT count(*) FROM audit_events WHERE action = 'setup.completed') || (public_url IS NULL) || (setup_completed_at IS NULL) FROM hub_settings`)
	if got[0] != "00011" {
		t.Fatal("setup left something behind: ", got)
	}
}

func TestFR_SETUP_02_4_AC_SEC_07_WritesWithoutTheCodeAre401(t *testing.T) {
	w := newSetupWorld(t, "")
	noCode := adminFields("")
	delete(noCode, "setup_code")
	for i, r := range []*httptest.ResponseRecorder{
		w.recovery(t, "", peer(1)),
		w.call(t, recoveryPath, request{method: "POST", body: "{}", peer: peer(2)}),
		w.recovery(t, wrongCode, peer(3)),
		w.bootstrap(t, peer(4), adminFields(wrongCode)),
		w.bootstrap(t, peer(5), noCode),
		w.bootstrap(t, peer(6), map[string]any{}),
	} {
		if r.Code != 401 || code(r) != "invalid_setup_code" {
			t.Error(i, r.Code, r.Body)
		}
	}
	w.nothingCreated(t)
}

func TestFR_SETUP_02_3_S2_02_FiveWrongCodesLockOneAddressForFifteenMinutes(t *testing.T) {
	w := newSetupWorld(t, "")
	const attacker, owner = "198.51.100.7:1", "198.51.100.8:1"
	for range 5 {
		if r := w.recovery(t, wrongCode, attacker); r.Code != 401 {
			t.Fatal(r.Code, r.Body)
		}
	}
	locked := w.recovery(t, w.code, attacker)
	if locked.Code != 429 || code(locked) != "rate_limited" || locked.Header().Get("Retry-After") != "900" {
		t.Fatal(locked.Code, locked.Header(), locked.Body)
	}
	if r := w.bootstrap(t, attacker, adminFields(w.code)); r.Code != 429 {
		t.Fatal("bootstrap is not locked: ", r.Code, r.Body)
	}
	if r := w.recovery(t, w.code, owner); r.Code != 200 {
		t.Fatal("another address is locked too: ", r.Code, r.Body)
	}
	w.clock.Advance(15*time.Minute - time.Second)
	if r := w.recovery(t, w.code, attacker); r.Code != 429 {
		t.Fatal(r.Code)
	}
	w.clock.Advance(time.Second)
	if r := w.recovery(t, w.code, attacker); r.Code != 200 {
		t.Fatal(r.Code, r.Body)
	}
}

func TestFR_SETUP_02_3_AC_SEC_07_S2_02_TenWrongCodesFromAnywhereCancelTheCode(t *testing.T) {
	w := newSetupWorld(t, "")
	for i := range 9 {
		w.recovery(t, wrongCode, peer(i))
	}
	if r := w.recovery(t, w.code, peer(100)); r.Code != 200 {
		t.Fatal("nine wrong codes cancelled it: ", r.Code, r.Body)
	}
	w.recovery(t, wrongCode, peer(9))
	for i := range 3 {
		if r := w.recovery(t, w.code, peer(101+i)); r.Code != 401 || code(r) != "invalid_setup_code" {
			t.Fatal("the cancelled code still works: ", r.Code, r.Body)
		}
	}
	if r := w.bootstrap(t, peer(200), adminFields(w.code)); r.Code != 401 {
		t.Fatal(r.Code, r.Body)
	}
	got := w.strings(t, "SELECT actor_label || ' ' || outcome || ' ' || meta_json FROM audit_events WHERE action = 'setup.code_rotated'")
	if len(got) != 1 || got[0] != "system ok {}" {
		t.Fatal(got)
	}
	w.nothingCreated(t)
}

func TestFR_SETUP_02_2_S2_03_CodeFormatExpiryAndReplacement(t *testing.T) {
	w := newSetupWorld(t, "")
	if !regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{4}-[0-9A-HJKMNP-TV-Z]{4}-[0-9A-HJKMNP-TV-Z]{4}$`).MatchString(w.code) {
		t.Fatal(w.code)
	}
	for i, typed := range []string{w.code, strings.ToLower(w.code), strings.ReplaceAll(w.code, "-", ""), " " + strings.ReplaceAll(w.code, "-", " ") + "\n"} {
		if r := w.recovery(t, typed, peer(i)); r.Code != 200 {
			t.Errorf("%q: %d %s", typed, r.Code, r.Body)
		}
	}
	next, _, err := w.auth.StartSetup(t.Context())
	if err != nil || next == w.code {
		t.Fatal(next, err)
	}
	if r := w.recovery(t, w.code, peer(20)); r.Code != 401 {
		t.Fatal("the code of the earlier start still works: ", r.Code)
	}
	w.clock.Advance(time.Hour - time.Second)
	if r := w.recovery(t, next, peer(21)); r.Code != 200 {
		t.Fatal(r.Code, r.Body)
	}
	w.clock.Advance(time.Second)
	if r := w.recovery(t, next, peer(22)); r.Code != 401 {
		t.Fatal("an expired code works: ", r.Code)
	}
}

func TestFR_SETUP_03_5_FR_SETUP_04_1_S2_07_BootstrapSignsTheAdminInAndClosesSetup(t *testing.T) {
	w := newSetupWorld(t, "")
	fields := adminFields(w.code)
	fields["email"], fields["public_url"] = " Ada@Example.TEST ", "HTTP://Hub.Example.TEST/"
	rec := w.bootstrap(t, "", fields)
	out := into[loginReply](t, rec, 201)
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != "hw_session" || rec.Header().Get("Cache-Control") != "no-store" ||
		out.User["role"] != "admin" || out.User["created_via"] != "bootstrap" || out.User["email"] != "ada@example.test" {
		t.Fatal(cookies, rec.Header(), rec.Body)
	}
	admin := cred{cookie: cookies[0].Value, csrf: out.CSRFToken}
	if r := w.call(t, "/api/v1/me", request{method: "GET", as: admin}); r.Code != 200 {
		t.Fatal(r.Code, r.Body)
	}
	stored := w.strings(t, `SELECT public_url || ' ' || timezone || ' ' || (setup_completed_at IS NOT NULL) || (setup_code_hash IS NULL) ||
		(setup_code_expires_at IS NULL) || setup_failed_attempts FROM hub_settings`)
	audit := w.strings(t, `SELECT action || ' ' || actor_label || ' ' || target_type FROM audit_events`)
	if stored[0] != "http://hub.example.test Asia/Jakarta 1110" || len(audit) != 1 || audit[0] != "setup.completed ada@example.test user" {
		t.Fatal(stored, audit)
	}
	for i, r := range []request{
		{method: "POST", url: recoveryPath, body: codeBody(w.code)},
		{method: "POST", url: bootstrapPath, body: encoded(adminFields(w.code))},
		{method: "POST", url: recoveryPath, body: "not json"},
		{method: "POST", url: bootstrapPath, body: `{"unknown":1}`},
		{method: "POST", url: bootstrapPath},
	} {
		r.peer = peer(i)
		if got := w.call(t, r.url, r); got.Code != 404 || code(got) != "setup_completed" {
			t.Error(i, got.Code, got.Body)
		}
	}
	status := w.call(t, statusPath, request{method: "GET", peer: peer(50)})
	got := into[map[string]any](t, status, 200)
	if len(got) != 2 || got["needs_setup"] != false || got["version"] == nil {
		t.Fatal(status.Body)
	}
	if _, _, err := w.auth.StartSetup(t.Context()); err == nil {
		t.Fatal("a new start issued a code for a hub with a user")
	}
}

func TestFR_SETUP_04_3_AUserFromElsewhereClosesSetup(t *testing.T) {
	w := newSetupWorld(t, "")
	w.addUser(t, "eve@example.test", "admin")
	if r := w.recovery(t, w.code, ""); r.Code != 404 || code(r) != "setup_completed" {
		t.Fatal(r.Code, r.Body)
	}
	if r := w.bootstrap(t, "", adminFields(w.code)); r.Code != 404 {
		t.Fatal(r.Code, r.Body)
	}
	status := w.call(t, statusPath, request{method: "GET"})
	if got := into[map[string]any](t, status, 200); got["needs_setup"] != false {
		t.Fatal(status.Body)
	}
}

func TestFR_SETUP_03_4_InvalidAdminFieldsCreateNoUser(t *testing.T) {
	w := newSetupWorld(t, "")
	cases := []struct {
		field string
		value any
	}{
		{"recovery_key_saved", false},
		{"email", "not-an-address"},
		{"email", "Ada <ada@example.test>"},
		{"email", "a@" + strings.Repeat("b", 260)},
		{"display_name", ""},
		{"display_name", strings.Repeat("é", 101)},
		{"password", "eleven char"},
		{"password", strings.Repeat("x", 129)},
		{"public_url", "hub.example.test"},
		{"public_url", "ftp://hub.example.test"},
		{"public_url", "https://user:pw@hub.example.test"},
		{"public_url", "https://hub.example.test/path"},
		{"public_url", "https://hub.example.test?x=1"},
		{"public_url", "https://hub.example.test#x"},
		{"public_url", "https://:8443"},
		{"public_url", "https://münchen.example"},
		{"public_url", "https://hub$(id).test"},
		{"public_url", "https://hub.test:65536"},
		{"timezone", "Mars/Olympus"},
		{"timezone", "Local"},
		{"timezone", "localtime"},
		{"timezone", "posixrules"},
		{"timezone", "Factory"},
		{"timezone", "right/UTC"},
		{"timezone", ""},
	}
	for i, c := range cases {
		fields := adminFields(w.code)
		fields[c.field] = c.value
		rec := w.bootstrap(t, peer(i), fields)
		got := into[struct {
			Code   string `json:"code"`
			Errors []struct {
				Field string `json:"field"`
			} `json:"errors"`
		}](t, rec, 422)
		if got.Code != "validation_failed" || len(got.Errors) != 1 || got.Errors[0].Field != c.field {
			t.Error(c.field, c.value, rec.Body)
		}
		w.nothingCreated(t)
	}
	if r := w.bootstrap(t, "", adminFields(w.code)); r.Code != 201 {
		t.Fatal("the code was spent by a refused form: ", r.Code, r.Body)
	}
}

func TestFR_SETUP_03_6_7_AC_SEC_18_S2_05_RecoveryKeyOnlyOverProvenHTTPS(t *testing.T) {
	w := newSetupWorld(t, "", "10.0.0.0/8", "127.0.0.2/32")
	refused := 0
	for i, c := range []struct {
		name, peer, host, origin, proto string
		tls, shown                      bool
	}{
		{name: "public plain HTTP", peer: "203.0.113.9:1"},
		{name: "LAN plain HTTP", peer: "192.168.1.5:1"},
		{name: "LAN peer that claims a loopback host", peer: "192.168.1.6:1", host: "localhost:8080"},
		{name: "forged X-Forwarded-Proto", peer: "203.0.113.10:1", proto: "https"},
		{name: "trusted proxy over HTTPS", peer: "10.0.0.1:1", proto: "https", shown: true},
		{name: "trusted proxy over HTTP", peer: "10.0.0.2:1", proto: "http"},
		{name: "trusted proxy that says nothing", peer: "10.0.0.3:1"},
		{name: "direct TLS", peer: "203.0.113.11:1", tls: true, shown: true},
		{name: "IPv4 loopback", peer: "127.0.0.1:1", host: "127.0.0.1:8080"},
		{name: "SSH tunnel by name", peer: "127.0.0.1:2", host: "LocalHost:8080"},
		{name: "IPv6 loopback", peer: "[::1]:1", host: "[::1]:8080"},
		{name: "loopback Origin on a relay that keeps a name", peer: "127.0.0.4:1", host: "hub.example.net", origin: "http://localhost:8080"},
		{name: "forged X-Forwarded-Proto from loopback", peer: "127.0.0.3:1", host: "localhost:8080", proto: "https"},
		{name: "listed proxy on loopback over HTTP", peer: "127.0.0.2:1", host: "localhost:8080"},
		{name: "listed proxy on loopback over HTTPS", peer: "127.0.0.2:2", proto: "https", shown: true},
	} {
		req := httptest.NewRequest("POST", recoveryPath, strings.NewReader(codeBody(w.code)))
		req.RemoteAddr, req.Host = c.peer, cmp.Or(c.host, "hub.example.test")
		req.Header.Set("Content-Type", "application/json")
		wantKey, wantDelivery, scheme := any(nil), "cli", "http"
		if c.shown {
			wantKey, wantDelivery, scheme = w.key.Recovery(), "shown", "https"
		} else {
			refused++
		}
		if c.tls {
			req.TLS = &tls.ConnectionState{}
		}
		req.Header.Set("Origin", cmp.Or(c.origin, scheme+"://"+req.Host))
		if c.proto != "" {
			req.Header.Set("X-Forwarded-Proto", c.proto)
		}
		rec := httptest.NewRecorder()
		w.clock.Advance(time.Minute)
		w.handler.ServeHTTP(rec, req)
		got := into[map[string]any](t, rec, 200)
		if got["recovery_key"] != wantKey || got["delivery"] != wantDelivery || got["key_id"] != w.key.ID() || len(got) != 3 {
			t.Error(i, c.name, rec.Body)
		}
		if !c.shown && strings.Contains(rec.Body.String(), w.key.Recovery()[:9]) {
			t.Error(c.name, "bytes of the key are in the body")
		}
		if n := strings.Count(w.logs.String(), "run hw master-key show on the hub machine, or docker exec <container> /hw master-key show"); n != refused {
			t.Error(i, c.name, "lines that name the command:", n, "want", refused)
		}
	}
	if strings.Contains(w.logs.String(), w.key.Recovery()[:9]) {
		t.Fatal("the recovery key is in the log")
	}
}

func TestFR_SETUP_03_9_S2_06_SuggestedPublicURLComesFromTheRequestOrigin(t *testing.T) {
	status := func(w *setupWorld, peer string, header map[string]string) map[string]any {
		return into[map[string]any](t, w.call(t, statusPath, request{method: "GET", peer: peer, header: header}), 200)
	}
	w := newSetupWorld(t, "", "10.0.0.0/8")
	forged := map[string]string{"Host": "192.168.1.5:8080", "X-Forwarded-Proto": "https", "X-Forwarded-Host": "evil.example", "Origin": "https://evil.example"}
	if got := status(w, "203.0.113.9:1", forged); got["suggested_public_url"] != "http://192.168.1.5:8080" || got["https"] != false || got["needs_setup"] != true {
		t.Fatal(got)
	}
	proxied := map[string]string{"Host": "hub.example.test", "X-Forwarded-Proto": "https", "X-Forwarded-Host": "evil.example"}
	if got := status(w, "10.0.0.1:1", proxied); got["suggested_public_url"] != "https://hub.example.test" || got["https"] != true {
		t.Fatal(got)
	}
	configured := newSetupWorld(t, "https://configured.example.test")
	if got := status(configured, "", nil); got["suggested_public_url"] != "https://configured.example.test" || got["https"] != false {
		t.Fatal(got)
	}

	mismatch := w.call(t, bootstrapPath, request{method: "POST", body: encoded(adminFields(w.code)),
		header: map[string]string{"Origin": "https://evil.example"}})
	if mismatch.Code != 403 || code(mismatch) != "origin_mismatch" {
		t.Fatal(mismatch.Code, mismatch.Body)
	}
	w.nothingCreated(t)

	fields := adminFields(w.code)
	fields["public_url"] = status(w, "10.0.0.1:1", proxied)["suggested_public_url"]
	over := map[string]string{"X-Forwarded-Proto": "https", "Origin": "https://hub.example.test"}
	rec := w.call(t, bootstrapPath, request{method: "POST", body: encoded(fields), peer: "10.0.0.1:1", header: over})
	out := into[loginReply](t, rec, 201)
	cookie := rec.Result().Cookies()[0]
	if cookie.Name != "__Host-hw_session" || !cookie.Secure {
		t.Fatal(cookie)
	}
	over["Cookie"], over["X-CSRF-Token"] = cookie.Name+"="+cookie.Value, out.CSRFToken
	write := w.call(t, "/api/v1/me/tokens", request{method: "POST", body: `{"name":"ci","scope":"read"}`, peer: "10.0.0.1:1", header: over})
	if write.Code != 201 {
		t.Fatal("the first write after setup: ", write.Code, write.Body)
	}
}

func TestFR_SETUP_07_PlainHTTPOnAPublicAddressWarns(t *testing.T) {
	for url, want := range map[string]bool{
		"http://hub.contoh.net":   true,
		"http://203.0.113.9:8080": true,
		"http://192.168.1.5:8080": false,
		"http://10.1.2.3":         false,
		"http://127.0.0.1:8080":   false,
		"http://localhost:8080":   false,
		"http://[::1]:8080":       false,
		"http://[fd00::1]":        false,
		"http://100.64.0.1:8080":  false,
		"http://100.127.255.254":  false,
		"http://100.63.255.255":   true,
		"http://100.128.0.1":      true,
		"https://hub.contoh.net":  false,
		"https://203.0.113.9":     false,
		"":                        false,
	} {
		if got := InsecurePublicURL(url); got != want {
			t.Errorf("%q: got %t", url, got)
		}
	}
	for url, want := range map[string]bool{"http://hub.example.test": true, "https://hub.example.test": false} {
		w := newSetupWorld(t, "")
		fields := adminFields(w.code)
		fields["public_url"] = url
		into[loginReply](t, w.bootstrap(t, "", fields), 201)
		if got := strings.Contains(w.logs.String(), "public_url is plain HTTP"); got != want {
			t.Error(url, w.logs.String())
		}
	}
}

func TestFR_SETUP_04_4_AC_SEC_07_S2_01_ConcurrentBootstrapMakesOneAdmin(t *testing.T) {
	w := newSetupWorld(t, "")
	var wait sync.WaitGroup
	replies := make([]*httptest.ResponseRecorder, 50)
	for i := range replies {
		wait.Go(func() {
			fields := adminFields(w.code)
			fields["email"] = fmt.Sprintf("admin%d@example.test", i)
			replies[i] = w.do(request{method: "POST", url: bootstrapPath, body: encoded(fields), peer: peer(i)})
		})
	}
	wait.Wait()
	counts := map[string]int{}
	for _, r := range replies {
		counts[fmt.Sprint(r.Code, " ", code(r))]++
	}
	if counts["201 "] != 1 || counts["404 setup_completed"] != 49 {
		t.Fatal(counts)
	}
	got := w.strings(t, `SELECT (SELECT count(*) FROM users) || ' ' || (SELECT count(*) FROM sessions) || ' ' ||
		(SELECT count(*) FROM audit_events WHERE action = 'setup.completed') || ' ' ||
		(SELECT count(*) FROM sessions s WHERE NOT EXISTS (SELECT 1 FROM users u WHERE u.id = s.user_id))`)
	if got[0] != "1 1 1 0" {
		t.Fatal(got)
	}
}

func TestFR_SETUP_03_2_R4_TheRightCodeNeverCountsAgainstItsAddress(t *testing.T) {
	w := newSetupWorld(t, "")
	for i := range 9 {
		if r := w.recovery(t, w.code, ""); r.Code != 200 {
			t.Fatal(i, r.Code, r.Body)
		}
	}
}

func TestFR_ALERT_06_ARY90_WakeRulesOfANewHubRemindEveryThirtyMinutes(t *testing.T) {
	w := newSetupWorld(t, "")
	const rules = "SELECT urgency || ' ' || remind_every_seconds FROM alert_rules GROUP BY urgency, remind_every_seconds ORDER BY 1"
	if got := strings.Join(w.strings(t, rules), ", "); got != "log 14400, today 14400, wake 14400" {
		t.Fatal(got)
	}
	if r := w.bootstrap(t, "", adminFields(w.code)); r.Code != 201 {
		t.Fatal(r.Code, r.Body)
	}
	if got := strings.Join(w.strings(t, rules), ", "); got != "log 14400, today 14400, wake 1800" {
		t.Fatal(got)
	}
	w.exec(t, "UPDATE alert_rules SET remind_every_seconds = 14400 WHERE urgency = 'wake'")
	if r := w.bootstrap(t, "", adminFields(w.code)); r.Code != 404 {
		t.Fatal(r.Code, r.Body)
	}
	if got := strings.Join(w.strings(t, rules), ", "); got != "log 14400, today 14400, wake 14400" {
		t.Fatal("a hub that was set up keeps its intervals:", got)
	}
}
