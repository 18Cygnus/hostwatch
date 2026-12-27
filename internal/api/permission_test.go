package api

import (
	"log/slog"
	"maps"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/testkit"
)

func meanwhileIn(handlers map[string]http.Handler, id string, change func()) {
	next := handlers[id]
	handlers[id] = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		change()
		next.ServeHTTP(w, r)
	})
}

const demoteAda = "UPDATE users SET role = 'viewer' WHERE email = 'ada@example.test'"

func TestFR_USER_03_S4_01_AnAdminWhoLostTheRightSendsNothingFromATest(t *testing.T) {
	w := newChannelWorld(t, testkit.Guard())
	channel := w.ntfy(t, "phone", "", `["wake"]`)
	w.addUser(t, "root@example.test", "admin")
	log := slog.New(slog.DiscardHandler)
	handlers := AccountHandlers(w.auth, w.clock, log)
	maps.Copy(handlers, ChannelHandlers(w.db, w.key, testkit.Guard(), w.publish, func() {}, w.clock, log))
	meanwhileIn(handlers, "testChannel", func() { w.exec(t, demoteAda) })
	w.handler = w.serve(log, handlers)
	w.phone.received()
	rec := w.call(t, "/api/v1/channels/{channel_id}/test", request{method: "POST", url: "/api/v1/channels/" + channel.ID + "/test", as: w.admin})
	if rec.Code != 403 || code(rec) != "forbidden" || len(w.phone.received()) != 0 {
		t.Fatal(rec.Code, rec.Body)
	}
}

func TestFR_USER_03_S4_01_AnAdminWhoLostTheRightRunsNoCheck(t *testing.T) {
	w := newCheckWorld(t)
	c := w.tcp(t, "db")
	w.addUser(t, "root@example.test", "admin")
	log := slog.New(slog.DiscardHandler)
	handlers := AccountHandlers(w.auth, w.clock, log)
	maps.Copy(handlers, CheckHandlers(w.db, w.scheduler, testkit.Guard(), w.publish, w.engine, w.clock, log))
	meanwhileIn(handlers, "runCheckNow", func() { w.exec(t, demoteAda) })
	w.handler = w.serve(log, handlers)
	before := w.probes
	rec := w.run(t, c.ID)
	if rec.Code != 403 || code(rec) != "forbidden" || w.probes != before {
		t.Fatal(rec.Code, rec.Body, w.probes)
	}
}

func TestFR_USER_03_S4_01_AnAdminWhoLostTheRightClaimsNoBackupFolder(t *testing.T) {
	w := newBackupWorld(t)
	w.addUser(t, "root@example.test", "admin")
	log := slog.New(slog.DiscardHandler)
	handlers := AccountHandlers(w.auth, w.clock, log)
	maps.Copy(handlers, BackupHandlers(w.db, w.backups, w.key, testkit.Guard(), w.config, func(string) (string, bool) { return "", false },
		func(string, any) {}, w.clock, log))
	meanwhileIn(handlers, "updateBackupSettings", func() { w.exec(t, demoteAda) })
	w.handler = w.serve(log, handlers)
	dir := t.TempDir()
	rec := w.call(t, "/api/v1/backups/settings", request{method: "PATCH", url: "/api/v1/backups/settings", body: `{"local_dir":"` + dir + `"}`, as: w.admin})
	if left, err := os.ReadDir(dir); err != nil || rec.Code != 403 || code(rec) != "forbidden" || len(left) != 0 {
		t.Fatal(rec.Code, rec.Body, left, err)
	}
}

func TestFR_AUTH_08_S4_01_ADemotedAdminStillChangesWhatAViewerMay(t *testing.T) {
	w := newWorld(t, hubURL)
	admin, _ := w.people(t)
	w.addUser(t, "root@example.test", "admin")
	log := slog.New(slog.DiscardHandler)
	handlers := AccountHandlers(w.auth, w.clock, log)
	meanwhileIn(handlers, "updateMe", func() { w.exec(t, demoteAda) })
	meanwhileIn(handlers, "createMyToken", func() { w.exec(t, demoteAda) })
	w.handler = w.serve(log, handlers)
	if rec := w.call(t, "/api/v1/me", request{method: "PATCH", url: "/api/v1/me", body: `{"display_name":"Ada L."}`, as: admin}); rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body)
	}
	w.exec(t, "UPDATE users SET role = 'admin' WHERE email = 'ada@example.test'")
	rec := w.call(t, "/api/v1/me/tokens", request{method: "POST", url: "/api/v1/me/tokens", body: `{"name":"late","scope":"write"}`, as: admin})
	if rec.Code != 403 || code(rec) != "scope_exceeds_role" || len(w.strings(t, "SELECT id FROM api_tokens")) != 0 {
		t.Fatal(rec.Code, rec.Body)
	}
}

func TestFR_AUTH_03_3_S4_03_AnIdleStreamNoticesByItselfWithinASecond(t *testing.T) {
	w := newHubWorld(t)
	admin, _ := w.people(t)
	srv := w.listen(t)
	r := subscribe(t, srv.Client(), srv.URL, admin, "")
	r.opened(t)
	time.Sleep(2200 * time.Millisecond)
	w.exec(t, "UPDATE sessions SET revoked_at = 1, revoked_reason = 'password_change'")
	start := time.Now()
	if frame := r.next(t); frame.event != "bye" || time.Since(start) > time.Second {
		t.Fatal(frame.event, time.Since(start))
	}
}
