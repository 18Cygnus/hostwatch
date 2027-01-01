package api

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/auth"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

const heartbeatTest = "/api/v1/hub/heartbeat/test"

func (w *hubWorld) receiver(t *testing.T) (url string, calls, answer *atomic.Int32) {
	t.Helper()
	calls, answer = &atomic.Int32{}, &atomic.Int32{}
	answer.Store(200)
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		rw.WriteHeader(int(answer.Load()))
	}))
	t.Cleanup(server.Close)
	return server.URL + "/ping/TESTTESTTESTSECRET", calls, answer
}

func (w *hubWorld) test(t *testing.T, as cred) *httptest.ResponseRecorder {
	t.Helper()
	return w.call(t, heartbeatTest, request{method: "POST", as: as})
}

func TestFR_HUB_05_B4_06_TheTestCallsTheSavedURLAndChangesNothingElse(t *testing.T) {
	w := newHubWorld(t)
	admin, viewer := w.people(t)
	url, calls, answer := w.receiver(t)
	if rec := w.test(t, admin); rec.Code != 409 || code(rec) != "heartbeat_not_configured" {
		t.Fatal(rec.Code, rec.Body)
	}
	w.patch(t, admin, `{"heartbeat_url":"`+url+`"}`)
	for name, who := range map[string]cred{"viewer": viewer, "read token": w.tokenFor(t, admin, "read")} {
		if rec := w.test(t, who); rec.Code != 403 {
			t.Fatal(name, rec.Code, rec.Body)
		}
	}
	got := into[map[string]any](t, w.test(t, admin), 200)
	if got["ok"] != true || got["http_status"] != 200.0 || got["error"] != nil || calls.Load() != 1 {
		t.Fatal(got, calls.Load())
	}
	answer.Store(500)
	rec := w.test(t, w.tokenFor(t, admin, "write"))
	got = into[map[string]any](t, rec, 200)
	if got["ok"] != false || got["http_status"] != 500.0 || got["error"] != "http_5xx (500)" || strings.Contains(rec.Body.String(), "SECRET") {
		t.Fatal(rec.Body)
	}
	status := into[map[string]any](t, w.call(t, "/api/v1/hub/status", request{method: "GET", as: admin}), 200)
	beat := status["heartbeat"].(map[string]any)
	if beat["last_ok_at"] != nil || beat["last_error"] != nil || slices.Contains(status["warnings"].([]any), any("heartbeat_failing")) {
		t.Fatal("a test is not the periodic call: ", status)
	}
	audits := w.strings(t, "SELECT target_type || ' ' || meta_json FROM audit_events WHERE action = 'hub.heartbeat_test' ORDER BY rowid")
	if len(audits) != 2 || !strings.HasPrefix(audits[0], "hub_settings ") || !strings.Contains(audits[1], "http_5xx") || strings.Contains(strings.Join(audits, ""), "SECRET") {
		t.Fatal(audits)
	}
	for range 3 {
		if rec := w.test(t, admin); rec.Code != 200 {
			t.Fatal(rec.Code, rec.Body)
		}
	}
	rec = w.test(t, admin)
	if rec.Code != 429 || code(rec) != "rate_limited" || rec.Header().Get("Retry-After") == "" || calls.Load() != 5 {
		t.Fatal(rec.Code, rec.Body, calls.Load())
	}
}

func TestFR_HUB_04_05_AnUnreadableURLAsksToBeEnteredAgain(t *testing.T) {
	w := newHubWorld(t)
	admin, _ := w.people(t)
	url, calls, _ := w.receiver(t)
	w.patch(t, admin, `{"heartbeat_url":"`+url+`"}`)
	w.exec(t, "UPDATE hub_settings SET heartbeat_needs_reentry = 1")
	if rec := w.test(t, admin); rec.Code != 409 || code(rec) != "secret_needs_reentry" {
		t.Fatal(rec.Code, rec.Body)
	}
	w.exec(t, "UPDATE hub_settings SET heartbeat_needs_reentry = 0, heartbeat_url_enc = x'0001'")
	if rec := w.test(t, admin); rec.Code != 409 || code(rec) != "secret_needs_reentry" || calls.Load() != 0 {
		t.Fatal(rec.Code, rec.Body)
	}
}

func TestFR_HUB_05_AC_SEC_09_B4_05_ATargetTheHubMayNotReachIsNotSaved(t *testing.T) {
	w := newHubWorld(t)
	admin, _ := w.people(t)
	for url, want := range map[string]string{
		"http://10.0.0.5/TESTTESTTESTSECRET":            "target_blocked",
		"http://192.168.1.9/TESTTESTTESTSECRET":         "target_blocked",
		"http://169.254.169.254/TESTTESTTESTSECRET":     "target_blocked",
		"http://[fd00:ec2::254]/TESTTESTTESTSECRET":     "target_blocked",
		"http://2130706433/TESTTESTTESTSECRET":          "validation_failed",
		"http://hé.example.test/TESTTESTTESTSECRET":     "validation_failed",
		"http://example.test:99999/TESTTESTTESTSECRET":  "validation_failed",
		"http://u:p@example.test/TESTTESTTESTSECRET":    "target_has_credentials",
		"http://example.test/\\u0000TESTTESTTESTSECRET": "validation_failed",
	} {
		rec := w.call(t, settingsPath, request{method: "PATCH", as: admin, body: `{"heartbeat_url":"` + url + `","max_hosts":7}`})
		if rec.Code != 422 || code(rec) != want || !strings.Contains(rec.Body.String(), `"heartbeat_url"`) || strings.Contains(rec.Body.String(), "SECRET") {
			t.Errorf("%s: %d %s, want %s", url, rec.Code, rec.Body, want)
		}
	}
	if stored := w.strings(t, "SELECT quote(heartbeat_url_enc) || ' ' || max_hosts FROM hub_settings"); stored[0] != "NULL 200" {
		t.Fatal(stored)
	}
	w.patch(t, admin, `{"heartbeat_url":"http://unknown.invalid/x"}`)
}

func TestFR_HUB_05_B4_07_TheStatusAndTheBannerFollowTheLastCall(t *testing.T) {
	w := newHubWorld(t)
	admin, viewer := w.people(t)
	url, _, _ := w.receiver(t)
	w.patch(t, admin, `{"heartbeat_url":"`+url+`"}`)
	read := func(as cred) (map[string]any, []any) {
		t.Helper()
		status := into[map[string]any](t, w.call(t, "/api/v1/hub/status", request{method: "GET", as: as}), 200)
		return status["heartbeat"].(map[string]any), status["warnings"].([]any)
	}
	failing := func() {
		w.metrics(t, `INSERT INTO metrics_meta (key, value, updated_at) VALUES ('heartbeat.last_ok', '1700000000', 1700000000),
			('heartbeat.last_error', 'timeout', 1700000060)`)
	}
	failing()
	beat, warnings := read(admin)
	if beat["configured"] != true || beat["last_ok_at"] != "2023-11-14T22:13:20Z" || beat["last_error"] != "timeout" ||
		beat["last_error_at"] != "2023-11-14T22:14:20Z" || !slices.Contains(warnings, any("heartbeat_failing")) {
		t.Fatal(beat, warnings)
	}
	if _, seen := read(viewer); len(seen) != 0 {
		t.Fatal(seen)
	}
	w.setPublicURL(t, "http://hub.example.test")
	w.exec(t, "UPDATE hub_settings SET heartbeat_needs_reentry = 1")
	cookie := admin
	if _, warnings = read(cookie); slices.Contains(warnings, any("heartbeat_failing")) {
		t.Fatal("the URL is not tried: ", warnings)
	}
	w.exec(t, "UPDATE hub_settings SET heartbeat_needs_reentry = 0")
	if _, warnings = read(cookie); !slices.Contains(warnings, any("heartbeat_failing")) || !slices.Contains(warnings, any("public_url_not_https")) {
		t.Fatal("two banners at once: ", warnings)
	}
	w.exec(t, "UPDATE hub_settings SET heartbeat_url_enc = NULL")
	if _, warnings = read(cookie); slices.Contains(warnings, any("heartbeat_failing")) {
		t.Fatal("removed: ", warnings)
	}
}

func TestFR_HUB_14_B4_07_AnAdminReadsWhyTheCallIsHeld(t *testing.T) {
	w := newHubWorld(t)
	admin, viewer := w.people(t)
	read := func(as cred) any {
		t.Helper()
		status := into[map[string]any](t, w.call(t, "/api/v1/hub/status", request{method: "GET", as: as}), 200)
		reason, sent := status["heartbeat"].(map[string]any)["skipped_reason"]
		if !sent {
			t.Fatal("the field is missing: ", status["heartbeat"])
		}
		return reason
	}
	w.held.Store("database_failing")
	if got := read(admin); got != nil {
		t.Fatal("no URL: ", got)
	}
	url, _, _ := w.receiver(t)
	w.patch(t, admin, `{"heartbeat_url":"`+url+`"}`)
	codes := contract.Components.Schemas["HubStatus"].Value.Properties["heartbeat"].Value.Properties["skipped_reason"].Value.Enum
	if len(codes) < 2 {
		t.Fatal("the contract lists no codes: ", codes)
	}
	for _, code := range codes {
		if code == nil {
			continue
		}
		w.held.Store(code)
		if got := read(admin); got != code {
			t.Fatal(got, code)
		}
		if got := read(viewer); got != nil {
			t.Fatal("a viewer reads ", got)
		}
	}
	w.held.Store("")
	if got := read(admin); got != nil {
		t.Fatal("calls are made: ", got)
	}
}

func TestFR_HUB_05_B4_07_ANewOrRemovedURLForgetsTheOldResult(t *testing.T) {
	w := newHubWorld(t)
	admin, _ := w.people(t)
	url, _, _ := w.receiver(t)
	for _, body := range []string{`{"heartbeat_url":"` + url + `"}`, `{"heartbeat_url":null}`} {
		w.metrics(t, `INSERT OR REPLACE INTO metrics_meta (key, value) VALUES ('heartbeat.last_ok', '1'), ('heartbeat.last_error', 'timeout')`)
		w.patch(t, admin, `{"max_hosts":9}`)
		if got := w.meta(t); got != 2 {
			t.Fatal("another setting forgot the result: ", got)
		}
		w.patch(t, admin, body)
		if got := w.meta(t); got != 0 {
			t.Fatal(body, got)
		}
		w.patch(t, admin, `{"max_hosts":200}`)
	}
}

func TestFR_HUB_05_AStuckMetricsWriterDoesNotHoldTheAnswerOfASavedURL(t *testing.T) {
	w := newHubWorld(t)
	admin, _ := w.people(t)
	release := w.holdMetrics(t)
	free := time.AfterFunc(20*time.Second, release)
	started := time.Now()
	w.patch(t, admin, `{"heartbeat_url":"http://unknown.invalid/x"}`)
	if took := time.Since(started); took > 15*time.Second {
		t.Error("the answer waited ", took)
	}
	if free.Stop() {
		release()
	}
}

func (w *hubWorld) holdMetrics(t *testing.T) (release func()) {
	t.Helper()
	held, let, done := make(chan struct{}), make(chan struct{}), make(chan error)
	go func() {
		done <- w.db.Metrics.Writer.Do(context.Background(), func(*sqlitex.Tx) error {
			close(held)
			<-let
			return nil
		})
	}()
	<-held
	return func() {
		close(let)
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
}

func (w *hubWorld) meta(t *testing.T) (n int) {
	t.Helper()
	if err := w.db.Metrics.Reader.Do(context.Background(), func(tx *sqlitex.Tx) error {
		return tx.QueryRow("SELECT count(*) FROM metrics_meta WHERE key GLOB 'heartbeat.*'").Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestFR_HUB_05_AnAdminRevokedWhileTheTestIsSentCallsNothing(t *testing.T) {
	w := newHubWorld(t)
	admin, _ := w.people(t)
	url, calls, _ := w.receiver(t)
	w.patch(t, admin, `{"heartbeat_url":"`+url+`"}`)
	p, err := w.auth.Session(t.Context(), admin.cookie)
	if err != nil {
		t.Fatal(err)
	}
	w.exec(t, "DELETE FROM sessions")
	handler := HubHandlers(w.db, w.auth, w.key, testkit.Guard(), nil, nil, w.clock, slog.New(slog.DiscardHandler))["testHeartbeat"]
	rec := httptest.NewRecorder()
	ctx := w.auth.Guard(context.WithValue(t.Context(), principalKey{}, p), p, "testHeartbeat", true, auth.Client{})
	handler.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, "POST", heartbeatTest, nil))
	if rec.Code != 401 || calls.Load() != 0 {
		t.Fatal(rec.Code, rec.Body, calls.Load())
	}
}

func TestFR_HUB_05_ATestIsAuditedAlthoughTheBrowserLeft(t *testing.T) {
	w := newHubWorld(t)
	admin, _ := w.people(t)
	ctx, leave := context.WithCancel(t.Context())
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { leave() }))
	t.Cleanup(server.Close)
	w.patch(t, admin, `{"heartbeat_url":"`+server.URL+`"}`)
	p, err := w.auth.Session(t.Context(), admin.cookie)
	if err != nil {
		t.Fatal(err)
	}
	handler := HubHandlers(w.db, w.auth, w.key, testkit.Guard(), nil, nil, w.clock, slog.New(slog.DiscardHandler))["testHeartbeat"]
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(context.WithValue(ctx, principalKey{}, p), "POST", heartbeatTest, nil))
	if n := w.strings(t, "SELECT count(*) || '' FROM audit_events WHERE action = 'hub.heartbeat_test'")[0]; n != "1" {
		t.Fatal(n)
	}
}

func TestFR_HUB_05_B4_07_TheOldResultIsForgottenAlthoughTheBrowserLeft(t *testing.T) {
	w := newHubWorld(t)
	admin, _ := w.people(t)
	url, _, _ := w.receiver(t)
	w.metrics(t, `INSERT INTO metrics_meta (key, value) VALUES ('heartbeat.last_error', 'timeout')`)
	p, err := w.auth.Session(t.Context(), admin.cookie)
	if err != nil {
		t.Fatal(err)
	}
	ctx, leave := context.WithCancel(context.WithValue(t.Context(), principalKey{}, p))
	handler := HubHandlers(w.db, w.auth, w.key, testkit.Guard(), nil, nil, w.clock, slog.New(slog.DiscardHandler))["updateHubSettings"]
	release := w.holdMetrics(t)
	done := make(chan struct{})
	go func() {
		defer close(done)
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, "PATCH", settingsPath, strings.NewReader(`{"heartbeat_url":"`+url+`"}`)))
	}()
	for end := time.Now().Add(10 * time.Second); w.strings(t, "SELECT quote(heartbeat_url_enc) FROM hub_settings")[0] == "NULL"; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("not saved")
		}
	}
	leave()
	time.Sleep(100 * time.Millisecond)
	release()
	<-done
	if n := w.meta(t); n != 0 {
		t.Fatal("the result of the previous URL stays: ", n)
	}
}

type whileResolving struct {
	outbound
	meanwhile func()
}

func (g whileResolving) CheckURL(ctx context.Context, url string) error {
	g.meanwhile()
	return g.outbound.CheckURL(ctx, url)
}

func TestFR_HUB_05_AnAdminRevokedWhileTheTargetIsCheckedSavesNothing(t *testing.T) {
	w := newHubWorld(t)
	admin, _ := w.people(t)
	p, err := w.auth.Session(t.Context(), admin.cookie)
	if err != nil {
		t.Fatal(err)
	}
	guard := whileResolving{testkit.Guard(), func() { w.exec(t, "DELETE FROM sessions WHERE user_id = ?", p.User.ID) }}
	handler := HubHandlers(w.db, w.auth, w.key, guard, nil, nil, w.clock, slog.New(slog.DiscardHandler))["updateHubSettings"]
	rec := httptest.NewRecorder()
	ctx := w.auth.Guard(context.WithValue(t.Context(), principalKey{}, p), p, "updateHubSettings", true, auth.Client{})
	r := httptest.NewRequestWithContext(ctx, "PATCH", settingsPath, strings.NewReader(`{"heartbeat_url":"https://hc.example.test/x"}`))
	handler.ServeHTTP(rec, r)
	if rec.Code != 401 || w.strings(t, "SELECT quote(heartbeat_url_enc) FROM hub_settings")[0] != "NULL" {
		t.Fatal(rec.Code, rec.Body)
	}
}

func TestFR_HUB_14_B4_07_TheStatusStillSaysWhyWhenMetricsCannotBeRead(t *testing.T) {
	w := newHubWorld(t)
	admin, _ := w.people(t)
	url, _, _ := w.receiver(t)
	w.patch(t, admin, `{"heartbeat_url":"`+url+`"}`)
	w.held.Store("database_failing")
	var file string
	if err := w.db.Metrics.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
		return tx.QueryRow("SELECT file FROM pragma_database_list WHERE name = 'main'").Scan(&file)
	}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{file, file + "-wal"} {
		info, err := os.Stat(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, bytes.Repeat([]byte{0xA5}, int(info.Size())), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.db.Metrics.Reader.Do(context.Background(), func(tx *sqlitex.Tx) error {
		var n int
		return tx.QueryRow("SELECT count(*) FROM metrics_meta").Scan(&n)
	}); err == nil {
		t.Fatal("metrics.db is still readable, the test damages nothing")
	}
	status := into[map[string]any](t, w.call(t, "/api/v1/hub/status", request{method: "GET", as: admin}), 200)
	beat := status["heartbeat"].(map[string]any)
	if beat["skipped_reason"] != "database_failing" || beat["configured"] != true || beat["last_ok_at"] != nil {
		t.Fatal(beat)
	}
}
