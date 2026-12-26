package api

import (
	"cmp"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"maps"
	"math/rand/v2"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/ids"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func fromEnv(name string, otherwise int) int {
	n, _ := strconv.Atoi(os.Getenv(name))
	return cmp.Or(n, otherwise)
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

type lawUser struct {
	id, email, role string
	disabled        bool
}

type lawCred struct {
	cred
	owner int
	dead  bool
}

type lawInvite struct {
	id, secret, role, state string
	creator                 int
}

type lawWorld struct {
	*world
	t       *testing.T
	hash    string
	users   []*lawUser
	creds   []*lawCred
	invites []*lawInvite
}

func newLawWorld(t *testing.T, hash string) *lawWorld {
	t.Helper()
	w := newWorld(t, hubURL)
	log := slog.New(slog.DiscardHandler)
	handlers := AccountHandlers(w.auth, w.clock, log)
	maps.Copy(handlers, InventoryHandlers(w.db, nil, nil, w.clock, log))
	production := maps.Clone(classes)
	for name, class := range production {
		class.burst = 1 << 20
		classes[name] = class
	}
	w.handler = w.serve(log, handlers)
	maps.Copy(classes, production)
	l := &lawWorld{world: w, t: t, hash: hash}
	for i, role := range []string{"admin", "admin", "viewer"} {
		u := storeconfig.User{ID: ids.New(ids.User, w.clock.Now()), Email: fmt.Sprintf("u%d@example.test", i), DisplayName: "u",
			Role: role, PasswordHash: hash, CreatedVia: "cli", CreatedAt: w.clock.Now()}
		l.write(func(tx *sqlitex.Tx) error { return storeconfig.InsertUser(t.Context(), tx, u) })
		l.users = append(l.users, &lawUser{id: u.ID, email: u.Email, role: role})
		l.signIn(i)
	}
	return l
}

func (l *lawWorld) write(fn func(*sqlitex.Tx) error) {
	l.t.Helper()
	if err := l.db.Hostwatch.Writer.Do(l.t.Context(), fn); err != nil {
		l.t.Fatal(err)
	}
}

func (l *lawWorld) signIn(user int) {
	n := len(l.creds)
	secret, csrf := fmt.Sprintf("session-%d-of-the-law-test-xxxxxxxxxx", n), fmt.Sprintf("csrf-%d-of-the-law-test-xxxxxxxxxxxxxxx", n)
	now := l.clock.Now()
	l.write(func(tx *sqlitex.Tx) error {
		return storeconfig.InsertSession(l.t.Context(), tx, storeconfig.Session{ID: ids.New(ids.Session, now), UserID: l.users[user].id,
			TokenHash: fmt.Sprintf("%x", sha256.Sum256([]byte(secret))), CSRFToken: csrf, CreatedAt: now, LastSeenAt: now, ExpiresAt: now.Add(time.Hour)})
	})
	l.creds = append(l.creds, &lawCred{cred: cred{cookie: secret, csrf: csrf}, owner: user})
}

func (l *lawWorld) admins() (n int) {
	for _, u := range l.users {
		n += btoi(u.role == "admin" && !u.disabled)
	}
	return n
}

func (l *lawWorld) gate(c *lawCred, sessionOnly, write bool) (int, string) {
	switch u := l.users[c.owner]; {
	case c.dead:
		return 401, "unauthenticated"
	case sessionOnly && !c.session():
		return 403, "session_required"
	case u.role != "admin":
		return 403, "forbidden"
	case write && !c.session() && c.scope != "write":
		return 403, "scope_insufficient"
	}
	return 0, ""
}

func (l *lawWorld) expect(what string, rec *httptest.ResponseRecorder, status int, problem string) {
	l.t.Helper()
	if rec.Code != status || code(rec) != problem {
		l.t.Fatalf("%s: got %d %s, want %d %s", what, rec.Code, rec.Body, status, problem)
	}
}

func (l *lawWorld) step(r *rand.Rand) string {
	l.t.Helper()
	actor := l.creds[r.IntN(len(l.creds))]
	if r.IntN(2) == 0 {
		if live := slices.DeleteFunc(slices.Clone(l.creds), func(c *lawCred) bool { return c.dead || l.users[c.owner].role != "admin" }); len(live) > 0 {
			actor = live[r.IntN(len(live))]
		}
	}
	target := r.IntN(len(l.users))
	u := l.users[target]
	switch r.IntN(10) {
	case 0, 1:
		role, disabled := u.role, u.disabled
		var body []string
		if r.IntN(3) > 0 {
			role = []string{"admin", "viewer"}[r.IntN(2)]
			body = append(body, `"role":"`+role+`"`)
		}
		if r.IntN(3) == 0 {
			disabled = r.IntN(2) == 0
			body = append(body, fmt.Sprintf(`"disabled":%t`, disabled))
		}
		what := fmt.Sprintf("patch u%d %v by u%d", target, body, actor.owner)
		rec := l.do(request{method: "PATCH", url: "/api/v1/users/" + u.id, as: actor.cred, body: "{" + strings.Join(body, ",") + "}"})
		if status, problem := l.gate(actor, true, true); status != 0 {
			l.expect(what, rec, status, problem)
			return what
		}
		if u.role == "admin" && !u.disabled && (role != "admin" || disabled) && l.admins() == 1 {
			l.expect(what, rec, 409, "last_admin")
			return what
		}
		l.expect(what, rec, 200, "")
		u.role, u.disabled = role, disabled
		for _, c := range l.creds {
			c.dead = c.dead || disabled && c.owner == target
		}
		for _, i := range l.invites {
			if i.state == "pending" && i.creator == target && (role != "admin" || disabled) {
				i.state = "revoked"
			}
		}
		return what
	case 2:
		role := []string{"admin", "viewer"}[r.IntN(2)]
		what := fmt.Sprintf("invite %s by u%d", role, actor.owner)
		rec := l.do(request{method: "POST", url: "/api/v1/invites", as: actor.cred, body: `{"role":"` + role + `"}`})
		if status, problem := l.gate(actor, true, true); status != 0 {
			l.expect(what, rec, status, problem)
			return what
		}
		made := into[invited](l.t, rec, 201)
		l.invites = append(l.invites, &lawInvite{made.Invite.ID, made.Secret, role, "pending", actor.owner})
		return what
	case 3:
		if len(l.invites) == 0 {
			return "nothing"
		}
		i := l.invites[r.IntN(len(l.invites))]
		what := "accept " + i.state + " invite"
		if i.state != "pending" || len(l.users) > 6 {
			if i.state != "pending" {
				l.expect(what, l.do(request{method: "POST", url: "/api/v1/invites/accept", body: acceptance(i.secret, "late@example.test")}), 410, "invite_gone")
			}
			return what
		}
		email := fmt.Sprintf("u%d@example.test", len(l.users))
		rec := l.do(request{method: "POST", url: "/api/v1/invites/accept", body: acceptance(i.secret, email)})
		reply := into[loginReply](l.t, rec, 201)
		if reply.User["role"] != i.role {
			l.t.Fatal(what, reply.User["role"], i.role)
		}
		i.state = "used"
		l.users = append(l.users, &lawUser{id: reply.User["id"].(string), email: email, role: i.role})
		l.creds = append(l.creds, &lawCred{cred: cred{cookie: rec.Result().Cookies()[0].Value, csrf: reply.CSRFToken}, owner: len(l.users) - 1})
		return what
	case 4:
		if len(l.invites) == 0 {
			return "nothing"
		}
		i := l.invites[r.IntN(len(l.invites))]
		what := fmt.Sprintf("revoke %s invite by u%d", i.state, actor.owner)
		rec := l.do(request{method: "DELETE", url: "/api/v1/invites/" + i.id, as: actor.cred})
		switch status, problem := l.gate(actor, false, true); {
		case status != 0:
			l.expect(what, rec, status, problem)
		case i.state == "used":
			l.expect(what, rec, 409, "invite_already_used")
		default:
			l.expect(what, rec, 204, "")
			i.state = "revoked"
		}
		return what
	case 5:
		what := fmt.Sprintf("end sessions of u%d by u%d", target, actor.owner)
		rec := l.do(request{method: "DELETE", url: "/api/v1/users/" + u.id + "/sessions", as: actor.cred})
		if status, problem := l.gate(actor, false, true); status != 0 {
			l.expect(what, rec, status, problem)
			return what
		}
		l.expect(what, rec, 204, "")
		for _, c := range l.creds {
			c.dead = c.dead || c.session() && c.owner == target
		}
		return what
	case 6:
		if !u.disabled {
			l.signIn(target)
		}
		return fmt.Sprintf("sign in u%d", target)
	case 7:
		scope := []string{"read", "write"}[r.IntN(2)]
		what := fmt.Sprintf("%s token by u%d", scope, actor.owner)
		rec := l.do(request{method: "POST", url: "/api/v1/me/tokens", as: actor.cred, body: `{"name":"n","scope":"` + scope + `"}`})
		switch {
		case actor.dead:
			l.expect(what, rec, 401, "unauthenticated")
		case !actor.session():
			l.expect(what, rec, 403, "session_required")
		case scope == "write" && l.users[actor.owner].role != "admin":
			l.expect(what, rec, 403, "scope_exceeds_role")
		default:
			made := into[struct {
				Secret string `json:"secret"`
			}](l.t, rec, 201)
			l.creds = append(l.creds, &lawCred{cred: cred{bearer: made.Secret, scope: scope}, owner: actor.owner})
		}
		return what
	default:
		what := fmt.Sprintf("write by u%d", actor.owner)
		rec := l.do(request{method: "POST", url: "/api/v1/checks", as: actor.cred})
		status, problem := l.gate(actor, false, true)
		l.expect(what, rec, cmp.Or(status, 200), problem)
		return what
	}
}

func (l *lawWorld) invariants(trace []string) {
	l.t.Helper()
	for name, query := range map[string]string{
		"an active admin exists": "SELECT 'none' WHERE NOT EXISTS (SELECT 1 FROM users WHERE role = 'admin' AND disabled_at IS NULL)",
		"a disabled user has no session": `SELECT s.id FROM sessions s JOIN users u ON u.id = s.user_id
			WHERE u.disabled_at IS NOT NULL AND s.revoked_at IS NULL`,
		"a disabled user has no token": `SELECT t.id FROM api_tokens t JOIN users u ON u.id = t.user_id
			WHERE u.disabled_at IS NOT NULL AND t.revoked_at IS NULL`,
		"only an active admin has a pending invite": `SELECT i.id FROM invites i JOIN users u ON u.id = i.created_by
			WHERE i.used_at IS NULL AND i.revoked_at IS NULL AND (u.role <> 'admin' OR u.disabled_at IS NOT NULL)`,
		"only an active admin has an enrollment token": `SELECT t.id FROM enrollment_tokens t JOIN users u ON u.id = t.created_by
			WHERE t.revoked_at IS NULL AND (u.role <> 'admin' OR u.disabled_at IS NOT NULL)`,
		"one invite makes one account with its role": `SELECT i.id FROM invites i LEFT JOIN users u ON u.id = i.used_by
			WHERE i.used_at IS NOT NULL AND u.role IS NULL UNION ALL
			SELECT id FROM users WHERE created_via = 'invite' AND id NOT IN (SELECT used_by FROM invites WHERE used_by IS NOT NULL)`,
	} {
		if broken := l.strings(l.t, query); len(broken) != 0 {
			l.t.Fatalf("broken: %s: %v after %q", name, broken, trace)
		}
	}
}

func lawHash(t *testing.T) string {
	t.Helper()
	hash, err := newWorld(t, hubURL).auth.HashPassword(t.Context(), password)
	if err != nil {
		t.Fatal(err)
	}
	return hash
}

func TestFR_USER_03_04_S3_1_RandomSequencesKeepTheAccountLaws(t *testing.T) {
	hash := lawHash(t)
	seed := fromEnv("HW_LAW_SEED", 1)
	for sequence := range fromEnv("HW_LAW_SEQUENCES", 40) {
		t.Run(strconv.Itoa(seed+sequence), func(t *testing.T) {
			r := rand.New(rand.NewPCG(uint64(seed+sequence), 28))
			l := newLawWorld(t, hash)
			var trace []string
			for range 40 {
				trace = append(trace, l.step(r))
				l.invariants(trace)
				c := l.creds[r.IntN(len(l.creds))]
				rec := l.do(request{method: "GET", url: "/api/v1/me", as: c.cred})
				if c.dead != (rec.Code == 401) || !c.dead && !strings.Contains(rec.Body.String(), `"role":"`+l.users[c.owner].role+`","can_write"`) {
					t.Fatal(rec.Code, rec.Body, c.dead, l.users[c.owner].role, trace)
				}
			}
			for _, c := range l.creds {
				if rec := l.do(request{method: "GET", url: "/api/v1/me", as: c.cred}); c.dead != (rec.Code == 401) {
					t.Fatal(rec.Code, c.dead, c.owner, trace)
				}
			}
		})
	}
}

func TestFR_USER_03_04_S3_1_PairsOfRequestsAtOnceKeepTheAccountLaws(t *testing.T) {
	hash := lawHash(t)
	seed := fromEnv("HW_LAW_SEED", 1)
	pairs := fromEnv("HW_LAW_SEQUENCES", 100) / 2
	var l *lawWorld
	var people []cred
	for pair := range pairs {
		r := rand.New(rand.NewPCG(uint64(seed+pair), 29))
		if pair%10 == 0 {
			l = newLawWorld(t, hash)
			people = nil
			for _, c := range l.creds {
				people = append(people, c.cred)
			}
		} else {
			l.exec(t, "UPDATE sessions SET revoked_at = NULL, revoked_reason = NULL")
		}
		l.exec(t, "UPDATE users SET role = 'admin', disabled_at = NULL")
		ids := []string{l.users[0].id, l.users[1].id}
		made := l.invite(t, people[0], `{"role":"admin"}`)
		actor, other := 0, r.IntN(2)
		moves := []request{
			{method: "PATCH", url: "/api/v1/users/" + ids[1], as: people[actor], body: `{"role":"viewer"}`},
			{method: "PATCH", url: "/api/v1/users/" + ids[1], as: people[actor], body: `{"disabled":true}`},
			{method: "PATCH", url: "/api/v1/users/" + ids[0], as: people[1], body: `{"role":"viewer"}`},
			{method: "PATCH", url: "/api/v1/users/" + ids[0], as: people[1], body: `{"disabled":true}`},
			{method: "POST", url: "/api/v1/invites", as: people[other], body: `{"role":"admin"}`},
			{method: "POST", url: "/api/v1/enrollment-tokens", as: people[other], body: `{}`},
			{method: "POST", url: "/api/v1/me/tokens", as: people[other], body: `{"name":"n","scope":"write"}`},
			{method: "POST", url: "/api/v1/auth/login", body: credentials(l.users[other].email, password)},
			{method: "POST", url: "/api/v1/invites/accept", body: acceptance(made.Secret, fmt.Sprintf("p%d@example.test", pair))},
			{method: "DELETE", url: "/api/v1/users/" + ids[other] + "/sessions", as: people[0]},
			{method: "DELETE", url: "/api/v1/invites/" + made.Invite.ID, as: people[other]},
			{method: "POST", url: "/api/v1/invites/accept", body: acceptance(made.Secret, fmt.Sprintf("q%d@example.test", pair))},
		}
		first, second := moves[r.IntN(len(moves))], moves[r.IntN(len(moves))]
		if pair%2 == 0 {
			first = moves[r.IntN(4)]
		}
		codes := together(2, func(i int) int { return l.do([]request{first, second}[i]).Code })
		if slices.ContainsFunc(codes, func(c int) bool { return c >= 500 }) {
			t.Fatal(codes, first, second)
		}
		l.invariants([]string{first.method + " " + first.url + " " + first.body, second.method + " " + second.url + " " + second.body, fmt.Sprint(codes)})
	}
}
