package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/netguard"
	"github.com/18cygnus/hostwatch/internal/notify"
	"github.com/18cygnus/hostwatch/internal/secrets"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

type pushed struct {
	path, title, priority, auth, body string
}

type phone struct {
	*httptest.Server
	mu     sync.Mutex
	got    []pushed
	status int
	during func()
}

func newPhone(t *testing.T) *phone {
	t.Helper()
	p := &phone{status: 200}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		p.mu.Lock()
		p.got = append(p.got, pushed{r.URL.Path, r.Header.Get("Title"), r.Header.Get("Priority"), r.Header.Get("Authorization"), string(body)})
		status, during := p.status, p.during
		p.mu.Unlock()
		if during != nil {
			during()
		}
		w.WriteHeader(status)
		io.WriteString(w, "body-from-the-receiver")
	}))
	t.Cleanup(p.Close)
	return p
}

func (p *phone) answer(status int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.status = status
}

func (p *phone) received() []pushed {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := p.got
	p.got = nil
	return out
}

type channelWorld struct {
	*ruleWorld
	key     secrets.Key
	phone   *phone
	retried atomic.Int32
}

func newChannelWorld(t *testing.T, guard outbound) *channelWorld {
	t.Helper()
	w := &channelWorld{ruleWorld: &ruleWorld{fleet: newFleet(t)}, phone: newPhone(t)}
	var err error
	if w.key, err = secrets.Create(t.Context(), t.TempDir()); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(lockedWriter{w.logs, make(chan struct{}, 1)}, &slog.HandlerOptions{Level: slog.LevelDebug}))
	handlers := AccountHandlers(w.auth, w.clock, log)
	maps.Copy(handlers, RuleHandlers(w.db, w.publish, w.engine, w.clock, log))
	maps.Copy(handlers, HubHandlers(w.db, w.auth, w.key, testkit.Guard(), func() string { return "" }, func() bool { return false }, w.clock, log))
	maps.Copy(handlers, ChannelHandlers(w.db, w.key, guard, w.publish, func() { w.retried.Add(1) }, w.clock, log))
	production := maps.Clone(classes)
	for name, class := range production {
		class.burst = 1 << 20
		classes[name] = class
	}
	w.handler = w.serve(log, handlers)
	maps.Copy(classes, production)
	return w
}

func (w *channelWorld) new(t *testing.T, body string) channelView {
	t.Helper()
	return into[channelView](t, w.send(t, "POST", "/api/v1/channels", "", body, 201), 201)
}

func (w *channelWorld) ntfy(t *testing.T, name, extra, urgencies string) channelView {
	t.Helper()
	return w.new(t, fmt.Sprintf(`{"name":%q,"type":"ntfy","default_urgencies":%s,"config":{"base_url":%q%s}}`, name, urgencies, w.phone.URL, extra))
}

func (w *channelWorld) edit(t *testing.T, id, body string, status int) channelView {
	t.Helper()
	rec := w.send(t, "PATCH", "/api/v1/channels/{channel_id}", "/api/v1/channels/"+id, body, status)
	var out channelView
	if status == 200 {
		out = into[channelView](t, rec, 200)
	}
	return out
}

func (w *channelWorld) show(t *testing.T, id string, as cred) channelView {
	t.Helper()
	return into[channelView](t, w.get(t, "/api/v1/channels/{channel_id}", "/api/v1/channels/"+id, as), 200)
}

func (w *channelWorld) press(t *testing.T, id string, as cred) *httptest.ResponseRecorder {
	t.Helper()
	return w.call(t, "/api/v1/channels/{channel_id}/test", request{method: "POST", url: "/api/v1/channels/" + id + "/test", as: as})
}

func (w *channelWorld) tested(t *testing.T, id string) testResult {
	t.Helper()
	w.clock.Advance(time.Minute)
	return into[testResult](t, w.press(t, id, w.admin), 200)
}

func (w *channelWorld) stored(t *testing.T, id string) notify.Ntfy {
	t.Helper()
	var blob []byte
	var keyID string
	if err := w.db.Hostwatch.Reader.Do(t.Context(), func(tx *sqlitex.Tx) error {
		return tx.QueryRow("SELECT config_enc, key_id FROM notification_channels WHERE id = ?", id).Scan(&blob, &keyID)
	}); err != nil {
		t.Fatal(err)
	}
	plain, err := w.key.Open(secrets.ChannelConfig(id), blob)
	if err != nil || keyID != w.key.ID() {
		t.Fatal(err, keyID)
	}
	var out notify.Ntfy
	if err := json.Unmarshal(plain, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func (w *channelWorld) rows(t *testing.T) []string {
	t.Helper()
	return append(w.strings(t, `SELECT id || name || hex(config_enc) || enabled || default_urgencies || updated_at FROM notification_channels ORDER BY id`),
		w.strings(t, "SELECT rule_id || channel_id FROM alert_rule_channels ORDER BY 1")...)
}

func (w *channelWorld) refusal(t *testing.T, method, id, body string, as cred) string {
	t.Helper()
	path, url := "/api/v1/channels", ""
	if id != "" {
		path, url = "/api/v1/channels/{channel_id}", "/api/v1/channels/"+id
	}
	before := w.rows(t)
	w.clock.Advance(time.Second)
	rec := w.call(t, path, request{method: method, url: url, body: body, as: as})
	var problem struct {
		Code   string
		Errors []struct{ Field string }
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
		t.Fatal(method, body, rec.Code, rec.Body)
	}
	got := fmt.Sprint(rec.Code, " ", problem.Code)
	for _, e := range problem.Errors {
		got += " " + e.Field
	}
	if after := w.rows(t); !slices.Equal(before, after) {
		t.Errorf("%s %s changed rows", method, body)
	}
	return got
}

func TestFR_NOTIF_01_1_2_3_NtfyIsCreatedWithItsFieldsAndARandomTopic(t *testing.T) {
	w := newChannelWorld(t, testkit.Guard())
	full := w.ntfy(t, "phone", `,"topic":"hostwatch-TOPICVALUE","access_token":"tk_TOKENVALUE12"`, `["wake"]`)
	if full.Type != "ntfy" || !full.Enabled || full.NeedsReentry || full.RevealedTopic != "hostwatch-TOPICVALUE" ||
		!strings.HasPrefix(w.phone.URL, "http://"+full.Summary) || full.Config["base_url"] != w.phone.URL || len(full.Config) != 1 ||
		full.SecretHints["topic"] != "ALUE" || full.SecretHints["access_token"] != "UE12" || !slices.Equal(full.DefaultUrgencies, []string{"wake"}) {
		t.Error(asText(full))
	}
	one := w.ntfy(t, "random", "", "[]")
	two := w.ntfy(t, "random 2", `,"topic":""`, "[]")
	if len(one.RevealedTopic) != 16 || one.RevealedTopic == two.RevealedTopic || w.stored(t, one.ID).Topic != one.RevealedTopic ||
		one.SecretHints["topic"] != one.RevealedTopic[12:] || len(one.SecretHints) != 1 {
		t.Error(asText(one), asText(two))
	}
	short := w.ntfy(t, "short", `,"topic":"abcdefg"`, "[]")
	if hint, ok := short.SecretHints["topic"]; !ok || hint != "" {
		t.Error("a short secret is shown whole", asText(short.SecretHints))
	}
	defaults := w.new(t, `{"name":"public","type":"ntfy","enabled":false,"config":{}}`)
	if defaults.Summary != "ntfy.sh" || defaults.Config["base_url"] != "https://ntfy.sh" || defaults.Enabled {
		t.Error(asText(defaults))
	}
	for body, want := range map[string]string{
		`{"type":"ntfy","config":{}}`:                   "422 validation_failed name",
		`{"name":"x","config":{}}`:                      "422 validation_failed type",
		`{"name":"x","type":"ntfy"}`:                    "422 validation_failed config",
		`{}`:                                            "422 validation_failed name type config",
		`{"name":"x","type":"email","config":{}}`:       "422 validation_failed type",
		`{"name":"","type":"ntfy","config":{}}`:         "422 validation_failed name",
		`{"name":"a\u0000b","type":"ntfy","config":{}}`: "422 validation_failed name",
		`{"name":"` + strings.Repeat("é", 101) + `","type":"ntfy","config":{}}`:        "422 validation_failed name",
		`{"name":"x","type":"ntfy","config":{},"default_urgencies":["log"]}`:           "422 validation_failed default_urgencies",
		`{"name":"x","type":"ntfy","config":{},"default_urgencies":["wake","wake"]}`:   "422 validation_failed default_urgencies",
		`{"name":"x","type":"ntfy","config":{},"default_urgencies":null}`:              "400 bad_request",
		`{"name":"x","type":"ntfy","config":{},"enabled":null}`:                        "400 bad_request",
		`{"name":"x","type":"ntfy","config":null}`:                                     "400 bad_request",
		`{"name":"x","type":"ntfy","config":"a"}`:                                      "400 bad_request",
		`{"name":"x","type":"ntfy","config":{"url":"a"}}`:                              "400 bad_request",
		`{"name":"x","type":"ntfy","config":{"topic":5}}`:                              "400 bad_request",
		`{"name":"x","type":"ntfy","config":{"topic":"a","topic":"b"}}`:                "400 bad_request",
		`{"name":"x","type":"ntfy","config":{},"id":"chn_00000000000000000000000000"}`: "400 bad_request",
		`{"name":"x","type":"ntfy","config":{"topic":"a b"}}`:                          "422 invalid_config config.topic",
		`{"name":"x","type":"ntfy","config":{"topic":"a\nb"}}`:                         "422 invalid_config config.topic",
		`{"name":"x","type":"ntfy","config":{"access_token":"a b"}}`:                   "422 invalid_config config.access_token",
		`{"name":"x","type":"ntfy","config":{"access_token":"a\nX-Evil: 1"}}`:          "422 invalid_config config.access_token",
		`{"name":"x","type":"ntfy","config":{"base_url":"ftp://ntfy.example"}}`:        "422 invalid_config config.base_url",
		`{"name":"x","type":"ntfy","config":{"base_url":"http://ntfy.example/?a=1"}}`:  "422 invalid_config config.base_url",
		`{"name":"x","type":"ntfy","config":{"base_url":"http://ntfy.example/a\n"}}`:   "422 invalid_config config.base_url",
		`{"name":"PHONE","type":"ntfy","config":{}}`:                                   "409 channel_name_taken",
	} {
		if got := w.refusal(t, "POST", "", body, w.admin); got != want {
			t.Errorf("%s: got %s, want %s", body, got, want)
		}
	}
}

func TestFR_NOTIF_02_1_2_3_6_SecretsAreSealedAndNeverReadBack(t *testing.T) {
	w := newChannelWorld(t, testkit.Guard())
	created := w.ntfy(t, "phone", `,"topic":"hostwatch-TOPICVALUE","access_token":"tk_TOKENVALUE12"`, "[]")
	if got := w.stored(t, created.ID); got.Topic != "hostwatch-TOPICVALUE" || got.AccessToken != "tk_TOKENVALUE12" || got.BaseURL != w.phone.URL {
		t.Error(asText(got))
	}
	shown := w.show(t, created.ID, w.admin)
	if shown.RevealedTopic != "" || shown.Config["base_url"] != w.phone.URL || shown.SecretHints["topic"] != "ALUE" {
		t.Error(asText(shown))
	}
	seen := w.show(t, created.ID, w.viewer)
	if seen.Config != nil || seen.SecretHints != nil || seen.Name != "phone" || seen.Type != "ntfy" || seen.Summary == "" {
		t.Error("viewer", asText(seen))
	}
	list := into[listPage[channelView]](t, w.get(t, "/api/v1/channels", "", w.viewer), 200)
	if len(list.Items) != 1 || list.Items[0].Config != nil || list.Items[0].SecretHints != nil {
		t.Error("viewer list", asText(list))
	}

	renamed := w.edit(t, created.ID, `{"name":"mine","config":{"topic":"hostwatch-SECONDTOPIC"}}`, 200)
	if got := w.stored(t, created.ID); got.AccessToken != "tk_TOKENVALUE12" || got.Topic != "hostwatch-SECONDTOPIC" || renamed.RevealedTopic != "hostwatch-SECONDTOPIC" {
		t.Error("an omitted secret was lost", asText(got), renamed.RevealedTopic)
	}
	before := w.rows(t)
	for _, same := range []string{`{}`, `{"name":"mine"}`, `{"config":{}}`, `{"config":{"topic":"hostwatch-SECONDTOPIC","base_url":"` + w.phone.URL + `/"}}`,
		`{"enabled":true,"default_urgencies":[]}`} {
		if got := w.edit(t, created.ID, same, 200); got.RevealedTopic != "" {
			t.Error(same, "revealed an unchanged topic")
		}
	}
	if !slices.Equal(before, w.rows(t)) {
		t.Error("a patch that changes nothing wrote")
	}
	cleared := w.edit(t, created.ID, `{"config":{"access_token":null}}`, 200)
	if got := w.stored(t, created.ID); got.AccessToken != "" || cleared.RevealedTopic != "" || len(cleared.SecretHints) != 1 {
		t.Error(asText(got), asText(cleared))
	}
	for body, want := range map[string]string{
		`{"type":"webhook"}`:         "400 bad_request",
		`{"name":null}`:              "400 bad_request",
		`{"name":""}`:                "422 validation_failed name",
		`{"config":{"topic":""}}`:    "422 invalid_config config.topic",
		`{"config":{"topic":null}}`:  "422 invalid_config config.topic",
		`{"config":{"chat_id":"1"}}`: "400 bad_request",
		`{"config":[]}`:              "400 bad_request",
	} {
		if got := w.refusal(t, "PATCH", created.ID, body, w.admin); got != want {
			t.Errorf("%s: got %s, want %s", body, got, want)
		}
	}
	other := w.ntfy(t, "second", "", "[]")
	if got := w.refusal(t, "PATCH", other.ID, `{"name":"Mine"}`, w.admin); got != "409 channel_name_taken" {
		t.Error(got)
	}
	w.clock.Advance(time.Second)
	if rec := w.call(t, "/api/v1/channels/{channel_id}", request{method: "PATCH", url: "/api/v1/channels/" + other.ID, body: `{"name":"Mine"}`, as: w.admin}); !strings.Contains(rec.Body.String(), `"detail":"Another channel has this name."`) {
		t.Error(rec.Body)
	}
	for _, body := range []string{`{"name":"x"}`, `{"config":{"topic":"a"}}`} {
		if got := w.refusal(t, "PATCH", "chn_00000000000000000000000000", body, w.admin); got != "404 not_found" {
			t.Error(body, got)
		}
	}
}

func TestFR_NOTIF_02_5_L5_3_ANewAddressNeedsTheSecretsAgain(t *testing.T) {
	w := newChannelWorld(t, testkit.Guard())
	elsewhere := newPhone(t)
	both := w.ntfy(t, "both", `,"topic":"hostwatch-TOPICVALUE","access_token":"tk_TOKENVALUE12"`, "[]")
	open := w.ntfy(t, "open", `,"topic":"hostwatch-OPENTOPIC"`, "[]")
	move := func(id, more string) string {
		return w.refusal(t, "PATCH", id, `{"config":{"base_url":"`+elsewhere.URL+`"`+more+`}}`, w.admin)
	}
	for more, want := range map[string]string{
		"":                                  "422 secret_required config.access_token config.topic",
		`,"topic":"hostwatch-NEW"`:          "422 secret_required config.access_token",
		`,"access_token":"tk_NEWTOKEN1234"`: "422 secret_required config.topic",
	} {
		if got := move(both.ID, more); got != want {
			t.Errorf("%s: %s", more, got)
		}
	}
	if got := move(open.ID, ""); got != "422 secret_required config.topic" {
		t.Error(got)
	}
	if got := w.refusal(t, "PATCH", both.ID, `{"config":{"base_url":null}}`, w.admin); !strings.HasPrefix(got, "422 secret_required") {
		t.Error("the default address got the old secrets", got)
	}
	w.tested(t, both.ID)
	if len(elsewhere.received()) != 0 || len(w.phone.received()) != 1 {
		t.Error("a refused change sent something")
	}
	moved := w.edit(t, both.ID, `{"config":{"base_url":"`+elsewhere.URL+`","topic":"hostwatch-TOPICVALUE","access_token":""}}`, 200)
	if got := w.stored(t, both.ID); got.BaseURL != elsewhere.URL || got.AccessToken != "" || moved.RevealedTopic != "" {
		t.Error(asText(got), moved.RevealedTopic)
	}
	w.tested(t, both.ID)
	if got := elsewhere.received(); len(got) != 1 || got[0].auth != "" {
		t.Error(asText(got))
	}
}

func TestFR_NOTIF_03_1_2_3_4_SendTestSaysWhatHappened(t *testing.T) {
	w := newChannelWorld(t, testkit.Guard())
	channel := w.ntfy(t, "phone", `,"topic":"hostwatch-TOPICVALUE"`, "[]")
	w.published()
	ok := w.tested(t, channel.ID)
	if !ok.OK || ok.Error != nil || ok.HTTPStatus == nil || *ok.HTTPStatus != 200 {
		t.Fatal(asText(ok))
	}
	got := w.phone.received()
	if len(got) != 1 || got[0].path != "/hostwatch-TOPICVALUE" || got[0].title != "hostwatch test: phone" || got[0].priority != "3" ||
		got[0].body != "This is a test. Nothing is wrong.\n"+hubURL {
		t.Fatalf("%+v", got)
	}
	if events := w.published(); !slices.Equal(events, []string{"hub.status_changed {}"}) {
		t.Error(events)
	}
	shown := w.show(t, channel.ID, w.viewer)
	if shown.LastTestAt == nil || !shown.LastTestAt.Equal(ok.TestedAt) || shown.LastTestOK == nil || !*shown.LastTestOK ||
		shown.LastSuccessAt == nil || shown.LastError != nil || shown.LastErrorAt != nil {
		t.Error(asText(shown))
	}
	for _, step := range []struct {
		status int
		error  string
	}{{500, "http_5xx (500)"}, {403, "http_4xx (403)"}, {307, "http_3xx (307)"}} {
		w.phone.answer(step.status)
		failed := w.tested(t, channel.ID)
		if failed.OK || failed.Error == nil || *failed.Error != step.error || *failed.HTTPStatus != step.status {
			t.Error(asText(failed))
		}
		shown = w.show(t, channel.ID, w.admin)
		if *shown.LastTestOK || shown.LastError == nil || *shown.LastError != step.error || !shown.LastErrorAt.Equal(failed.TestedAt) ||
			!shown.LastTestAt.Equal(failed.TestedAt) || !shown.LastSuccessAt.Equal(ok.TestedAt) {
			t.Error(asText(shown))
		}
	}
	w.phone.answer(200)
	w.tested(t, channel.ID)
	if shown = w.show(t, channel.ID, w.admin); shown.LastError != nil || shown.LastErrorAt != nil {
		t.Error("a success keeps the old error", asText(shown))
	}
	w.phone.Close()
	if dead := w.tested(t, channel.ID); dead.OK || *dead.Error != "connect_failed" || dead.HTTPStatus != nil {
		t.Error(asText(dead))
	}
	audit := w.strings(t, `SELECT meta_json FROM audit_events WHERE action = 'channel.test' AND target_id = '`+channel.ID+`' ORDER BY rowid`)
	if len(audit) != 6 || audit[0] != `{"error":"","ok":true}` || audit[1] != `{"error":"http_5xx (500)","ok":false}` {
		t.Error(audit)
	}
	w.clock.Advance(time.Minute)
	if rec := w.press(t, channel.ID, w.viewer); rec.Code != 403 {
		t.Error("viewer", rec.Code)
	}
	if rec := w.press(t, channel.ID, w.tokenFor(t, w.admin, "write")); rec.Code != 200 {
		t.Error("write token", rec.Code, rec.Body)
	}
	w.edit(t, channel.ID, `{"enabled":false}`, 200)
	if rec := w.press(t, channel.ID, w.admin); rec.Code != 409 || code(rec) != "channel_disabled" {
		t.Error(rec.Code, rec.Body)
	}
	if rec := w.press(t, "chn_00000000000000000000000000", w.admin); rec.Code != 404 {
		t.Error(rec.Code, rec.Body)
	}
}

func (w *channelWorld) status(t *testing.T) (out struct{ Warnings []string }) {
	t.Helper()
	return into[struct{ Warnings []string }](t, w.fleet.get(t, "/api/v1/hub/status", "", w.admin), 200)
}

func TestFR_ALERT_12_NOTIF_06_SendTestUsesTheLoudestUrgencyTheChannelServes(t *testing.T) {
	w := newChannelWorld(t, testkit.Guard())
	byDefault := w.ntfy(t, "default", "", `["today","wake"]`)
	w.tested(t, byDefault.ID)
	byRule := w.ntfy(t, "bound", "", "[]")
	w.patchRule(t, ruleOffline, `{"channel_ids":["`+byRule.ID+`"]}`, 200)
	w.tested(t, byRule.ID)
	today := w.ntfy(t, "today", "", `["today"]`)
	w.tested(t, today.ID)
	var got []string
	for _, p := range w.phone.received() {
		got = append(got, p.priority)
	}
	if !slices.Equal(got, []string{"5", "5", "3"}) {
		t.Error(got)
	}
}

func (w *channelWorld) while(t *testing.T, ctx context.Context, id string, during func()) *httptest.ResponseRecorder {
	t.Helper()
	arrived, released := make(chan struct{}), make(chan struct{})
	w.phone.mu.Lock()
	w.phone.during = func() {
		close(arrived)
		<-released
	}
	w.phone.mu.Unlock()
	req := httptest.NewRequestWithContext(ctx, "POST", "/api/v1/channels/"+id+"/test", nil)
	req.Header.Set("Origin", hubURL)
	req.Header.Set("X-CSRF-Token", w.admin.csrf)
	req.AddCookie(&http.Cookie{Name: "hw_session", Value: w.admin.cookie})
	rec, done := httptest.NewRecorder(), make(chan struct{})
	go func() {
		defer close(done)
		w.handler.ServeHTTP(rec, req)
	}()
	<-arrived
	w.phone.mu.Lock()
	w.phone.during = nil
	w.phone.mu.Unlock()
	during()
	close(released)
	<-done
	return rec
}

func TestFR_NOTIF_03_ASendTestIsRecordedWhenTheAdminLeavesThePage(t *testing.T) {
	w := newChannelWorld(t, testkit.Guard())
	channel := w.ntfy(t, "phone", "", "[]")
	ctx, leave := context.WithCancel(t.Context())
	w.while(t, ctx, channel.ID, leave)
	shown := w.show(t, channel.ID, w.admin)
	if shown.LastTestOK == nil || !*shown.LastTestOK || len(w.phone.received()) != 1 ||
		len(w.strings(t, "SELECT id FROM audit_events WHERE action = 'channel.test'")) != 1 {
		t.Error(asText(shown), w.logs.String())
	}
}

func TestFR_NOTIF_03_TheResultOfTheOldConfigIsNotPutOnTheNewOne(t *testing.T) {
	w := newChannelWorld(t, testkit.Guard())
	channel := w.ntfy(t, "phone", `,"topic":"hostwatch-TOPICVALUE"`, "[]")
	rec := w.while(t, t.Context(), channel.ID, func() {
		w.edit(t, channel.ID, `{"config":{"base_url":"http://192.0.2.9","topic":"hostwatch-TOPICVALUE"}}`, 200)
	})
	if result := into[testResult](t, rec, 200); !result.OK {
		t.Error("the answer is about what was sent", asText(result))
	}
	if shown := w.show(t, channel.ID, w.admin); shown.LastTestOK != nil || shown.LastTestAt != nil || shown.LastSuccessAt != nil {
		t.Error(asText(shown))
	}
}

func TestFR_NOTIF_09_ANewDestinationOrSecretForgetsTheOldResults(t *testing.T) {
	w := newChannelWorld(t, testkit.Guard())
	channel := w.ntfy(t, "phone", `,"topic":"hostwatch-TOPICVALUE"`, "[]")
	to := w.phone.URL
	for i, patch := range []string{
		`{"config":{"base_url":"http://192.0.2.9","topic":"hostwatch-TOPICVALUE","access_token":"tk_TESTTESTTEST"}}`,
		`{"config":{"topic":"hostwatch-SECONDTOPIC"}}`,
		`{"config":{"access_token":"tk_TESTTESTTEST"}}`,
	} {
		for _, status := range []int{200, 500} {
			w.edit(t, channel.ID, `{"config":{"base_url":"`+to+`","topic":"hostwatch-TOPICVALUE","access_token":"tk_STARTSTARTST`+strconv.Itoa(i)+`"}}`, 200)
			w.phone.answer(status)
			w.tested(t, channel.ID)
			for _, kept := range []string{`{"name":"phone"}`, `{"enabled":false}`, `{"enabled":true}`, `{"config":{}}`} {
				if shown := w.edit(t, channel.ID, kept, 200); shown.LastTestOK == nil || shown.LastTestAt == nil || (shown.LastError == nil) != (status == 200) {
					t.Fatal(kept, "keeps the results:", asText(shown))
				}
			}
			before := w.show(t, channel.ID, w.admin)
			shown := w.edit(t, channel.ID, patch, 200)
			if shown.LastTestOK != nil || shown.LastTestAt != nil || shown.LastError != nil || shown.LastErrorAt != nil {
				t.Error(patch, status, asText(shown))
			}
			if (before.LastSuccessAt == nil) != (shown.LastSuccessAt == nil) {
				t.Error("the last success is history and stays", asText(shown))
			}
		}
	}
}

func TestL5_9_SendTestPressedTwentyTimesStopsAtFive(t *testing.T) {
	w := newChannelWorld(t, testkit.Guard())
	first, second := w.ntfy(t, "first", "", "[]"), w.ntfy(t, "second", "", "[]")
	codes := map[int]int{}
	var refused *httptest.ResponseRecorder
	for range 20 {
		rec := w.press(t, first.ID, w.admin)
		codes[rec.Code]++
		if rec.Code == 429 {
			refused = rec
		}
	}
	if codes[200] != 5 || codes[429] != 15 || len(w.phone.received()) != 5 {
		t.Fatal(codes)
	}
	if code(refused) != "rate_limited" || refused.Header().Get("Retry-After") != "12" || refused.Header().Get("RateLimit-Limit") != "5" ||
		!strings.Contains(refused.Body.String(), "This channel was just tested several times") {
		t.Error(refused.Header(), refused.Body)
	}
	if rec := w.press(t, second.ID, w.admin); rec.Code != 200 {
		t.Error("one channel's limit holds back another", rec.Code, rec.Body)
	}
	w.clock.Advance(12 * time.Second)
	if rec := w.press(t, first.ID, w.admin); rec.Code != 200 {
		t.Error(rec.Code, rec.Body)
	}
}

func TestFR_ALERT_11_1_2_DefaultForBindsTheRulesOfThatUrgency(t *testing.T) {
	w := newChannelWorld(t, testkit.Guard())
	bound := func(id string) []string {
		return w.strings(t, `SELECT r.urgency || ' ' || r.preset_key FROM alert_rule_channels a JOIN alert_rules r ON r.id = a.rule_id
			WHERE a.channel_id = '`+id+`' ORDER BY 1`)
	}
	w.published()
	wake := w.ntfy(t, "wake", "", `["wake"]`)
	wakeRules := []string{"wake check_failing", "wake disk_will_fill", "wake host_offline"}
	if got := bound(wake.ID); !slices.Equal(got, wakeRules) || wake.RuleCount != 3 {
		t.Error(got, wake.RuleCount)
	}
	if events := w.published(); !slices.Equal(events, []string{"hub.status_changed {}"}) {
		t.Error(events)
	}
	today := w.ntfy(t, "today", "", `["today"]`)
	todayRules := []string{"today backup_stale", "today disk_almost_full", "today ram_low", "today tls_expiring"}
	if got := bound(today.ID); !slices.Equal(got, todayRules) || !slices.Equal(bound(wake.ID), wakeRules) {
		t.Error(got)
	}
	if got := w.rule(t, ruleOffline).Channels; len(got) != 1 || got[0].ID != wake.ID {
		t.Error(asText(got))
	}
	created := w.createRule(t, `{"name":"new","kind":"host_offline"}`)
	if len(created.Channels) != 1 || created.Channels[0].ID != wake.ID {
		t.Error("the default is not pre-selected on a new rule", asText(created.Channels))
	}
	both := w.ntfy(t, "later", "", "[]")
	if got := bound(both.ID); len(got) != 0 {
		t.Error(got)
	}
	got := w.edit(t, both.ID, `{"default_urgencies":["today"]}`, 200)
	if !slices.Equal(bound(both.ID), todayRules) || got.RuleCount != 4 {
		t.Error(bound(both.ID), got.RuleCount)
	}
	w.patchRule(t, ruleDisk, `{"channel_ids":["`+today.ID+`"]}`, 200)
	w.edit(t, both.ID, `{"default_urgencies":["today"],"name":"again"}`, 200)
	if got := w.rule(t, ruleDisk).Channels; len(got) != 1 {
		t.Error("an unchanged default rebound a rule the admin had unbound", asText(got))
	}
	w.edit(t, both.ID, `{"default_urgencies":[]}`, 200)
	if len(bound(both.ID)) != 3 {
		t.Error("removing a default removed bindings", bound(both.ID))
	}
}

func TestFR_ALERT_11_3_L5_7_DeletingTheLastChannelWarnsAboutTheRulesLeftBehind(t *testing.T) {
	w := newChannelWorld(t, testkit.Guard())
	failing := func() bool { return slices.Contains(w.status(t).Warnings, "wake_channels_failing") }
	if failing() {
		t.Fatal("a new hub without a host warns")
	}
	w.enroll(t, w.invite(t, ""), "db-1")
	only := w.ntfy(t, "only", "", `["wake"]`)
	other := w.ntfy(t, "other", "", `["today"]`)
	w.patchRule(t, ruleDisk, `{"channel_ids":["`+only.ID+`","`+other.ID+`"]}`, 200)
	if failing() {
		t.Fatal("every wake rule has a healthy channel")
	}
	remove := func(id string) []string {
		rec := w.send(t, "DELETE", "/api/v1/channels/{channel_id}", "/api/v1/channels/"+id, "", 200)
		out := []string{}
		for _, r := range into[struct {
			Rules []struct {
				ID, Name, Urgency string
				Left              bool `json:"left_without_channel"`
			} `json:"affected_rules"`
		}](t, rec, 200).Rules {
			out = append(out, fmt.Sprint(r.Urgency, " ", r.Name, " ", r.Left))
		}
		return out
	}
	w.published()
	want := []string{"today Disk almost full false", "wake Disk will fill true", "wake Host offline true", "wake Uptime check failing true"}
	if got := remove(only.ID); !slices.Equal(got, want) {
		t.Error(got)
	}
	if events := w.published(); !slices.Equal(events, []string{"hub.status_changed {}"}) {
		t.Error(events)
	}
	if !failing() || len(w.rule(t, ruleOffline).Channels) != 0 {
		t.Error("wake rules lost their last channel and nothing says so")
	}
	remove(other.ID)
	if got := w.strings(t, `SELECT meta_json FROM audit_events WHERE action = 'channel.delete' AND target_id = '`+only.ID+`'`); len(got) != 1 ||
		got[0] != `{"name":"only","rules_unbound":4,"type":"ntfy"}` {
		t.Error(got)
	}
	w.exec(t, "DELETE FROM audit_events WHERE target_type = 'channel'")
	if !failing() || len(w.strings(t, "SELECT rule_id FROM alert_rule_channels")) != 0 {
		t.Error("with no channel left the warning goes away")
	}
	w.ntfy(t, "gone", "", "[]")
	for _, id := range []string{other.ID, "chn_00000000000000000000000000"} {
		if got := w.refusal(t, "DELETE", id, "", w.admin); got != "404 not_found" {
			t.Error(got)
		}
	}
	w.ntfy(t, "back", "", `["wake"]`)
	if failing() {
		t.Error("the warning stays after a new default channel")
	}
}

func TestFR_ALERT_11_3_TheBannerNeedsAHostAndAWakeRuleWithoutAChannel(t *testing.T) {
	w := newChannelWorld(t, testkit.Guard())
	failing := func() bool { return slices.Contains(w.status(t).Warnings, "wake_channels_failing") }
	w.ntfy(t, "today", "", `["today"]`)
	if failing() {
		t.Error("a hub without a host has nothing to wake anyone about")
	}
	w.enroll(t, w.invite(t, ""), "db-1")
	if !failing() {
		t.Error("the wake rules have nowhere to go")
	}
	wake := w.ntfy(t, "wake", "", `["wake"]`)
	if failing() {
		t.Error("every wake rule has a channel")
	}
	for reason, want := range map[string]bool{"telegram_no_topic (400)": false, "telegram_topic_closed (400)": true, "http_5xx (500)": true} {
		w.exec(t, "UPDATE notification_channels SET last_error = ? WHERE id = ?", reason, wake.ID)
		if failing() != want {
			t.Error(reason, "warns:", !want)
		}
	}
}

func TestFR_HUB_04_L5_6_AChannelSealedWithALostKeyNeedsReentryAndTheOthersWork(t *testing.T) {
	w := newChannelWorld(t, testkit.Guard())
	lost := w.ntfy(t, "lost", `,"topic":"hostwatch-TOPICVALUE"`, "[]")
	fine := w.ntfy(t, "fine", "", "[]")
	other, err := secrets.Create(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w.exec(t, "UPDATE notification_channels SET config_enc = ? WHERE id = ?",
		other.Seal(secrets.ChannelConfig(lost.ID), []byte(`{"base_url":"http://x","topic":"t"}`)), lost.ID)
	check := func() {
		t.Helper()
		if rec := w.press(t, lost.ID, w.admin); rec.Code != 409 || code(rec) != "secret_needs_reentry" {
			t.Error(rec.Code, rec.Body)
		}
		if got := w.show(t, lost.ID, w.admin); got.Config != nil {
			t.Error(asText(got))
		}
		if !w.tested(t, fine.ID).OK {
			t.Error("the other channel stopped working")
		}
	}
	check()
	w.exec(t, "UPDATE notification_channels SET needs_reentry = 1 WHERE id = ?", lost.ID)
	check()
	for body, want := range map[string]string{
		`{"config":{"base_url":"` + w.phone.URL + `"}}`: "422 secret_required config.topic",
		`{"config":{"access_token":"tk_x"}}`:            "422 secret_required config.base_url config.topic",
	} {
		if got := w.refusal(t, "PATCH", lost.ID, body, w.admin); got != want {
			t.Error(body, got)
		}
	}
	if renamed := w.edit(t, lost.ID, `{"name":"still lost"}`, 200); !renamed.NeedsReentry || renamed.SecretHints["topic"] != "ALUE" {
		t.Error(asText(renamed))
	}
	again := w.edit(t, lost.ID, `{"config":{"base_url":"`+w.phone.URL+`","topic":"hostwatch-AGAIN"}}`, 200)
	if again.NeedsReentry || again.RevealedTopic != "hostwatch-AGAIN" || !w.tested(t, lost.ID).OK || w.stored(t, lost.ID).Topic != "hostwatch-AGAIN" {
		t.Error(asText(again))
	}
}

func (w *channelWorld) lose(t *testing.T, id string) {
	t.Helper()
	other, err := secrets.Create(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w.exec(t, "UPDATE notification_channels SET config_enc = ? WHERE id = ?",
		other.Seal(secrets.ChannelConfig(id), []byte(`{"base_url":"http://x","topic":"t"}`)), id)
	if err := w.db.Hostwatch.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
		_, _, err := storeconfig.ScanSecrets(tx, w.key.ID())
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestFR_NOTIF_02_5_L5_3_ReentryNeedsTheAddressAndEverySecretItHad(t *testing.T) {
	w := newChannelWorld(t, testkit.Guard())
	private := w.ntfy(t, "private", `,"topic":"hostwatch-TOPICVALUE","access_token":"tk_PRIVATESERVERTOKEN"`, "[]")
	w.lose(t, private.ID)
	for body, want := range map[string]string{
		`{"config":{"topic":"hostwatch-TOPICVALUE","access_token":"tk_PRIVATESERVERTOKEN"}}`: "422 secret_required config.base_url",
		`{"config":{"base_url":"` + w.phone.URL + `"}}`:                                      "422 secret_required config.access_token config.topic",
		`{"config":{"base_url":"` + w.phone.URL + `","topic":"hostwatch-TOPICVALUE"}}`:       "422 secret_required config.access_token",
		`{"config":{}}`: "422 secret_required config.access_token config.base_url config.topic",
	} {
		if got := w.refusal(t, "PATCH", private.ID, body, w.admin); got != want {
			t.Errorf("%s: %s", body, got)
		}
	}
	again := w.edit(t, private.ID, `{"config":{"base_url":"`+w.phone.URL+`","topic":"hostwatch-TOPICVALUE","access_token":""}}`, 200)
	if got := w.stored(t, private.ID); got.BaseURL != w.phone.URL || got.AccessToken != "" || again.NeedsReentry {
		t.Error(asText(got))
	}
}

func TestFR_HUB_04_EnteringOrDeletingTheLastLostChannelClearsTheKeyState(t *testing.T) {
	w := newChannelWorld(t, testkit.Guard())
	first, second := w.ntfy(t, "first", "", "[]"), w.ntfy(t, "second", "", "[]")
	state := func() string {
		t.Helper()
		return into[struct {
			Secrets struct{ State string }
		}](t, w.fleet.get(t, "/api/v1/hub/status", "", w.admin), 200).Secrets.State
	}
	enter := func(id string) {
		t.Helper()
		w.edit(t, id, `{"config":{"base_url":"`+w.phone.URL+`","topic":"hostwatch-AGAIN"}}`, 200)
	}
	w.lose(t, first.ID)
	w.lose(t, second.ID)
	enter(first.ID)
	if got := state(); got != "mismatch" {
		t.Error("one channel is still lost", got)
	}
	w.send(t, "DELETE", "/api/v1/channels/{channel_id}", "/api/v1/channels/"+second.ID, "", 200)
	if got := state(); got != "ok" {
		t.Error("after deleting the last lost channel", got)
	}
	w.lose(t, first.ID)
	enter(first.ID)
	if got := state(); got != "ok" {
		t.Error("after entering the last lost channel again", got)
	}
	w.published()
	w.edit(t, first.ID, `{"default_urgencies":["wake"]}`, 200)
	if events := w.published(); !slices.Contains(events, "hub.status_changed {}") {
		t.Error("a change is not announced", events)
	}
}

type deadlines struct {
	*netguard.Guard
	send, resolve time.Duration
}

func (d *deadlines) Do(req *http.Request, o netguard.Options) (*http.Response, error) {
	until, _ := req.Context().Deadline()
	d.send = time.Until(until)
	return d.Guard.Do(req, o)
}

func (d *deadlines) CheckURL(ctx context.Context, url string) error {
	until, _ := ctx.Deadline()
	d.resolve = time.Until(until)
	return d.Guard.CheckURL(ctx, url)
}

func TestFR_NOTIF_03_10_ASendHasTenSecondsAndALookupFive(t *testing.T) {
	guard := &deadlines{Guard: testkit.Guard()}
	w := newChannelWorld(t, guard)
	channel := w.ntfy(t, "phone", "", "[]")
	w.tested(t, channel.ID)
	if guard.send > 10*time.Second || guard.send < 9*time.Second || guard.resolve > 5*time.Second || guard.resolve < 4*time.Second {
		t.Error(guard.send, guard.resolve)
	}
}

type goneTopic struct {
	*netguard.Guard
	left []time.Duration
}

func (g *goneTopic) CheckURL(context.Context, string) error { return nil }

func (g *goneTopic) Do(req *http.Request, _ netguard.Options) (*http.Response, error) {
	until, _ := req.Context().Deadline()
	g.left = append(g.left, time.Until(until))
	answer := func(status int, body string) (*http.Response, error) {
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	}
	if len(g.left) > 1 {
		return answer(200, `{"ok":true}`)
	}
	time.Sleep(1500 * time.Millisecond)
	return answer(400, `{"ok":false,"error_code":400,"description":"Bad Request: message thread not found"}`)
}

func TestFR_NOTIF_03_K3_04_TheSecondSendOfATestToAGoneTopicHasItsOwnTenSeconds(t *testing.T) {
	guard := &goneTopic{Guard: testkit.Guard()}
	w := newChannelWorld(t, guard)
	channel := w.new(t, `{"name":"group","type":"telegram","default_urgencies":[],"config":{"bot_token":"123456:TESTTESTTEST","chat_id":"-1001234","message_thread_id":"45"}}`)
	w.tested(t, channel.ID)
	if len(guard.left) != 2 || guard.left[1] < 9*time.Second || guard.left[1] > 10*time.Second {
		t.Error("time left for each send", guard.left)
	}
}

func TestFR_NOTIF_02_AnUpdateRecordsTheKeyAndTheRulesItBound(t *testing.T) {
	w := newChannelWorld(t, testkit.Guard())
	channel := w.ntfy(t, "phone", "", "[]")
	w.lose(t, channel.ID)
	w.exec(t, "UPDATE notification_channels SET key_id = 'stale' WHERE id = ?", channel.ID)
	w.edit(t, channel.ID, `{"default_urgencies":["today"],"config":{"base_url":"`+w.phone.URL+`","topic":"hostwatch-AGAIN"}}`, 200)
	if got := w.stored(t, channel.ID); got.Topic != "hostwatch-AGAIN" {
		t.Error(got)
	}
	if got := w.strings(t, "SELECT meta_json FROM audit_events WHERE action = 'channel.update'"); len(got) != 1 ||
		got[0] != `{"fields":["config","default_urgencies"],"rules_bound":4}` {
		t.Error(got)
	}
}

func TestFR_NOTIF_10_1_2_AC_SEC_09_AC_API_21_ForbiddenAddressesAreRefusedOnSave(t *testing.T) {
	private := false
	w := newChannelWorld(t, netguard.New(func() bool { return private }))
	existing := w.new(t, `{"name":"public","type":"ntfy","config":{"base_url":"http://192.0.2.1","topic":"hostwatch-TOPICVALUE"}}`)
	for base, want := range map[string]string{
		"http://127.0.0.1": "target_blocked", "http://[::1]": "target_blocked", "http://0.0.0.0": "target_blocked",
		"http://169.254.169.254": "target_blocked", "http://[::ffff:127.0.0.1]": "target_blocked", "http://2130706433": "invalid_config",
		"http://0x7f.1": "invalid_config", "http://192.168.1.300": "invalid_config", "http://localhost": "target_blocked", "http://10.0.0.5": "target_blocked",
		"http://192.168.1.1:8080/ntfy": "target_blocked",
		"http://user:pw@ntfy.example":  "target_has_credentials", "file:///etc/passwd": "invalid_config", "gopher://ntfy.example": "invalid_config",
	} {
		if got := w.refusal(t, "POST", "", `{"name":"x","type":"ntfy","config":{"base_url":"`+base+`"}}`, w.admin); got != "422 "+want+" config.base_url" {
			t.Error("POST", base, got)
		}
		body := `{"config":{"base_url":"` + base + `","topic":"hostwatch-TOPICVALUE"}}`
		if got := w.refusal(t, "PATCH", existing.ID, body, w.admin); got != "422 "+want+" config.base_url" {
			t.Error("PATCH", base, got)
		}
	}
	private = true
	w.new(t, `{"name":"lan","type":"ntfy","config":{"base_url":"http://10.0.0.5"}}`)
	if got := w.refusal(t, "POST", "", `{"name":"x","type":"ntfy","config":{"base_url":"http://169.254.169.254"}}`, w.admin); got != "422 target_blocked config.base_url" {
		t.Error(got)
	}
}

func TestFR_NOTIF_10_AC_SEC_09_AChannelSavedEarlierIsCheckedWhenTheHubConnects(t *testing.T) {
	private := true
	w := newChannelWorld(t, netguard.New(func() bool { return private }))
	channel := w.new(t, `{"name":"lan","type":"ntfy","config":{"base_url":"http://10.255.255.1"}}`)
	private = false
	got := w.tested(t, channel.ID)
	if got.OK || *got.Error != "blocked_target" {
		t.Error(asText(got))
	}
}

func TestFR_AUTH_07_S1_09_SessionRevokedWhileTheBodyIsSentChangesNoChannel(t *testing.T) {
	w := newChannelWorld(t, testkit.Guard())
	channel := w.ntfy(t, "phone", "", `["wake"]`)
	before := w.rows(t)
	used, err := w.auth.Session(t.Context(), w.admin.cookie)
	if err != nil {
		t.Fatal(err)
	}
	w.sessionFor(t, "ada@example.test", "admin")
	for _, attack := range []struct{ method, url, body string }{
		{"POST", "/api/v1/channels", `{"name":"late","type":"ntfy","default_urgencies":["wake"],"config":{"base_url":"` + w.phone.URL + `"}}`},
		{"PATCH", "/api/v1/channels/" + channel.ID, `{"enabled":false}`},
		{"POST", "/api/v1/channels/" + channel.ID + "/test", `{}`},
		{"DELETE", "/api/v1/channels/" + channel.ID, `{}`},
	} {
		w.exec(t, "UPDATE sessions SET revoked_at = NULL, revoked_reason = NULL")
		body := &whileReading{strings.NewReader(attack.body), func() {
			w.exec(t, "UPDATE sessions SET revoked_at = 1, revoked_reason = 'admin' WHERE id = ?", used.Session.ID)
		}}
		req := httptest.NewRequest(attack.method, attack.url, body)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", hubURL)
		req.Header.Set("X-CSRF-Token", w.admin.csrf)
		req.AddCookie(&http.Cookie{Name: "hw_session", Value: w.admin.cookie})
		rec := httptest.NewRecorder()
		w.handler.ServeHTTP(rec, req)
		if rec.Code != 401 || code(rec) != "unauthenticated" || !slices.Equal(before, w.rows(t)) || len(w.phone.received()) != 0 {
			t.Error(attack.method, attack.url, rec.Code, rec.Body)
		}
	}
}

func TestFR_NOTIF_01_AChannelChangeNeverWaitsForAReaderWhileItHoldsTheWriter(t *testing.T) {
	w := newChannelWorld(t, testkit.Guard())
	channel := w.ntfy(t, "phone", "", "[]")
	release, held := make(chan struct{}), make(chan struct{})
	var readers sync.WaitGroup
	body := &whileReading{strings.NewReader(`{"enabled":false}`), func() {
		for range 2 {
			readers.Go(func() {
				w.db.Hostwatch.Reader.Do(context.Background(), func(*sqlitex.Tx) error {
					held <- struct{}{}
					<-release
					return nil
				})
			})
			<-held
		}
	}}
	req := httptest.NewRequest("PATCH", "/api/v1/channels/"+channel.ID, body)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", hubURL)
	req.Header.Set("X-CSRF-Token", w.admin.csrf)
	req.AddCookie(&http.Cookie{Name: "hw_session", Value: w.admin.cookie})
	rec, done := httptest.NewRecorder(), make(chan struct{})
	go func() {
		defer close(done)
		w.handler.ServeHTTP(rec, req)
	}()
	select {
	case <-done:
		if rec.Code != 200 {
			t.Error(rec.Code, rec.Body)
		}
	case <-time.After(5 * time.Second):
		t.Error("the change waits for a reader while it holds the writer")
	}
	close(release)
	readers.Wait()
	<-done
}

func TestAC_SEC_08_AForgedHostChangesNeitherTheLinkInAMessageNorTheOriginCheck(t *testing.T) {
	w := newChannelWorld(t, testkit.Guard())
	id := w.ntfy(t, "phone", `,"topic":"TESTTOPIC"`, `["wake"]`).ID
	for origin, want := range map[string]int{hubURL: 200, "https://evil.example": 403} {
		w.clock.Advance(time.Minute)
		rec := w.call(t, "/api/v1/channels/{channel_id}/test", request{method: "POST", url: "/api/v1/channels/" + id + "/test", as: w.admin,
			header: map[string]string{"Origin": origin, "Host": "evil.example", "X-Forwarded-Host": "evil.example", "X-Forwarded-Proto": "https"}})
		if rec.Code != want {
			t.Error(origin, rec.Code, rec.Body)
		}
	}
	got := fmt.Sprintf("%+v", w.phone.received())
	if !strings.Contains(got, hubURL) || strings.Contains(got, "evil") {
		t.Fatal(got)
	}
}

func TestAC_SEC_06_AC_SEC_22_L5_2_NoSecretLeavesTheHub(t *testing.T) {
	w := newChannelWorld(t, testkit.Guard())
	secretValues := []string{"SECRETTOPICVALUE", "tk_SECRETTOKENVALUE", "SECRETNEWTOPIC", "tk_SECRETSECONDVALUE", "body-from-the-receiver"}
	created := w.ntfy(t, "phone", `,"topic":"SECRETTOPICVALUE","access_token":"tk_SECRETTOKENVALUE"`, `["wake"]`)
	w.phone.answer(500)
	w.tested(t, created.ID)
	w.edit(t, created.ID, `{"config":{"access_token":"tk_SECRETSECONDVALUE"}}`, 200)
	var seen []string
	for _, broken := range []string{"tk_SECRETTOKENVALUE\n", "tk_SECRET TOKENVALUE"} {
		body, _ := json.Marshal(map[string]any{"name": "x", "type": "ntfy", "config": map[string]string{"topic": broken, "access_token": broken}})
		rec := w.call(t, "/api/v1/channels", request{method: "POST", url: "/api/v1/channels", body: string(body), as: w.admin})
		seen = append(seen, rec.Body.String())
	}
	w.refusal(t, "PATCH", created.ID, `{"config":{"base_url":"http://192.0.2.9"}}`, w.admin)
	w.phone.Close()
	seen = append(seen, w.press(t, created.ID, w.admin).Body.String())
	w.edit(t, created.ID, `{"config":{"topic":"SECRETNEWTOPIC"},"name":"renamed"}`, 200)
	for _, as := range []cred{w.admin, w.viewer} {
		for _, path := range []string{"/api/v1/channels", "/api/v1/hub/status"} {
			seen = append(seen, w.fleet.get(t, path, "", as).Body.String())
		}
		seen = append(seen, w.fleet.get(t, "/api/v1/channels/{channel_id}", "/api/v1/channels/"+created.ID, as).Body.String())
	}
	seen = append(seen, w.fleet.get(t, "/api/v1/audit-events", "", w.admin).Body.String(), w.logs.String())
	seen = append(seen, w.published()...)
	seen = append(seen, w.strings(t, `SELECT coalesce(last_error, '') || summary || secret_hints_json || name FROM notification_channels
		UNION ALL SELECT meta_json FROM audit_events`)...)
	files, err := filepath.Glob(filepath.Join(w.dbDir, "hostwatch.db*"))
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	for _, name := range files {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		seen = append(seen, string(data))
	}
	for _, text := range seen {
		for _, secret := range secretValues {
			if strings.Contains(text, secret) {
				t.Errorf("%s in %.300s", secret, text)
			}
		}
	}
}

func TestFR_NOTIF_04_L7_9_ASuccessfulTestMovesTheWaitingMessagesOfTheChannelUp(t *testing.T) {
	w := newChannelWorld(t, testkit.Guard())
	channel := w.ntfy(t, "phone", `,"topic":"alerts"`, "[]")
	other := w.ntfy(t, "other", `,"topic":"other"`, "[]")
	enqueue := func(id string, attempts int) {
		if err := w.db.Metrics.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
			_, err := tx.Exec(`INSERT INTO notification_outbox (kind, channel_id, payload_json, attempts, next_attempt_at)
				VALUES ('digest', ?, '{}', ?, ?)`, id, attempts, w.clock.Now().Add(time.Hour).Unix())
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	enqueue(channel.ID, 2)
	enqueue(channel.ID, 0)
	enqueue(other.ID, 2)
	due := func() (out []bool) {
		if err := w.db.Metrics.Reader.Do(t.Context(), func(tx *sqlitex.Tx) error {
			rows, err := tx.Query("SELECT next_attempt_at <= ? FROM notification_outbox ORDER BY id", w.clock.Now().Unix())
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var is bool
				if err := rows.Scan(&is); err != nil {
					return err
				}
				out = append(out, is)
			}
			return rows.Err()
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	w.phone.answer(500)
	w.tested(t, channel.ID)
	if got := due(); !slices.Equal(got, []bool{false, false, false}) || w.retried.Load() != 0 {
		t.Fatal("after a failed test", got, w.retried.Load())
	}
	w.phone.answer(200)
	w.tested(t, channel.ID)
	if got := due(); !slices.Equal(got, []bool{true, false, false}) || w.retried.Load() != 1 {
		t.Fatal("after a good test", got, w.retried.Load())
	}
}
