package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/auth"
)

const newPw = "a brand new passphrase"

func (w *world) userID(t *testing.T, email string) string {
	t.Helper()
	return w.strings(t, "SELECT id FROM users WHERE email = '"+email+"'")[0]
}

type invited struct {
	Invite struct {
		ID        string    `json:"id"`
		Status    string    `json:"status"`
		Role      string    `json:"role"`
		ExpiresAt time.Time `json:"expires_at"`
	} `json:"invite"`
	Secret string `json:"secret"`
	URL    string `json:"url"`
}

func (w *world) invite(t *testing.T, as cred, body string) invited {
	t.Helper()
	return into[invited](t, w.call(t, "/api/v1/invites", request{method: "POST", as: as, body: body}), 201)
}

func (w *world) preview(t *testing.T, token string) *httptest.ResponseRecorder {
	t.Helper()
	return w.call(t, "/api/v1/invites/preview", request{method: "POST", body: fmt.Sprintf(`{"token":%q}`, token)})
}

func jsonOf(fields ...string) string {
	object := map[string]string{}
	for i := 0; i < len(fields); i += 2 {
		object[fields[i]] = fields[i+1]
	}
	data, _ := json.Marshal(object)
	return string(data)
}

func acceptance(token, email string) string {
	return jsonOf("token", token, "email", email, "display_name", "Grace", "password", newPw)
}

func (w *world) accept(t *testing.T, body string) *httptest.ResponseRecorder {
	t.Helper()
	return w.call(t, "/api/v1/invites/accept", request{method: "POST", body: body})
}

type patched struct {
	Role        string     `json:"role"`
	DisabledAt  *time.Time `json:"disabled_at"`
	Invites     int        `json:"revoked_invites"`
	APITokens   int        `json:"revoked_api_tokens"`
	Enrollments int        `json:"revoked_enrollment_tokens"`
}

func (w *world) patchUser(t *testing.T, as cred, id, body string) *httptest.ResponseRecorder {
	t.Helper()
	return w.call(t, "/api/v1/users/{user_id}", request{method: "PATCH", url: "/api/v1/users/" + id, as: as, body: body})
}

func (w *world) me(t *testing.T, as cred) *httptest.ResponseRecorder {
	t.Helper()
	return w.call(t, "/api/v1/me", request{method: "GET", as: as})
}

func refusedWith(t *testing.T, rec *httptest.ResponseRecorder, status int, problem string) {
	t.Helper()
	if rec.Code != status || code(rec) != problem {
		t.Errorf("got %d %s, want %d %s", rec.Code, rec.Body, status, problem)
	}
}

func TestFR_USER_01_1_2_TheLinkIsShownOnceAndAnUnusedInviteCanBeRevoked(t *testing.T) {
	w := newWorld(t, hubURL)
	admin, _ := w.people(t)
	made := w.invite(t, admin, `{"role":"viewer"}`)
	if made.URL != hubURL+"/invite#token="+made.Secret || !strings.HasPrefix(made.Secret, "hwi_") || len(made.Secret) != 47 {
		t.Fatal(made)
	}
	if made.Invite.Status != "pending" || made.Invite.ExpiresAt.Sub(w.clock.Now()) != 7*24*time.Hour {
		t.Fatal(made.Invite)
	}
	list := w.call(t, "/api/v1/invites", request{method: "GET", as: admin})
	if list.Code != 200 || strings.Contains(list.Body.String(), made.Secret) || !strings.Contains(list.Body.String(), made.Invite.ID) {
		t.Fatal(list.Code, list.Body)
	}
	if dump := w.dump(t); strings.Contains(dump, made.Secret) {
		t.Fatal("the secret is stored")
	}
	revoke := func(id string) *httptest.ResponseRecorder {
		return w.call(t, "/api/v1/invites/{invite_id}", request{method: "DELETE", url: "/api/v1/invites/" + id, as: admin})
	}
	for range 2 {
		if got := revoke(made.Invite.ID); got.Code != 204 {
			t.Fatal(got.Code, got.Body)
		}
	}
	refusedWith(t, w.preview(t, made.Secret), 410, "invite_gone")
	refusedWith(t, w.accept(t, acceptance(made.Secret, "grace@example.test")), 410, "invite_gone")
	used := w.invite(t, admin, `{"role":"viewer"}`)
	into[loginReply](t, w.accept(t, acceptance(used.Secret, "grace@example.test")), 201)
	refusedWith(t, revoke(used.Invite.ID), 409, "invite_already_used")
	refusedWith(t, revoke("inv_00000000000000000000000000"), 404, "not_found")
	if n := len(w.strings(t, "SELECT id FROM audit_events WHERE action = 'invite.revoke'")); n != 1 {
		t.Error("revocations audited: ", n)
	}
}

func TestFR_USER_01_InviteFieldsDefaultsAndRefusals(t *testing.T) {
	w := newWorld(t, hubURL)
	admin, _ := w.people(t)
	w.exec(t, "UPDATE hub_settings SET invite_ttl_hours = 2")
	if got := w.invite(t, admin, `{"role":"admin","email":null}`); got.Invite.ExpiresAt.Sub(w.clock.Now()) != 2*time.Hour {
		t.Error("the hub setting is the default: ", got.Invite.ExpiresAt)
	}
	for _, hours := range []int{1, 8760} {
		got := w.invite(t, admin, fmt.Sprintf(`{"role":"admin","ttl_hours":%d}`, hours))
		if got.Invite.ExpiresAt.Sub(w.clock.Now()) != time.Duration(hours)*time.Hour {
			t.Error(hours, got.Invite.ExpiresAt)
		}
	}
	w.clock.Advance(time.Hour)
	for body, status := range map[string]int{
		`{"role":"owner"}`: 422, `{}`: 422, `{"role":null}`: 422, `{"role":"viewer","ttl_hours":0}`: 422,
		`{"role":"viewer","ttl_hours":8761}`: 422, `{"role":"viewer","ttl_hours":null}`: 400, `{"role":"viewer","email":"no"}`: 422,
		`{"role":"viewer","email":""}`: 422, `{"role":"viewer","email":"A <a@example.test>"}`: 422, `{"role":"viewer","extra":1}`: 400, `null`: 400,
	} {
		w.clock.Advance(time.Hour)
		if got := w.call(t, "/api/v1/invites", request{method: "POST", as: admin, body: body}); got.Code != status {
			t.Error(body, got.Code, got.Body)
		}
	}
	w.clock.Advance(time.Hour)
	w.setPublicURL(t, "")
	before := len(w.strings(t, "SELECT id FROM invites"))
	refusedWith(t, w.call(t, "/api/v1/invites", request{method: "POST", as: admin, body: `{"role":"viewer"}`}), 422, "invalid_config")
	if len(w.strings(t, "SELECT id FROM invites")) != before {
		t.Error("an invite without a link was stored")
	}
}

func TestFR_USER_02_1_2_AnInviteMakesOneAccountWithItsRole(t *testing.T) {
	w := newWorld(t, hubURL)
	admin, _ := w.people(t)
	made := w.invite(t, admin, `{"role":"viewer"}`)
	shown := into[map[string]any](t, w.preview(t, made.Secret), 200)
	if shown["role"] != "viewer" || shown["email"] != nil {
		t.Fatal(shown)
	}
	rec := w.accept(t, acceptance(made.Secret, " Grace@Example.TEST "))
	reply := into[loginReply](t, rec, 201)
	cookie := rec.Result().Cookies()[0]
	if reply.User["role"] != "viewer" || reply.User["email"] != "grace@example.test" || reply.User["created_via"] != "invite" || cookie.Name != "hw_session" {
		t.Fatal(reply.User, cookie)
	}
	if got := w.me(t, cred{cookie: cookie.Value}); got.Code != 200 {
		t.Fatal(got.Code, got.Body)
	}
	w.logIn(t, "grace@example.test", newPw)
	refusedWith(t, w.accept(t, acceptance(made.Secret, "second@example.test")), 410, "invite_gone")
	refusedWith(t, w.preview(t, made.Secret), 410, "invite_gone")
	if got := w.strings(t, "SELECT created_by FROM users WHERE email = 'grace@example.test'"); got[0] != w.userID(t, "ada@example.test") {
		t.Error("created_by: ", got)
	}
	if got := w.strings(t, `SELECT actor_label FROM audit_events WHERE action = 'invite.accept' AND target_id = '`+made.Invite.ID+`'`); !slices.Equal(got, []string{"grace@example.test"}) {
		t.Error("audit: ", got)
	}
	used := into[struct {
		Items []struct {
			Status string  `json:"status"`
			UsedBy userRef `json:"used_by"`
		} `json:"items"`
	}](t, w.call(t, "/api/v1/invites", request{method: "GET", url: "/api/v1/invites?status=used", as: admin}), 200)
	if len(used.Items) != 1 || used.Items[0].UsedBy.DisplayName != "Grace" {
		t.Error(used)
	}
}

func TestFR_USER_02_AC_API_29_EveryDeadInviteLooksTheSameAndExpiresOnTheSecond(t *testing.T) {
	w := newWorld(t, hubURL)
	admin, _ := w.people(t)
	used := w.invite(t, admin, `{"role":"viewer"}`)
	into[loginReply](t, w.accept(t, acceptance(used.Secret, "grace@example.test")), 201)
	revoked := w.invite(t, admin, `{"role":"viewer"}`)
	w.exec(t, "UPDATE invites SET revoked_at = 1 WHERE id = ?", revoked.Invite.ID)
	expired := w.invite(t, admin, `{"role":"viewer","ttl_hours":1}`)
	w.clock.Advance(time.Hour - time.Second)
	if got := w.preview(t, expired.Secret); got.Code != 200 {
		t.Fatal("one second early: ", got.Code, got.Body)
	}
	w.clock.Advance(time.Second)
	var bodies []string
	for i, token := range []string{used.Secret, revoked.Secret, expired.Secret, "hwi_TESTTESTTEST", "", "hwt_TESTTESTTEST", "\x00"} {
		for _, rec := range []*httptest.ResponseRecorder{
			w.do(request{method: "POST", url: "/api/v1/invites/preview", peer: fmt.Sprintf("198.51.100.%d:1", i), body: jsonOf("token", token)}),
			w.do(request{method: "POST", url: "/api/v1/invites/accept", peer: fmt.Sprintf("198.51.100.%d:1", i), body: acceptance(token, "ada@example.test")}),
		} {
			body := rec.Body.String()
			if rec.Code != 410 || code(rec) != "invite_gone" {
				t.Fatal(token, rec.Code, body)
			}
			at := strings.Index(body, `,"request_id"`)
			if at < 0 {
				t.Fatal(body)
			}
			bodies = append(bodies, body[:at])
		}
	}
	if unique := slices.Compact(slices.Sorted(slices.Values(bodies))); len(unique) != 1 {
		t.Error("dead invites differ: ", unique)
	}
}

func TestFR_USER_02_3_AnEmailWithAnAccountLeavesTheInviteUnused(t *testing.T) {
	w := newWorld(t, hubURL)
	admin, _ := w.people(t)
	made := w.invite(t, admin, `{"role":"admin"}`)
	rec := w.accept(t, acceptance(made.Secret, "EVE@example.test"))
	refusedWith(t, rec, 409, "email_taken")
	if strings.Contains(rec.Body.String(), "eve@") || len(rec.Result().Cookies()) != 0 {
		t.Error(rec.Body)
	}
	if got := w.strings(t, "SELECT role FROM users WHERE email = 'eve@example.test'"); got[0] != "viewer" {
		t.Error("the account changed: ", got)
	}
	into[loginReply](t, w.accept(t, acceptance(made.Secret, "grace@example.test")), 201)
}

func TestFR_USER_02_ALabelledInviteMakesThatAccountOnly(t *testing.T) {
	w := newWorld(t, hubURL)
	admin, _ := w.people(t)
	made := w.invite(t, admin, `{"role":"viewer","email":"Grace@Example.test"}`)
	if got := into[map[string]any](t, w.preview(t, made.Secret), 200); got["email"] != "grace@example.test" {
		t.Fatal(got)
	}
	refusedWith(t, w.accept(t, acceptance(made.Secret, "mallory@example.test")), 422, "validation_failed")
	refusedWith(t, w.accept(t, acceptance(made.Secret, "")), 422, "validation_failed")
	reply := into[loginReply](t, w.accept(t, fmt.Sprintf(`{"token":%q,"display_name":"Grace","password":%q}`, made.Secret, newPw)), 201)
	if reply.User["email"] != "grace@example.test" {
		t.Error(reply.User)
	}
	same := w.invite(t, admin, `{"role":"viewer","email":"lin@example.test"}`)
	into[loginReply](t, w.accept(t, acceptance(same.Secret, "LIN@example.test")), 201)
	open := w.invite(t, admin, `{"role":"viewer"}`)
	refusedWith(t, w.accept(t, fmt.Sprintf(`{"token":%q,"display_name":"Grace","password":%q}`, open.Secret, newPw)), 422, "validation_failed")
}

func TestFR_USER_02_FR_AUTH_05_2_AcceptFieldsAreChecked(t *testing.T) {
	w := newWorld(t, hubURL)
	admin, _ := w.people(t)
	made := w.invite(t, admin, `{"role":"viewer"}`)
	for i, c := range []struct{ name, pw, field string }{
		{"Grace", strings.Repeat("x", 11), "password"}, {"Grace", strings.Repeat("x", 129), "password"},
		{"", newPw, "display_name"}, {strings.Repeat("é", 101), newPw, "display_name"}, {"\x00", newPw, "display_name"}, {"a\x00", newPw, "display_name"},
	} {
		rec := w.do(request{method: "POST", url: "/api/v1/invites/accept", peer: fmt.Sprintf("198.51.100.%d:1", i),
			body: jsonOf("token", made.Secret, "email", "grace@example.test", "display_name", c.name, "password", c.pw)})
		if rec.Code != 422 || !strings.Contains(rec.Body.String(), `"field":"`+c.field+`"`) {
			t.Error(c.name, len(c.pw), rec.Code, rec.Body)
		}
	}
	into[loginReply](t, w.accept(t, jsonOf("token", made.Secret, "email", "grace@example.test",
		"display_name", strings.Repeat("é", 100), "password", strings.Repeat("x", 12))), 201)
}

func TestFR_USER_02_4_GuessingIsLimitedPerAddress(t *testing.T) {
	w := newWorld(t, hubURL)
	statuses := map[int]int{}
	for i := range 20 {
		path := []string{"/api/v1/invites/preview", "/api/v1/invites/accept"}[i%2]
		body := []string{`{"token":"hwi_TESTTESTTEST"}`, acceptance("hwi_TESTTESTTEST", "a@example.test")}[i%2]
		statuses[w.do(request{method: "POST", url: path, body: body}).Code]++
	}
	if statuses[410] != 10 || statuses[429] != 10 {
		t.Fatal(statuses)
	}
	if got := w.do(request{method: "POST", url: "/api/v1/invites/preview", peer: "198.51.100.1:1", body: `{"token":"x"}`}); got.Code != 410 {
		t.Error("another address: ", got.Code)
	}
	if rows := w.strings(t, "SELECT action FROM audit_events"); len(rows) != 0 {
		t.Error("guessing writes rows: ", len(rows))
	}
}

func TestFR_USER_02_S3_5_AnUnknownTokenCostsNoPasswordHash(t *testing.T) {
	w := newWorld(t, hubURL)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	refusedWith(t, w.accept(t, acceptance("hwi_TESTTESTTEST", "a@example.test")), 410, "invite_gone")
	runtime.ReadMemStats(&after)
	if used := after.TotalAlloc - before.TotalAlloc; used > 10<<20 {
		t.Errorf("%d MiB for a token nobody was given", used>>20)
	}
}

func TestFR_USER_02_2_AC_A3_TwoAcceptsAtOnceMakeOneAccount(t *testing.T) {
	w := newWorld(t, hubURL)
	admin, _ := w.people(t)
	for round := range 8 {
		made := w.invite(t, admin, `{"role":"viewer"}`)
		w.clock.Advance(time.Hour)
		codes := together(2, func(i int) int {
			return w.do(request{method: "POST", url: "/api/v1/invites/accept",
				body: acceptance(made.Secret, fmt.Sprintf("p%d-%d@example.test", round, i))}).Code
		})
		if slices.Sort(codes); !slices.Equal(codes, []int{201, 410}) {
			t.Fatal(codes)
		}
	}
	if n := len(w.strings(t, "SELECT id FROM users WHERE created_via = 'invite'")); n != 8 {
		t.Fatal(n)
	}
}

func together(n int, do func(int) int) []int {
	out, start := make([]int, n), make(chan struct{})
	var done sync.WaitGroup
	for i := range n {
		done.Go(func() {
			<-start
			out[i] = do(i)
		})
	}
	close(start)
	done.Wait()
	return out
}

func TestFR_USER_03_ListShowsRoleStatusAndLastLoginWithoutHashes(t *testing.T) {
	w := newWorld(t, hubURL)
	admin, _ := w.people(t)
	rec := w.call(t, "/api/v1/users", request{method: "GET", as: admin})
	type page struct {
		Items []map[string]any `json:"items"`
		Next  *string          `json:"next_cursor"`
	}
	got := into[page](t, rec, 200)
	if len(got.Items) != 2 || got.Items[0]["email"] != "ada@example.test" || got.Items[0]["last_login_at"] == nil || strings.Contains(rec.Body.String(), "argon2") {
		t.Fatal(rec.Body)
	}
	for q, want := range map[string]string{"EVE@": "eve@example.test", "Admin": "ada@example.test"} {
		found := into[page](t, w.call(t, "/api/v1/users", request{method: "GET", url: "/api/v1/users?q=" + q, as: admin}), 200)
		if len(found.Items) != 1 || found.Items[0]["email"] != want {
			t.Error(q, found.Items)
		}
	}
	first := into[page](t, w.call(t, "/api/v1/users", request{method: "GET", url: "/api/v1/users?limit=1", as: admin}), 200)
	second := into[page](t, w.call(t, "/api/v1/users", request{method: "GET", url: "/api/v1/users?limit=1&cursor=" + *first.Next, as: admin}), 200)
	if second.Next != nil || len(second.Items) != 1 || second.Items[0]["email"] == first.Items[0]["email"] {
		t.Error(first, second)
	}
	one := into[map[string]any](t, w.call(t, "/api/v1/users/{user_id}", request{method: "GET", url: "/api/v1/users/" + w.userID(t, "eve@example.test"), as: admin}), 200)
	if one["role"] != "viewer" {
		t.Error(one)
	}
	refusedWith(t, w.call(t, "/api/v1/users/{user_id}", request{method: "GET", url: "/api/v1/users/usr_00000000000000000000000000", as: admin}), 404, "not_found")
	refusedWith(t, w.patchUser(t, admin, "usr_00000000000000000000000000", `{"role":"viewer"}`), 404, "not_found")
}

func TestFR_USER_03_UserPatchFieldsAreChecked(t *testing.T) {
	w := newWorld(t, hubURL)
	admin, _ := w.people(t)
	eve := w.userID(t, "eve@example.test")
	for body, status := range map[string]int{
		`{"role":"owner"}`: 422, `{"role":null}`: 400, `{"disabled":null}`: 400, `{"display_name":null}`: 400, `{"display_name":""}`: 422,
		`{"display_name":"\u0000"}`: 422, `{"email":"x@example.test"}`: 400, `null`: 400, `[]`: 400,
	} {
		if got := w.patchUser(t, admin, eve, body); got.Code != status {
			t.Error(body, got.Code, got.Body)
		}
	}
	got := into[map[string]any](t, w.patchUser(t, admin, eve, `{"display_name":"Evelyn"}`), 200)
	if got["display_name"] != "Evelyn" || got["role"] != "viewer" || got["disabled_at"] != nil {
		t.Error(got)
	}
	refusedWith(t, w.call(t, "/api/v1/me", request{method: "PATCH", as: admin, body: `{"display_name":"\u0000"}`}), 422, "validation_failed")
}

func TestFR_USER_03_1_A4_ARoleChangeAppliesToTheNextRequestAndToOneStillBeingSent(t *testing.T) {
	w := newWorld(t, hubURL)
	admin, viewer := w.people(t)
	eve := w.userID(t, "eve@example.test")
	group := func(as cred) int {
		return w.stubbed().do(request{method: "POST", url: createGroup.path, as: as}).Code
	}
	if got := group(viewer); got != 403 {
		t.Fatal(got)
	}
	into[patched](t, w.patchUser(t, admin, eve, `{"role":"admin"}`), 200)
	if got := group(viewer); got != 200 {
		t.Fatal("promoted: ", got)
	}
	s := w.stubbed()
	before := w.denials(t)
	body := &whileReading{strings.NewReader(`{"name":"late"}`), func() {
		into[patched](t, w.patchUser(t, admin, eve, `{"role":"viewer"}`), 200)
	}}
	rec := w.send(s.handler, createGroup.path, viewer, body)
	if rec.Code != 403 || code(rec) != "forbidden" || w.denials(t) != before+1 || strings.Contains(w.logs.String(), "was not written") {
		t.Fatal("demoted while the body was sent: ", rec.Code, rec.Body, w.logs)
	}
}

func (w *world) send(h http.Handler, path string, as cred, body io.Reader) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, body)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", hubURL)
	req.Header.Set("X-CSRF-Token", as.csrf)
	req.AddCookie(&http.Cookie{Name: "hw_session", Value: as.cookie})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestFR_USER_03_2_AC_A2_ADisabledUserKeepsNothingAndEnablingBringsNothingBack(t *testing.T) {
	w := newWorld(t, hubURL)
	admin, _ := w.people(t)
	w.addUser(t, "bob@example.test", "admin")
	bob := w.sessionFor(t, "bob@example.test", "admin")
	bobID := w.userID(t, "bob@example.test")
	write, read := w.tokenFor(t, bob, "write"), w.tokenFor(t, bob, "read")
	link := w.invite(t, bob, `{"role":"admin"}`)
	spent := w.invite(t, bob, `{"role":"viewer"}`)
	into[loginReply](t, w.accept(t, acceptance(spent.Secret, "grace@example.test")), 201)
	kept := w.invite(t, admin, `{"role":"viewer"}`)
	w.enrolmentBy(t, bobID, "hwe_of_bob")
	w.enrolmentBy(t, w.userID(t, "ada@example.test"), "hwe_of_ada")
	stale := w.invite(t, bob, `{"role":"viewer","ttl_hours":1}`)
	w.tokenFor(t, bob, "read")
	w.exec(t, "UPDATE api_tokens SET revoked_at = 1 WHERE id = (SELECT max(id) FROM api_tokens)")
	w.exec(t, "UPDATE invites SET expires_at = 1 WHERE id = ?", stale.Invite.ID)
	w.exec(t, "INSERT INTO hosts (id, name, agent_secret_hash) VALUES ('hst_00000000000000000000000000', 'web', ?)", strings.Repeat("a", 64))

	got := into[patched](t, w.patchUser(t, admin, bobID, `{"disabled":true}`), 200)
	if got.DisabledAt == nil || got.Invites != 1 || got.APITokens != 2 || got.Enrollments != 1 {
		t.Fatal(got)
	}
	dead := func() {
		t.Helper()
		for _, c := range []cred{bob, write, read} {
			refusedWith(t, w.me(t, c), 401, "unauthenticated")
		}
		refusedWith(t, w.preview(t, link.Secret), 410, "invite_gone")
		if got := w.strings(t, "SELECT created_by FROM enrollment_tokens WHERE revoked_at IS NULL"); !slices.Equal(got, []string{w.userID(t, "ada@example.test")}) {
			t.Error("enrollment tokens left: ", got)
		}
	}
	dead()
	w.clock.Advance(time.Minute)
	if again := into[patched](t, w.patchUser(t, admin, bobID, `{"disabled":true}`), 200); !again.DisabledAt.Equal(*got.DisabledAt) {
		t.Error("switching off again moves the time: ", again.DisabledAt, got.DisabledAt)
	}
	refusedWith(t, w.call(t, "/api/v1/auth/login", request{method: "POST", body: credentials("bob@example.test", password)}), 401, "invalid_credentials")
	got = into[patched](t, w.patchUser(t, admin, bobID, `{"disabled":false}`), 200)
	if got.DisabledAt != nil || got.Invites+got.APITokens+got.Enrollments != 0 {
		t.Fatal(got)
	}
	dead()
	w.logIn(t, "bob@example.test", password)
	if got := w.preview(t, kept.Secret); got.Code != 200 {
		t.Error("another admin's invite: ", got.Code)
	}
	w.logIn(t, "grace@example.test", newPw)
	if n := len(w.strings(t, "SELECT id FROM hosts")); n != 1 {
		t.Error("hosts: ", n)
	}
	if got := w.strings(t, "SELECT revoked_reason FROM sessions WHERE user_id = '"+bobID+"' AND revoked_at IS NOT NULL"); !slices.Equal(got, []string{"user_disabled"}) {
		t.Error(got)
	}
}

func (w *world) enrolmentBy(t *testing.T, userID, secret string) {
	t.Helper()
	w.exec(t, `INSERT INTO enrollment_tokens (id, label, token_hash, token_prefix, default_tag_ids_json, auto_ping, expires_at, created_by, created_at)
		VALUES ('tok_000000000000000000000' || substr(hex(randomblob(3)), 1, 5), '', ?, 'hwe_', '[]', 0, ?, ?, ?)`,
		fmt.Sprintf("%064x", secret)[:64], w.clock.Now().Unix()+3600, userID, w.clock.Now().Unix())
}

func TestFR_USER_03_A2_A4_ADemotedAdminKeepsNoInviteEnrollmentOrAdminPower(t *testing.T) {
	w := newWorld(t, hubURL)
	admin, _ := w.people(t)
	w.addUser(t, "bob@example.test", "admin")
	bob := w.sessionFor(t, "bob@example.test", "admin")
	bobID := w.userID(t, "bob@example.test")
	write := w.tokenFor(t, bob, "write")
	link := w.invite(t, bob, `{"role":"admin"}`)
	w.enrolmentBy(t, bobID, "hwe_of_bob")

	got := into[patched](t, w.patchUser(t, admin, bobID, `{"role":"viewer"}`), 200)
	if got.Role != "viewer" || got.Invites != 1 || got.APITokens != 0 || got.Enrollments != 1 {
		t.Fatal(got)
	}
	refusedWith(t, w.preview(t, link.Secret), 410, "invite_gone")
	refusedWith(t, w.call(t, "/api/v1/users", request{method: "GET", as: bob}), 403, "forbidden")
	refusedWith(t, w.call(t, "/api/v1/users", request{method: "GET", as: write}), 403, "forbidden")
	refusedWith(t, w.stubbed().do(request{method: "POST", url: createGroup.path, as: write}), 403, "forbidden")
	if got := w.me(t, write); got.Code != 200 || !strings.Contains(got.Body.String(), `"can_write":false`) {
		t.Error(got.Code, got.Body)
	}
	listed := w.call(t, "/api/v1/admin/api-tokens", request{method: "GET", url: "/api/v1/admin/api-tokens?user_id=" + bobID, as: admin})
	if !strings.Contains(listed.Body.String(), `"scope":"write","effective_scope":"read"`) {
		t.Error("the list does not say what the token still does: ", listed.Body)
	}
	got = into[patched](t, w.patchUser(t, admin, bobID, `{"role":"admin"}`), 200)
	if got.Invites+got.Enrollments != 0 {
		t.Fatal(got)
	}
	refusedWith(t, w.preview(t, link.Secret), 410, "invite_gone")
}

func TestFR_USER_04_1_2_3_TheLastActiveAdminStays(t *testing.T) {
	w := newWorld(t, hubURL)
	admin, _ := w.people(t)
	ada := w.userID(t, "ada@example.test")
	for _, body := range []string{`{"role":"viewer"}`, `{"disabled":true}`, `{"role":"viewer","display_name":"x"}`} {
		refusedWith(t, w.patchUser(t, admin, ada, body), 409, "last_admin")
	}
	for _, body := range []string{`{"role":"admin"}`, `{"disabled":false}`, `{}`} {
		into[patched](t, w.patchUser(t, admin, ada, body), 200)
	}
	w.addUser(t, "bob@example.test", "admin")
	bob := w.userID(t, "bob@example.test")
	w.exec(t, "UPDATE users SET disabled_at = 1 WHERE id = ?", bob)
	refusedWith(t, w.patchUser(t, admin, ada, `{"role":"viewer"}`), 409, "last_admin")
	into[patched](t, w.patchUser(t, admin, bob, `{"role":"viewer"}`), 200)
	into[patched](t, w.patchUser(t, admin, bob, `{"role":"admin","disabled":false}`), 200)
	into[patched](t, w.patchUser(t, admin, ada, `{"role":"viewer"}`), 200)
	if got := w.strings(t, "SELECT display_name || role FROM users WHERE id = '"+ada+"'"); got[0] != "adminviewer" {
		t.Error(got)
	}
}

func TestFR_USER_04_AC_API_10_S3_3_TwoAdminsActingOnEachOtherAtOnceLeaveOne(t *testing.T) {
	for _, body := range []string{`{"role":"viewer"}`, `{"disabled":true}`} {
		for range 10 {
			w := newWorld(t, hubURL)
			w.addUser(t, "ada@example.test", "admin")
			w.addUser(t, "bob@example.test", "admin")
			people := []cred{w.sessionFor(t, "ada@example.test", "admin"), w.sessionFor(t, "bob@example.test", "admin")}
			ids := []string{w.userID(t, "ada@example.test"), w.userID(t, "bob@example.test")}
			codes := together(2, func(i int) int {
				return w.do(request{method: "PATCH", url: "/api/v1/users/" + ids[1-i], as: people[i], body: body}).Code
			})
			ok := slices.Index(codes, 200)
			other := codes[max(0, 1-ok)]
			if ok < 0 || other != 401 && other != 403 {
				t.Fatal(body, codes)
			}
			if n := len(w.strings(t, "SELECT id FROM users WHERE role = 'admin' AND disabled_at IS NULL")); n != 1 {
				t.Fatal("active admins: ", n)
			}
		}
	}
}

func TestFR_AUTH_03_AnAdminRevokesEverySessionOfAUser(t *testing.T) {
	w := newWorld(t, hubURL)
	admin, viewer := w.people(t)
	second := w.sessionFor(t, "eve@example.test", "viewer")
	token := w.tokenFor(t, admin, "write")
	revoke := func(as cred, id string) *httptest.ResponseRecorder {
		return w.call(t, "/api/v1/users/{user_id}/sessions", request{method: "DELETE", url: "/api/v1/users/" + id + "/sessions", as: as})
	}
	eve := w.userID(t, "eve@example.test")
	refusedWith(t, revoke(viewer, eve), 403, "forbidden")
	if got := revoke(token, eve); got.Code != 204 {
		t.Fatal(got.Code, got.Body)
	}
	refusedWith(t, w.me(t, viewer), 401, "unauthenticated")
	refusedWith(t, w.me(t, second), 401, "unauthenticated")
	if got := w.me(t, admin); got.Code != 200 {
		t.Fatal("others stay: ", got.Code)
	}
	refusedWith(t, revoke(admin, "usr_00000000000000000000000000"), 404, "not_found")
	w.logIn(t, "eve@example.test", password)
	if got := w.strings(t, "SELECT DISTINCT revoked_reason FROM sessions WHERE revoked_at IS NOT NULL"); !slices.Equal(got, []string{"admin"}) {
		t.Error(got)
	}
	if got := revoke(admin, w.userID(t, "ada@example.test")); got.Code != 204 {
		t.Fatal(got.Code)
	}
	refusedWith(t, w.me(t, admin), 401, "unauthenticated")
}

func TestFR_AUTH_11_3_AnAdminListsAndRevokesEveryToken(t *testing.T) {
	w := newWorld(t, hubURL)
	admin, viewer := w.people(t)
	mine := w.tokenFor(t, admin, "write")
	w.clock.Advance(time.Second)
	theirs := w.tokenFor(t, viewer, "read")
	eve := w.userID(t, "eve@example.test")
	type page struct {
		Items []map[string]any `json:"items"`
	}
	list := func(query string) []map[string]any {
		rec := w.call(t, "/api/v1/admin/api-tokens", request{method: "GET", url: "/api/v1/admin/api-tokens" + query, as: admin})
		if strings.Contains(rec.Body.String(), theirs.bearer) || strings.Contains(rec.Body.String(), "hash") {
			t.Error("a secret leaks: ", rec.Body)
		}
		return into[page](t, rec, 200).Items
	}
	all := list("")
	if len(all) != 2 || all[0]["user_id"] != eve || all[0]["effective_scope"] != "read" || all[1]["effective_scope"] != "write" {
		t.Fatal(all)
	}
	if own := list("?user_id=" + eve); len(own) != 1 || own[0]["user_id"] != eve {
		t.Fatal(own)
	}
	id := all[0]["id"].(string)
	revoke := func(id string) *httptest.ResponseRecorder {
		return w.call(t, "/api/v1/admin/api-tokens/{token_id}", request{method: "DELETE", url: "/api/v1/admin/api-tokens/" + id, as: admin})
	}
	for range 2 {
		if got := revoke(id); got.Code != 204 {
			t.Fatal(got.Code, got.Body)
		}
	}
	refusedWith(t, w.me(t, theirs), 401, "unauthenticated")
	if got := w.me(t, mine); got.Code != 200 {
		t.Error(got.Code)
	}
	refusedWith(t, revoke("tok_00000000000000000000000000"), 404, "not_found")
	if n := len(w.strings(t, "SELECT id FROM audit_events WHERE action = 'token.revoke_admin'")); n != 1 {
		t.Error("audited: ", n)
	}
}

func TestFR_AUTH_08_3_S3_6_ViewersAndTokensGetNothingFromTheUserRoutes(t *testing.T) {
	w := newWorld(t, hubURL)
	admin, viewer := w.people(t)
	made := w.invite(t, admin, `{"role":"viewer","email":"grace@example.test"}`)
	tokens := []cred{w.tokenFor(t, viewer, "read"), viewer}
	for _, path := range []string{"/api/v1/users", "/api/v1/invites", "/api/v1/admin/api-tokens"} {
		for _, c := range tokens {
			rec := w.do(request{method: "GET", url: path, as: c})
			if rec.Code != 403 || strings.Contains(rec.Body.String(), "@") {
				t.Error(path, c.name, rec.Code, rec.Body)
			}
		}
	}
	read := w.tokenFor(t, admin, "read")
	for _, path := range []string{"/api/v1/users", "/api/v1/invites"} {
		if rec := w.call(t, path, request{method: "GET", as: read}); rec.Code != 200 || strings.Contains(rec.Body.String(), made.Secret) {
			t.Error(path, rec.Code, rec.Body)
		}
	}
}

func TestFR_AUTH_09_1_2_UserAndInviteActionsAreAuditedWithoutSecrets(t *testing.T) {
	w := newWorld(t, hubURL)
	admin, _ := w.people(t)
	ada, eve := w.userID(t, "ada@example.test"), w.userID(t, "eve@example.test")
	made := w.invite(t, admin, `{"role":"viewer"}`)
	into[loginReply](t, w.accept(t, acceptance(made.Secret, "grace@example.test")), 201)
	into[patched](t, w.patchUser(t, admin, eve, `{"role":"admin"}`), 200)
	w.call(t, "/api/v1/users/{user_id}/sessions", request{method: "DELETE", url: "/api/v1/users/" + eve + "/sessions", as: admin})
	grace := w.userID(t, "grace@example.test")
	got := w.strings(t, `SELECT action || ' ' || coalesce(actor_user_id, '') || ' ' || target_type || ' ' || target_id FROM audit_events
		WHERE action NOT IN ('user.login') ORDER BY rowid`)
	want := []string{
		"invite.create " + ada + " invite " + made.Invite.ID,
		"invite.accept " + grace + " invite " + made.Invite.ID,
		"user.update " + ada + " user " + eve,
		"user.sessions_revoke " + ada + " user " + eve,
	}
	if !slices.Equal(got, want) {
		t.Error(got)
	}
	if got := w.strings(t, "SELECT meta_json FROM audit_events WHERE action = 'user.update'"); !slices.Equal(got, []string{
		`{"disabled":false,"revoked_api_tokens":0,"revoked_enrollment_tokens":0,"revoked_invites":0,"role":"admin"}`}) {
		t.Error("the audit does not say what changed: ", got)
	}
	for _, meta := range w.strings(t, "SELECT meta_json || actor_label FROM audit_events") {
		for _, secret := range []string{"hwi_", newPw, password, "argon2"} {
			if strings.Contains(meta, secret) {
				t.Error("audit holds a secret: ", meta)
			}
		}
	}
}

func TestFR_HUB_07_H5_04_A4_DemotingThroughTheAPIClosesTheOpenStream(t *testing.T) {
	w := newHubWorld(t)
	admin, _ := w.people(t)
	w.addUser(t, "bob@example.test", "admin")
	bob := w.sessionFor(t, "bob@example.test", "admin")
	srv := w.listen(t)
	for _, body := range []string{`{"role":"viewer"}`, `{"disabled":true}`} {
		stream := subscribe(t, srv.Client(), srv.URL, bob, "")
		stream.opened(t)
		into[patched](t, w.patchUser(t, admin, w.userID(t, "bob@example.test"), body), 200)
		w.publish(1)
		if got := stream.next(t); got.event != "bye" {
			t.Fatal(body, got)
		}
	}
}

func TestFR_USER_03_AC_A2_AnEnrollmentTokenIsNotMadeForSomeoneJustSwitchedOff(t *testing.T) {
	w := newWorld(t, hubURL)
	admin, _ := w.people(t)
	w.addUser(t, "bob@example.test", "admin")
	p, err := w.auth.Session(t.Context(), admin.cookie)
	if err != nil {
		t.Fatal(err)
	}
	create := InventoryHandlers(w.db, nil, nil, w.clock, slog.New(slog.DiscardHandler))["createEnrollmentToken"]
	for _, c := range []struct {
		change, problem string
		status          int
	}{{"UPDATE users SET role = 'viewer' WHERE email = 'ada@example.test'", "forbidden", 403},
		{"UPDATE users SET role = 'admin', disabled_at = 1 WHERE email = 'ada@example.test'", "unauthenticated", 401}} {
		w.exec(t, c.change)
		req := httptest.NewRequest("POST", "/api/v1/enrollment-tokens", strings.NewReader(`{}`))
		rec := httptest.NewRecorder()
		ctx := w.auth.Guard(context.WithValue(req.Context(), principalKey{}, p), p, "createEnrollmentToken", true, auth.Client{})
		create.ServeHTTP(rec, req.WithContext(ctx))
		refusedWith(t, rec, c.status, c.problem)
	}
	if rows := w.strings(t, "SELECT id FROM enrollment_tokens"); len(rows) != 0 {
		t.Error(rows)
	}
}

func TestFR_USER_03_AC_A2_WhatHadExpiredByAFastClockStaysDeadWhenTheClockIsSetRight(t *testing.T) {
	w := newWorld(t, hubURL)
	admin, _ := w.people(t)
	w.addUser(t, "bob@example.test", "admin")
	bob := w.sessionFor(t, "bob@example.test", "admin")
	bobID := w.userID(t, "bob@example.test")
	link := w.invite(t, bob, `{"role":"admin","ttl_hours":1}`)
	w.enrolmentBy(t, bobID, "hwe_of_bob")
	token := into[struct {
		Secret string `json:"secret"`
	}](t, w.call(t, "/api/v1/me/tokens", request{method: "POST", as: bob, body: `{"name":"n","scope":"write","expires_in_days":1}`}), 201)
	w.clock.Advance(25 * time.Hour)
	if got := into[patched](t, w.patchUser(t, admin, bobID, `{"disabled":true}`), 200); got.Invites+got.APITokens+got.Enrollments != 0 {
		t.Error("counted what had expired: ", got)
	}
	w.clock.Advance(-25 * time.Hour)
	w.exec(t, "UPDATE users SET disabled_at = NULL")
	refusedWith(t, w.preview(t, link.Secret), 410, "invite_gone")
	refusedWith(t, w.me(t, cred{bearer: token.Secret}), 401, "unauthenticated")
	if got := w.strings(t, "SELECT id FROM enrollment_tokens WHERE revoked_at IS NULL"); len(got) != 0 {
		t.Error("enrollment tokens left: ", got)
	}
}

func TestFR_USER_01_2_TheStatusFilterShowsThoseInvitesOnly(t *testing.T) {
	w := newWorld(t, hubURL)
	admin, _ := w.people(t)
	expired := w.invite(t, admin, `{"role":"viewer","ttl_hours":1}`)
	w.clock.Advance(time.Hour)
	used := w.invite(t, admin, `{"role":"viewer"}`)
	into[loginReply](t, w.accept(t, acceptance(used.Secret, "grace@example.test")), 201)
	revoked := w.invite(t, admin, `{"role":"viewer"}`)
	w.exec(t, "UPDATE invites SET revoked_at = 1 WHERE id = ?", revoked.Invite.ID)
	pending := w.invite(t, admin, `{"role":"viewer"}`)
	listed := func(query string) (out []string) {
		for _, i := range into[struct {
			Items []struct{ ID, Status string } `json:"items"`
		}](t, w.call(t, "/api/v1/invites", request{method: "GET", url: "/api/v1/invites" + query, as: admin}), 200).Items {
			out = append(out, i.Status+" "+i.ID)
		}
		return slices.Sorted(slices.Values(out))
	}
	var all []string
	for status, id := range map[string]string{"pending": pending.Invite.ID, "used": used.Invite.ID, "expired": expired.Invite.ID, "revoked": revoked.Invite.ID} {
		if got := listed("?status=" + status); !slices.Equal(got, []string{status + " " + id}) {
			t.Error(status, got)
		}
		all = append(all, status+" "+id)
	}
	if got := listed(""); !slices.Equal(got, slices.Sorted(slices.Values(all))) {
		t.Error(got)
	}
	refusedWith(t, w.do(request{method: "GET", url: "/api/v1/invites?status=live", as: admin}), 400, "bad_request")
}

func TestFR_USER_01_02_3_NoInviteIsMadeForAnEmailThatHasAnAccount(t *testing.T) {
	w := newWorld(t, hubURL)
	admin, _ := w.people(t)
	w.exec(t, "UPDATE users SET disabled_at = 1 WHERE email = 'eve@example.test'")
	for _, email := range []string{"ADA@example.test", " eve@example.test"} {
		rec := w.call(t, "/api/v1/invites", request{method: "POST", as: admin, body: jsonOf("role", "viewer", "email", email)})
		refusedWith(t, rec, 409, "email_taken")
		if strings.Contains(rec.Body.String(), "@") || strings.Contains(rec.Body.String(), "hwi_") {
			t.Error(rec.Body)
		}
	}
	if rows := w.strings(t, "SELECT id FROM invites UNION ALL SELECT id FROM audit_events WHERE action = 'invite.create'"); len(rows) != 0 {
		t.Error("a link that can never work was stored: ", rows)
	}
	w.invite(t, admin, `{"role":"viewer","email":"grace@example.test"}`)
}
