package notify_test

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/18cygnus/hostwatch/internal/netguard"
	"github.com/18cygnus/hostwatch/internal/notify"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

type redirected struct {
	to    string
	asked []string
}

func (r *redirected) Do(req *http.Request, o netguard.Options) (*http.Response, error) {
	r.asked = append(r.asked, req.URL.String())
	to, err := url.Parse(r.to)
	if err != nil {
		return nil, err
	}
	req.URL.Scheme, req.URL.Host, req.Host = to.Scheme, to.Host, to.Host
	return testkit.Guard().Do(req, o)
}

func telegram(t *testing.T, r *receiver, c *notify.Telegram, m notify.Message) (*redirected, error) {
	t.Helper()
	client := &redirected{to: r.URL}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := notify.Send(ctx, client, c, m)
	return client, err
}

func TestFR_NOTIF_05_1_06_2_TelegramGolden(t *testing.T) {
	t.Parallel()
	for urgency, silent := range map[string]string{"wake": "false", "today": "true"} {
		r := receive(t, nil)
		m := notify.Message{Event: notify.Repeat, Urgency: urgency, Title: `<b>x</b> *y* _z_ & "q" 🔥`, Link: "https://hw.example/i",
			Alerts: []notify.Alert{{Title: `<b>x</b> *y* _z_ & "q" 🔥`, Host: "db-1", Value: "93%"}}}
		client, err := telegram(t, r, &notify.Telegram{BotToken: "123456:TESTTESTTEST", ChatID: "-1001234"}, m)
		if err != nil {
			t.Fatal(err)
		}
		if len(client.asked) != 1 || client.asked[0] != "https://api.telegram.org/bot123456:TESTTESTTEST/sendMessage" {
			t.Fatal(client.asked)
		}
		got := r.only(t)
		severity := map[string]string{"wake": "critical", "today": "warning"}[urgency]
		want := `{"chat_id":"-1001234","text":"Still firing: <b>x</b> *y* _z_ & \"q\" 🔥\n\nHost: db-1\nSeverity: ` + severity +
			`\nhttps://hw.example/i\n\nValue: 93%","disable_notification":` + silent + `,"link_preview_options":{"is_disabled":true}}`
		if got.method != "POST" || got.header.Get("Content-Type") != "application/json" || got.body != want {
			t.Errorf("%s\n%s\nwant\n%s", got.header, got.body, want)
		}
	}
}

func TestFR_NOTIF_06_2_AResolvedWakeAlertArrivesSilently(t *testing.T) {
	t.Parallel()
	r := receive(t, nil)
	m := notify.Message{Event: notify.Resolved, Urgency: "wake", Title: "Disk full", Alerts: []notify.Alert{{Title: "Disk full", Host: "db-1"}}}
	if _, err := telegram(t, r, &notify.Telegram{BotToken: "1:T", ChatID: "1"}, m); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Text   string
		Silent bool `json:"disable_notification"`
	}
	unmarshal(t, r.only(t).body, &got)
	if !got.Silent || got.Text != "Recovered: Disk full\n\nHost: db-1\n\nRecovered" {
		t.Errorf("%+v", got)
	}
}

func TestFR_NOTIF_05_3_L5_4_TelegramTextIsAtMost4096Units(t *testing.T) {
	t.Parallel()
	r := receive(t, nil)
	m := notify.Message{Event: notify.Firing, Urgency: "wake", Title: strings.Repeat("🔥", 200),
		Alerts: []notify.Alert{{Runbook: strings.Repeat("🔥é", 4000)}}}
	if _, err := telegram(t, r, &notify.Telegram{BotToken: "1:T", ChatID: "1"}, m); err != nil {
		t.Fatal(err)
	}
	var body struct{ Text string }
	unmarshal(t, r.only(t).body, &body)
	units := len(utf16.Encode([]rune(body.Text)))
	heading, _, _ := strings.Cut(body.Text, "\n")
	if units > 4096 || units < 4093 || !utf8.ValidString(body.Text) || strings.ContainsRune(body.Text, utf8.RuneError) ||
		!strings.HasSuffix(body.Text, "…") || utf8.RuneCountInString(heading) != 120 {
		t.Error(units, utf8.RuneCountInString(heading))
	}
}

func TestFR_NOTIF_05_3_TelegramTextOf4096UnitsIsWholeAndOneMoreIsCut(t *testing.T) {
	t.Parallel()
	head := len("t\n\nSeverity: critical\n\n")
	for extra := range 2 {
		r := receive(t, nil)
		m := notify.Message{Event: notify.Firing, Urgency: "wake", Title: "t", Alerts: []notify.Alert{{Title: "t", Runbook: strings.Repeat("a", 4096-head+extra)}}}
		if _, err := telegram(t, r, &notify.Telegram{BotToken: "1:T", ChatID: "1"}, m); err != nil {
			t.Fatal(err)
		}
		var body struct{ Text string }
		unmarshal(t, r.only(t).body, &body)
		if n := utf8.RuneCountInString(body.Text); n != 4096 || strings.HasSuffix(body.Text, "…") != (extra > 0) {
			t.Error(extra, n)
		}
	}
}

func TestFR_NOTIF_05_1_06_3_WebhookJSONGolden(t *testing.T) {
	t.Parallel()
	r := receive(t, nil)
	c := &notify.Webhook{URL: r.URL + "/hook?key=abc", Format: "json", HeaderName: "X-Api-Key", HeaderValue: "Bearer TESTTEST"}
	if _, err := send(c, firing); err != nil {
		t.Fatal(err)
	}
	got := r.only(t)
	if got.method != "POST" || got.path != "/hook?key=abc" || got.header.Get("Content-Type") != "application/json" ||
		got.header.Get("X-Api-Key") != "Bearer TESTTEST" {
		t.Error(got.method, got.path, got.header)
	}
	quoted := `<b>db</b> *x* _y_ & @everyone [a](http://evil.example) \"q\" 🔥 مرحبا`
	want := `{"event":"firing","urgency":"wake","title":"` + quoted + `","link":"https://hw.example/#/incidents/inc_1","alerts":[{"title":"` +
		quoted + `","host":"db-1","value":"93%","threshold":"90%","duration_seconds":3900,"runbook":"- check the disk\n- ` + quoted + `"}]}`
	if got.body != want {
		t.Errorf("%s\nwant\n%s", got.body, want)
	}
}

func TestFR_NOTIF_05_3_WebhookTitlesAreCutAndBrokenTextStillSends(t *testing.T) {
	t.Parallel()
	r := receive(t, nil)
	long := "a\nb\xff" + strings.Repeat("é", 200)
	m := notify.Message{Event: notify.Resolved, Urgency: "today", Title: long, Alerts: []notify.Alert{{Title: long, Host: "h\xff"}}}
	if _, err := send(&notify.Webhook{URL: r.URL, Format: "json"}, m); err != nil {
		t.Fatal(err)
	}
	var body notify.Message
	unmarshal(t, r.only(t).body, &body)
	for _, title := range []string{body.Title, body.Alerts[0].Title} {
		if utf8.RuneCountInString(title) != 120 || !strings.HasPrefix(title, "a b�é") || !strings.HasSuffix(title, "…") {
			t.Errorf("%d %q", utf8.RuneCountInString(title), title)
		}
	}
	if m.Alerts[0].Title != long {
		t.Error("the caller's message was changed")
	}
}

func TestFR_NOTIF_05_3_WebhookKeepsEveryFieldOfAnAlertOnOneLineAndMarksRecovery(t *testing.T) {
	t.Parallel()
	r := receive(t, nil)
	long := strings.Repeat("a", 500)
	m := notify.Message{Event: notify.Resolved, Urgency: "wake", Title: "t", Alerts: []notify.Alert{{Title: long, Host: "h\n" + long, Value: "v\nw", Threshold: long}}}
	if _, err := send(&notify.Webhook{URL: r.URL, Format: "json"}, m); err != nil {
		t.Fatal(err)
	}
	var got notify.Message
	unmarshal(t, r.only(t).body, &got)
	alert := got.Alerts[0]
	for _, field := range []string{alert.Title, alert.Host, alert.Threshold} {
		if utf8.RuneCountInString(field) != 120 || strings.Contains(field, "\n") {
			t.Errorf("%d %q", utf8.RuneCountInString(field), field)
		}
	}
	if alert.Value != "v w" || !alert.Recovered || got.Urgency != "wake" || m.Alerts[0].Recovered {
		t.Errorf("%+v", alert)
	}
}

func TestFR_NOTIF_05_AC_SEC_22_L5_2_BrokenTelegramAndWebhookSecretsNeverAppearInAnError(t *testing.T) {
	t.Parallel()
	r := receive(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(404) })
	for _, secret := range brokenTokens("123456:SECRETVALUE") {
		for _, c := range []notify.Config{
			&notify.Telegram{BotToken: secret, ChatID: "1"},
			&notify.Webhook{URL: r.URL, Format: "json", HeaderName: "X-Key", HeaderValue: secret},
			&notify.Webhook{URL: r.URL + "/" + secret, Format: "json"},
		} {
			client := &redirected{to: r.URL}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_, err := notify.Send(ctx, client, c, firing)
			cancel()
			if err != nil && strings.Contains(err.Error(), "SECRET") {
				t.Errorf("%q: %v", secret, err)
			}
		}
		telegram := &notify.Telegram{BotToken: secret, ChatID: "1"}
		header := &notify.Webhook{URL: r.URL, Format: "json", HeaderName: "X-Key", HeaderValue: secret}
		address := &notify.Webhook{URL: r.URL + "/" + secret, Format: "json"}
		if len(telegram.Check()) == 0 {
			t.Errorf("bot token %q passes", secret)
		}
		if len(header.Check()) == 0 != (secret == "a b") {
			t.Errorf("header value %q: %v", secret, header.Check())
		}
		if strings.ContainsAny(secret, " \r\n\x00\x7f") && len(address.Check()) == 0 {
			t.Errorf("url with %q passes", secret)
		}
	}
	for _, h := range r.hits {
		if h.header.Get("X-Evil") != "" {
			t.Error("header injected")
		}
	}
}

func TestFR_NOTIF_02_OnlyTheHostOfAWebhookURLIsReadable(t *testing.T) {
	t.Parallel()
	for raw, host := range map[string]string{
		"https://hooks.example/services/SECRET":                    "hooks.example",
		"https://user:SECRET@hooks.example:8443/SECRET?key=SECRET": "hooks.example",
		"http://[2001:db8::1]:8080/SECRET":                         "2001:db8::1",
		"https://hooks.example?SECRET":                             "hooks.example",
	} {
		c := &notify.Webhook{URL: raw, Format: "json"}
		if got := c.Public(); len(got) != 2 || got["url_host"] != host || got["format"] != "json" {
			t.Error(raw, got)
		}
	}
}

func TestFR_NOTIF_01_1_TelegramAndWebhookConfigsAreChecked(t *testing.T) {
	t.Parallel()
	fields := func(c notify.Config) string {
		c.Normalize()
		var out []string
		for _, i := range c.Check() {
			out = append(out, i.Field)
		}
		return strings.Join(out, " ")
	}
	for _, good := range []notify.Config{
		&notify.Telegram{BotToken: "123456:AA_b-9", ChatID: "42"},
		&notify.Telegram{BotToken: "1:a", ChatID: "-1001234567890"},
		&notify.Telegram{BotToken: "1:a", ChatID: "@my_channel"},
		&notify.Webhook{URL: "http://hooks.example/a?b=c"},
		&notify.Webhook{URL: "https://hooks.example", HeaderName: "Authorization", HeaderValue: "Bearer a b"},
		&notify.Webhook{URL: "https://hooks.example/" + strings.Repeat("a", 2048-len("https://hooks.example/"))},
	} {
		if got := fields(good); got != "" {
			t.Error(good, got)
		}
	}
	for c, want := range map[notify.Config]string{
		&notify.Telegram{}: "bot_token chat_id",
		&notify.Telegram{BotToken: "a:b", ChatID: "1"}:                           "bot_token",
		&notify.Telegram{BotToken: "123456", ChatID: "1"}:                        "bot_token",
		&notify.Telegram{BotToken: "1:a/../getMe", ChatID: "1"}:                  "bot_token",
		&notify.Telegram{BotToken: "1:a?x=1", ChatID: "1"}:                       "bot_token",
		&notify.Telegram{BotToken: "1:" + strings.Repeat("a", 101), ChatID: "1"}: "bot_token",
		&notify.Telegram{BotToken: "1:a", ChatID: "name"}:                        "chat_id",
		&notify.Telegram{BotToken: "1:a", ChatID: "1\n"}:                         "chat_id",
		&notify.Webhook{}: "url",
		&notify.Webhook{URL: "ftp://hooks.example"}:                                                           "url",
		&notify.Webhook{URL: "https://hooks.example#a"}:                                                       "url",
		&notify.Webhook{URL: "https://hooks.example/" + strings.Repeat("a", 2048)}:                            "url",
		&notify.Webhook{URL: "http://a.example", Format: "teams"}:                                             "format",
		&notify.Webhook{URL: "http://a.example", HeaderName: "X-Key"}:                                         "header_value",
		&notify.Webhook{URL: "http://a.example", HeaderValue: "v"}:                                            "header_name",
		&notify.Webhook{URL: "http://a.example", HeaderName: "X Key", HeaderValue: "v"}:                       "header_name",
		&notify.Webhook{URL: "http://a.example", HeaderName: "Host", HeaderValue: "v"}:                        "header_name",
		&notify.Webhook{URL: "http://a.example", HeaderName: "content-type", HeaderValue: "v"}:                "header_name",
		&notify.Webhook{URL: "http://a.example", HeaderName: "Content-Length", HeaderValue: "1"}:              "header_name",
		&notify.Webhook{URL: "http://a.example", HeaderName: "Transfer-Encoding", HeaderValue: "v"}:           "header_name",
		&notify.Webhook{URL: "http://a.example", HeaderName: "connection", HeaderValue: "v"}:                  "header_name",
		&notify.Webhook{URL: "http://a.example", HeaderName: "X-Key", HeaderValue: "v "}:                      "header_value",
		&notify.Webhook{URL: "http://a.example", HeaderName: "X-Key", HeaderValue: strings.Repeat("v", 2049)}: "header_value",
	} {
		if got := fields(c); got != want {
			t.Errorf("%+v: got %q, want %q", c, got, want)
		}
	}
}
