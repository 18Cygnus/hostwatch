package hub

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/api"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const (
	doomHeader = "X-Test-Meanwhile"
	mallory    = "usr_00000000000000000000000MAL"
)

func changeUnderTheHandlers(t *testing.T, db func() *sqlitex.DB) {
	t.Helper()
	real := newMux
	t.Cleanup(func() { newMux = real })
	newMux = func(c api.Config, handlers ...map[string]http.Handler) http.Handler {
		for _, set := range handlers {
			for id, next := range set {
				set[id] = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if change := r.Header.Get(doomHeader); change != "" {
						execOn(t, db(), change)
					}
					next.ServeHTTP(w, r)
				})
			}
		}
		return real(c, handlers...)
	}
}

func tableRows(t *testing.T, db *sqlitex.DB, query string, unwatched ...string) (out []string) {
	t.Helper()
	if err := db.Hostwatch.Reader.Do(context.Background(), func(tx *sqlitex.Tx) error {
		rows, err := tx.Query(query)
		if err != nil {
			return err
		}
		defer rows.Close()
		columns, err := rows.Columns()
		if err != nil {
			return err
		}
		for rows.Next() {
			values, into := make([]any, len(columns)), make([]any, len(columns))
			for i := range values {
				into[i] = &values[i]
			}
			if err := rows.Scan(into...); err != nil {
				return err
			}
			for i, column := range columns {
				if slices.Contains(unwatched, column) {
					values[i] = nil
				}
			}
			out = append(out, fmt.Sprint(values...))
		}
		return rows.Err()
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func everything(t *testing.T, db *sqlitex.DB) (out []string) {
	t.Helper()
	for _, table := range tableRows(t, db, "SELECT name FROM sqlite_schema WHERE type = 'table' AND name <> 'audit_events' ORDER BY name") {
		query, unwatched := "SELECT * FROM "+table+" ORDER BY 1, 2", []string(nil)
		switch table {
		case "sessions":
			unwatched = []string{"last_seen_at"}
		case "api_tokens":
			unwatched = []string{"last_used_at"}
		case "notification_channels", "backup_settings":
			unwatched = []string{"last_success_at", "last_error", "last_error_at"}
		case "backup_runs":
			unwatched = []string{"s3_status", "s3_key", "error"}
		case "incidents":
			query = `SELECT id, acked_at, acked_by, resolved_by, runbook_checked_json, iif(resolve_reason IS 'recovered', NULL, resolve_reason)
				FROM incidents ORDER BY id`
		case "incident_events":
			query = "SELECT * FROM incident_events WHERE actor_label IS NOT 'system' ORDER BY 1"
		}
		for _, row := range tableRows(t, db, query, unwatched...) {
			out = append(out, table+": "+row)
		}
	}
	return out
}

func settle(db *sqlitex.DB) {
	for {
		before := db.Hostwatch.Writer.Commits()
		time.Sleep(100 * time.Millisecond)
		if db.Hostwatch.Writer.Commits() == before {
			return
		}
	}
}

func difference(before, after []string) (out []string) {
	for _, row := range before {
		if !slices.Contains(after, row) {
			out = append(out, "gone "+row)
		}
	}
	for _, row := range after {
		if !slices.Contains(before, row) {
			out = append(out, "new "+row)
		}
	}
	return out
}

func TestFR_AUTH_08_FR_USER_03_S4_01_02_EveryWriteRouteRefusesACallerWhoLostTheRightAfterTheCheck(t *testing.T) {
	var h *leakHunt
	changeUnderTheHandlers(t, func() *sqlitex.DB { return h.db })
	h = newLeakHunt(t)
	h.readers, h.streams = nil, nil
	execOn(t, h.db, `INSERT INTO users (id, email, display_name, role, password_hash, created_via, created_at, updated_at)
		SELECT '`+mallory+`', 'mallory@example.test', 'Mallory', 'admin', password_hash, 'cli', created_at, updated_at
		FROM users WHERE email = 'ada@example.test'`)
	session := sessionOf(t, send(t, h.hub, "POST", "/api/v1/auth/login", strings.Replace(adminLogin, "ada@", "mallory@", 1), nil), 200).header()
	made := send(t, h.hub, "POST", "/api/v1/me/tokens", `{"name":"script","scope":"write"}`, session)
	token := map[string]string{"Authorization": "Bearer " + made.body["secret"].(string)}

	type doom struct {
		change  string
		as      map[string]string
		status  int
		problem string
	}
	demoted := doom{"UPDATE users SET role = 'viewer' WHERE id = '" + mallory + "'", session, 403, "forbidden"}
	disabled := doom{"UPDATE users SET disabled_at = 1 WHERE id = '" + mallory + "'", session, 401, "unauthenticated"}
	signedOut := doom{"UPDATE sessions SET revoked_at = 1 WHERE user_id = '" + mallory + "'", session, 401, "unauthenticated"}
	revoked := doom{"UPDATE api_tokens SET revoked_at = 1 WHERE user_id = '" + mallory + "'", token, 401, "unauthenticated"}

	refused := map[string]bool{}
	writes := func(route leakRoute) bool {
		return (route.role == "admin" || route.role == "viewer") && (route.method != "GET" || route.scope == "write") &&
			route.id != "previewAlertRule"
	}
	const denials = "SELECT coalesce(actor_user_id, ''), action, coalesce(target_id, ''), outcome FROM audit_events ORDER BY rowid"
	h.first = func(t *testing.T, route leakRoute, url, body string) {
		t.Helper()
		if !writes(route) {
			return
		}
		dooms := []doom{disabled, signedOut}
		if route.role == "admin" {
			dooms = []doom{demoted, disabled}
			if !route.sessionOnly {
				dooms = append(dooms, revoked)
			}
		}
		for _, d := range dooms {
			as := map[string]string{doomHeader: d.change}
			for k, v := range d.as {
				as[k] = v
			}
			settle(h.db)
			before, audited := everything(t, h.db), len(tableRows(t, h.db, denials))
			got := send(t, h.hub, route.method, url, body, as)
			execOn(t, h.db, "UPDATE users SET role = 'admin', disabled_at = NULL WHERE id = '"+mallory+"'")
			execOn(t, h.db, "UPDATE sessions SET revoked_at = NULL WHERE user_id = '"+mallory+"'")
			execOn(t, h.db, "UPDATE api_tokens SET revoked_at = NULL WHERE user_id = '"+mallory+"'")
			if got.status != d.status || got.body["code"] != d.problem {
				t.Errorf("%s after %q: %d %s", route.id, d.change, got.status, got.raw)
			}
			if (got.header.Get("WWW-Authenticate") != "") != (d.status == 401 && d.as["Authorization"] != "") {
				t.Errorf("%s after %q challenges with %q", route.id, d.change, got.header.Get("WWW-Authenticate"))
			}
			added := tableRows(t, h.db, denials)[audited:]
			if want := []string{fmt.Sprint(mallory, "authz.denied", route.id, "denied")}; !slices.Equal(added, want) {
				t.Errorf("%s after %q audited %q", route.id, d.change, added)
			}
			if changed := difference(before, everything(t, h.db)); len(changed) > 0 {
				t.Errorf("%s after %q changed %q", route.id, d.change, changed)
			}
		}
		refused[route.id] = true
	}
	h.everyAdminAction(t)
	for _, route := range h.routes {
		if writes(route) && !refused[route.id] {
			t.Errorf("%s was never tried by a caller who lost the right: add it to everyAdminAction", route.id)
		}
	}
}

func TestFR_AUTH_03_3_S4_03_AStreamEndsWithinASecondOfItsSessionEnding(t *testing.T) {
	var database *sqlitex.DB
	o, logs := options(t)
	r := boot(t, o, func(ctx context.Context, db *sqlitex.DB, o Options) (http.Handler, error) {
		database = db
		return wireHTTP(ctx, db, o)
	})
	await(t, r.url+"/healthz", http.StatusOK)
	first := setUp(t, r, logs, r.url)
	logIn := func() signedInAdmin {
		return sessionOf(t, send(t, r, "POST", "/api/v1/auth/login", adminLogin, nil), 200)
	}
	ends := func(how string, stream sseLines, change func()) {
		t.Helper()
		stream.until(t, "event: hello", 5*time.Second)
		change()
		start := time.Now()
		stream.until(t, "event: bye", 3*time.Second)
		if took := time.Since(start); took > time.Second {
			t.Error(how, took)
		}
	}

	other := logIn()
	mine := openStream(t, r, first, "")
	ends("password change, another session", openStream(t, r, other, ""), func() {
		got := send(t, r, "POST", "/api/v1/me/password", `{"current_password":"`+adminPassword+`","new_password":"`+adminPassword+`"}`, first.header())
		if got.status != 204 {
			t.Fatal(got.status, got.raw)
		}
		cookie, _, _ := strings.Cut(got.header.Get("Set-Cookie"), ";")
		first.cookie = cookie
	})
	for deadline, open := time.After(time.Second), true; open; {
		var line string
		select {
		case line, open = <-mine.lines:
			if line == "event: bye" {
				t.Error("the browser that changed the password was told its session is over")
			}
		case <-deadline:
			t.Fatal("password change, the cookie it replaced is still being served")
		}
	}
	kept := openStream(t, r, first, "")

	revoked := logIn()
	id := tableRows(t, database, "SELECT id FROM sessions WHERE revoked_at IS NULL ORDER BY rowid DESC LIMIT 1")[0]
	ends("revoked from another session", openStream(t, r, revoked, ""), func() {
		if got := send(t, r, "DELETE", "/api/v1/me/sessions/"+id, "", first.header()); got.status != 204 {
			t.Fatal(got.status, got.raw)
		}
	})
	outside := logIn()
	ends("revoked where the hub hears of no event", openStream(t, r, outside, ""), func() {
		execOn(t, database, "UPDATE sessions SET revoked_at = 1, revoked_reason = 'admin' WHERE rowid = (SELECT max(rowid) FROM sessions)")
	})

	for len(kept.lines) > 0 {
		if <-kept.lines == "event: bye" {
			t.Error("the session that changed the password lost its new stream")
		}
	}
}

func TestFR_USER_02_S4_04_AcceptingAnInviteEndsTheSessionThisBrowserHeld(t *testing.T) {
	var database *sqlitex.DB
	o, logs := options(t)
	r := boot(t, o, func(ctx context.Context, db *sqlitex.DB, o Options) (http.Handler, error) {
		database = db
		return wireHTTP(ctx, db, o)
	})
	await(t, r.url+"/healthz", http.StatusOK)
	admin := setUp(t, r, logs, r.url)
	elsewhere := sessionOf(t, send(t, r, "POST", "/api/v1/auth/login", adminLogin, nil), 200)
	invite := send(t, r, "POST", "/api/v1/invites", `{"role":"viewer","email":"grace@example.test"}`, admin.header())
	secret, _ := invite.body["secret"].(string)
	stream := openStream(t, r, admin, "")
	stream.until(t, "event: hello", 5*time.Second)

	accept := func(token string, cookie string) reply {
		return send(t, r, "POST", "/api/v1/invites/accept", `{"token":"`+token+`","display_name":"Grace","password":"`+adminPassword+`"}`,
			map[string]string{"Cookie": cookie})
	}
	if got := accept("hwi_wrong", admin.cookie); got.status != 410 || send(t, r, "GET", "/api/v1/me", "", admin.header()).status != 200 {
		t.Fatal("a refused invite signed the browser out: ", got.status, got.raw)
	}
	joined := sessionOf(t, accept(secret, admin.cookie), 201)
	stream.until(t, "event: bye", time.Second)
	for i, who := range []struct {
		session signedInAdmin
		status  int
	}{{admin, 401}, {elsewhere, 200}, {joined, 200}} {
		if got := send(t, r, "GET", "/api/v1/me", "", who.session.header()); got.status != who.status {
			t.Error(i, got.status, got.raw)
		}
	}
	if got := tableRows(t, database, "SELECT revoked_reason FROM sessions WHERE revoked_at IS NOT NULL"); !slices.Equal(got, []string{"logout"}) {
		t.Error(got)
	}
}
