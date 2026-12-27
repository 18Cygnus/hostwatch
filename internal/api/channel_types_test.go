package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/18cygnus/hostwatch/internal/netguard"
	"github.com/18cygnus/hostwatch/internal/secrets"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

type telegramAt struct {
	*netguard.Guard
	to string
}

func (g *telegramAt) Do(req *http.Request, o netguard.Options) (*http.Response, error) {
	if req.URL.Host == "api.telegram.org" {
		to, err := url.Parse(g.to)
		if err != nil {
			return nil, err
		}
		req.URL.Scheme, req.URL.Host, req.Host = to.Scheme, to.Host, to.Host
	}
	return g.Guard.Do(req, o)
}

func newTypesWorld(t *testing.T) *channelWorld {
	t.Helper()
	telegram := &telegramAt{Guard: testkit.Guard()}
	w := newChannelWorld(t, telegram)
	telegram.to = w.phone.URL
	return w
}

func (w *channelWorld) sealed(t *testing.T, id string) (out map[string]string) {
	t.Helper()
	var blob []byte
	if err := w.db.Hostwatch.Reader.Do(t.Context(), func(tx *sqlitex.Tx) error {
		return tx.QueryRow("SELECT config_enc FROM notification_channels WHERE id = ?", id).Scan(&blob)
	}); err != nil {
		t.Fatal(err)
	}
	plain, err := w.key.Open(secrets.ChannelConfig(id), blob)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(plain, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestFR_NOTIF_01_1_02_2_3_L5_1_TelegramChannelLifecycle(t *testing.T) {
	w := newTypesWorld(t)
	created := w.new(t, `{"name":"tg","type":"telegram","default_urgencies":["today"],"config":{"bot_token":"123456:SECRETBOTTOKEN","chat_id":"-100200300"}}`)
	if created.Summary != "Telegram" || created.Config["chat_id"] != "-100200300" || len(created.Config) != 1 ||
		created.SecretHints["bot_token"] != "OKEN" || len(created.SecretHints) != 1 || created.RevealedTopic != "" || created.RuleCount != 4 {
		t.Fatal(asText(created))
	}
	if got := w.sealed(t, created.ID); got["bot_token"] != "123456:SECRETBOTTOKEN" || got["chat_id"] != "-100200300" {
		t.Error(got)
	}
	edited := w.edit(t, created.ID, `{"config":{"chat_id":"@alerts"}}`, 200)
	if got := w.sealed(t, created.ID); got["bot_token"] != "123456:SECRETBOTTOKEN" || got["chat_id"] != "@alerts" || edited.Config["chat_id"] != "@alerts" {
		t.Error("an omitted token was lost", got)
	}
	if !w.tested(t, created.ID).OK {
		t.Fatal("no send")
	}
	got := w.phone.received()
	if len(got) != 1 || got[0].path != "/bot123456:SECRETBOTTOKEN/sendMessage" ||
		got[0].body != `{"chat_id":"@alerts","text":"hostwatch test: tg\n\nThis is a test. Nothing is wrong.\n`+hubURL+`","disable_notification":true,"link_preview_options":{"is_disabled":true}}` {
		t.Errorf("%+v", got)
	}
	w.phone.answer(401)
	if failed := w.tested(t, created.ID); failed.OK || *failed.Error != "http_4xx (401)" {
		t.Error(asText(failed))
	}
	for body, want := range map[string]string{
		`{"config":{"bot_token":""}}`:                "422 invalid_config config.bot_token",
		`{"config":{"bot_token":"123456:a b"}}`:      "422 invalid_config config.bot_token",
		`{"config":{"bot_token":"123456:ab\n"}}`:     "422 invalid_config config.bot_token",
		`{"config":{"chat_id":""}}`:                  "422 invalid_config config.chat_id",
		`{"config":{"base_url":"http://x.example"}}`: "400 bad_request",
	} {
		if got := w.refusal(t, "PATCH", created.ID, body, w.admin); got != want {
			t.Error(body, got)
		}
	}
	for _, missing := range []string{`{"chat_id":"1"}`, `{"bot_token":"1:a"}`, `{}`} {
		if got := w.refusal(t, "POST", "", `{"name":"x","type":"telegram","config":`+missing+`}`, w.admin); !strings.HasPrefix(got, "422 invalid_config config.") {
			t.Error(missing, got)
		}
	}
	w.send(t, "DELETE", "/api/v1/channels/{channel_id}", "/api/v1/channels/"+created.ID, "", 200)
}

func TestFR_NOTIF_01_02_ARY107_ATelegramChannelSendsToOneTopic(t *testing.T) {
	w := newTypesWorld(t)
	created := w.new(t, `{"name":"tg","type":"telegram","config":{"bot_token":"123456:SECRETBOTTOKEN","chat_id":"-100200300","message_thread_id":"45"}}`)
	if asText(created.Config) != `{"chat_id":"-100200300","message_thread_id":"45"}` || len(created.SecretHints) != 1 {
		t.Fatal(asText(created))
	}
	sends := func(want string) {
		t.Helper()
		w.tested(t, created.ID)
		if got := w.phone.received(); len(got) != 1 || !strings.HasPrefix(got[0].body, want) {
			t.Errorf("%+v", got)
		}
	}
	sends(`{"chat_id":"-100200300","message_thread_id":45,"text":`)
	if edited := w.edit(t, created.ID, `{"config":{"chat_id":"@alerts"}}`, 200); edited.Config["message_thread_id"] != "45" {
		t.Error("an omitted topic was lost", asText(edited))
	}
	if got := w.refusal(t, "PATCH", created.ID, `{"config":{"message_thread_id":"General"}}`, w.admin); got != "422 invalid_config config.message_thread_id" {
		t.Error(got)
	}
	if edited := w.edit(t, created.ID, `{"config":{"message_thread_id":""}}`, 200); asText(edited.Config) != `{"chat_id":"@alerts"}` {
		t.Error(asText(edited))
	}
	sends(`{"chat_id":"@alerts","text":`)
}

func TestFR_NOTIF_01_1_02_5_L5_1_3_WebhookChannelLifecycle(t *testing.T) {
	w := newTypesWorld(t)
	elsewhere := newPhone(t)
	hook := w.phone.URL + "/hooks/SECRETPATHVALUE"
	created := w.new(t, `{"name":"hook","type":"webhook","default_urgencies":["wake"],"config":{"url":"`+hook+`","header_name":"X-Api-Key","header_value":"SECRETHEADERVALUE"}}`)
	if created.Summary != "Webhook" || asText(created.Config) != `{"format":"json","header_name":"X-Api-Key","url_host":"127.0.0.1"}` ||
		created.SecretHints["url"] != "ALUE" || created.SecretHints["header_value"] != "ALUE" || created.RuleCount != 3 {
		t.Fatal(asText(created))
	}
	plain := w.new(t, `{"name":"plain","type":"webhook","config":{"url":"`+hook+`","header_name":null,"header_value":null}}`)
	if asText(plain.Config) != `{"format":"json","url_host":"127.0.0.1"}` || len(plain.SecretHints) != 1 {
		t.Error(asText(plain))
	}
	move := `{"config":{"url":"` + elsewhere.URL + `"}}`
	if got := w.refusal(t, "PATCH", created.ID, move, w.admin); got != "422 secret_required config.header_value" {
		t.Error(got)
	}
	w.tested(t, created.ID)
	if got := w.phone.received(); len(got) != 1 || got[0].path != "/hooks/SECRETPATHVALUE" || !strings.Contains(got[0].body, `"urgency":"wake"`) ||
		!strings.Contains(got[0].body, `"event":"test"`) || !strings.Contains(got[0].body, `"title":"hostwatch test: hook"`) {
		t.Errorf("%+v", got)
	}
	if len(elsewhere.received()) != 0 {
		t.Error("a refused change sent something")
	}
	same := w.edit(t, created.ID, `{"config":{"url":"`+hook+`"}}`, 200)
	if got := w.sealed(t, created.ID); got["header_value"] != "SECRETHEADERVALUE" || same.RuleCount != 3 {
		t.Error("the same address lost the header", got)
	}
	moved := w.edit(t, plain.ID, move, 200)
	if got := w.sealed(t, plain.ID); got["url"] != elsewhere.URL || moved.Config["format"] != "json" {
		t.Error(got)
	}
	w.edit(t, created.ID, `{"config":{"url":"`+elsewhere.URL+`","header_value":"SECONDHEADERVALUE"}}`, 200)
	w.tested(t, created.ID)
	if got := elsewhere.received(); len(got) != 1 {
		t.Error(asText(got))
	}
	w.edit(t, created.ID, `{"config":{"header_name":null,"header_value":null}}`, 200)
	if got := w.sealed(t, created.ID); got["header_value"] != "" || got["header_name"] != "" {
		t.Error(got)
	}
	for body, want := range map[string]string{
		`{"config":{"url":""}}`:                   "422 invalid_config config.url",
		`{"config":{"url":"http://a.example\n"}}`: "422 invalid_config config.url",
		`{"config":{"format":"teams"}}`:           "422 invalid_config config.format",
		`{"config":{"header_name":"X-Key"}}`:      "422 invalid_config config.header_value",
	} {
		if got := w.refusal(t, "PATCH", created.ID, body, w.admin); got != want {
			t.Error(body, got)
		}
	}
	if got := w.refusal(t, "POST", "", `{"name":"x","type":"webhook","config":{}}`, w.admin); got != "422 invalid_config config.url" {
		t.Error(got)
	}
}

func TestFR_NOTIF_01_1_L5_1_DiscordAndSlackAreWebhookFormats(t *testing.T) {
	w := newTypesWorld(t)
	for format, want := range map[string]struct{ summary, start string }{"discord": {"Discord", `{"content":"hostwatch test: discord`},
		"slack": {"Slack", `{"text":"hostwatch test: slack`}} {
		created := w.new(t, `{"name":"`+format+`","type":"webhook","config":{"url":"`+w.phone.URL+`/`+format+`","format":"`+format+`"}}`)
		if created.Summary != want.summary || created.Config["format"] != format {
			t.Error(asText(created))
		}
		w.phone.answer(204)
		if !w.tested(t, created.ID).OK {
			t.Error(format)
		}
		if got := w.phone.received(); len(got) != 1 || !strings.HasPrefix(got[0].body, want.start) {
			t.Error(asText(got), got)
		}
		changed := w.edit(t, created.ID, `{"config":{"format":"json"}}`, 200)
		if changed.Summary != "Webhook" || w.sealed(t, created.ID)["url"] != w.phone.URL+"/"+format {
			t.Error("changing the format alone", asText(changed))
		}
	}
}

func TestFR_NOTIF_02_AWebhookEnteredAgainNeedsItsURLAndHeaderSecret(t *testing.T) {
	w := newTypesWorld(t)
	hook := w.new(t, `{"name":"hook","type":"webhook","config":{"url":"`+w.phone.URL+`/a","header_name":"X-Key","header_value":"SECRETHEADERVALUE"}}`)
	tg := w.new(t, `{"name":"tg","type":"telegram","config":{"bot_token":"1:SECRETBOTTOKEN","chat_id":"1"}}`)
	w.lose(t, hook.ID)
	w.lose(t, tg.ID)
	for body, want := range map[string]string{
		`{"config":{"url":"` + w.phone.URL + `/a"}}`: "422 secret_required config.header_value",
		`{"config":{"header_value":"v"}}`:            "422 secret_required config.url",
		`{"config":{}}`:                              "422 secret_required config.header_value config.url",
	} {
		if got := w.refusal(t, "PATCH", hook.ID, body, w.admin); got != want {
			t.Error(body, got)
		}
	}
	if got := w.refusal(t, "PATCH", tg.ID, `{"config":{"chat_id":"1"}}`, w.admin); got != "422 secret_required config.bot_token" {
		t.Error(got)
	}
	w.edit(t, hook.ID, `{"config":{"url":"`+w.phone.URL+`/a","header_name":"X-Key","header_value":"SECRETHEADERVALUE"}}`, 200)
	w.edit(t, tg.ID, `{"config":{"bot_token":"1:SECRETBOTTOKEN","chat_id":"1"}}`, 200)
	if got := w.sealed(t, hook.ID); got["header_value"] != "SECRETHEADERVALUE" {
		t.Error(got)
	}
}

func TestFR_NOTIF_10_1_AC_SEC_09_AC_API_21_ForbiddenWebhookAddressesAreRefused(t *testing.T) {
	private := false
	w := newChannelWorld(t, netguard.New(func() bool { return private }))
	for target, want := range map[string]string{
		"http://127.0.0.1/x": "target_blocked", "http://[::1]": "target_blocked", "http://169.254.169.254/latest": "target_blocked",
		"http://localhost:8080": "target_blocked", "http://10.0.0.5": "target_blocked", "http://user:pw@hooks.example": "target_has_credentials",
		"file:///etc/passwd": "invalid_config", "gopher://hooks.example": "invalid_config",
	} {
		if got := w.refusal(t, "POST", "", `{"name":"x","type":"webhook","config":{"url":"`+target+`"}}`, w.admin); got != "422 "+want+" config.url" {
			t.Error(target, got)
		}
	}
	private = true
	w.new(t, `{"name":"lan","type":"webhook","config":{"url":"http://10.0.0.5/x"}}`)
}

func TestAC_SEC_06_AC_SEC_22_L5_2_NoTelegramOrWebhookSecretLeavesTheHub(t *testing.T) {
	w := newTypesWorld(t)
	secretValues := []string{"SECRETBOTTOKEN", "SECRETPATHVALUE", "SECRETHEADERVALUE", "body-from-the-receiver"}
	tg := w.new(t, `{"name":"tg","type":"telegram","config":{"bot_token":"123456:SECRETBOTTOKEN","chat_id":"1"}}`)
	hook := w.new(t, `{"name":"hook","type":"webhook","config":{"url":"`+w.phone.URL+`/SECRETPATHVALUE","header_name":"X-Key","header_value":"SECRETHEADERVALUE"}}`)
	var seen []string
	for _, status := range []int{200, 500, 0} {
		if status > 0 {
			w.phone.answer(status)
		} else {
			w.phone.Close()
		}
		for _, id := range []string{tg.ID, hook.ID} {
			w.clock.Advance(12e9)
			seen = append(seen, w.press(t, id, w.admin).Body.String())
		}
	}
	for _, broken := range []string{"SECRETBOTTOKEN\n", "SECRETPATHVALUE x"} {
		for _, config := range []string{
			fmt.Sprintf(`{"name":"x","type":"telegram","config":{"bot_token":%q,"chat_id":"1"}}`, "1:"+broken),
			fmt.Sprintf(`{"name":"x","type":"webhook","config":{"url":%q}}`, "http://"+broken),
			fmt.Sprintf(`{"name":"x","type":"webhook","config":{"url":"http://a.example","header_name":"X","header_value":%q}}`, broken+"\n"),
		} {
			rec := w.call(t, "/api/v1/channels", request{method: "POST", url: "/api/v1/channels", body: config, as: w.admin})
			if rec.Code != 422 {
				t.Error(config, rec.Code)
			}
			seen = append(seen, rec.Body.String())
		}
	}
	for _, as := range []cred{w.admin, w.viewer} {
		seen = append(seen, w.fleet.get(t, "/api/v1/channels", "", as).Body.String())
	}
	seen = append(seen, w.fleet.get(t, "/api/v1/audit-events", "", w.admin).Body.String(), w.logs.String())
	seen = append(seen, w.published()...)
	seen = append(seen, w.strings(t, `SELECT coalesce(last_error, '') || summary || secret_hints_json || hex(config_enc) FROM notification_channels
		UNION ALL SELECT meta_json FROM audit_events`)...)
	for _, text := range seen {
		for _, secret := range secretValues {
			if strings.Contains(text, secret) {
				t.Errorf("%s in %.300s", secret, text)
			}
		}
	}
	if got := w.strings(t, "SELECT last_error FROM notification_channels ORDER BY name"); !slices.Equal(got, []string{"connect_failed", "connect_failed"}) {
		t.Error(got)
	}
}
