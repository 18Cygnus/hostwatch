package notify_test

import (
	"strings"
	"testing"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/18cygnus/hostwatch/internal/notify"
)

var chatty = notify.Message{Event: notify.Firing, Urgency: "wake", Title: `<b>x</b> & <!channel> <@1> @everyone *y* _z_ ~s~ ||p|| ` + "`c`" + ` # [a](http://evil.example/a_b) 🔥 مرحبا`,
	Link:   "https://hw.example/#/incidents/inc_1",
	Alerts: []notify.Alert{{Title: "a_b", Host: `db\1`, Value: "> 9", Threshold: "-1", Runbook: "# read https://docs.example/a_b_c?d=*e then `run`"}}}

func chat(t *testing.T, format string, m notify.Message) string {
	t.Helper()
	r := receive(t, nil)
	if _, err := send(&notify.Webhook{URL: r.URL, Format: format}, m); err != nil {
		t.Fatal(err)
	}
	return r.only(t).body
}

func TestFR_NOTIF_05_1_DiscordGolden(t *testing.T) {
	want := `{"content":"\\<b\\>x\\</b\\> & \\<!channel\\> \\<@1\\> @everyone \\*y\\* \\_z\\_ \\~s\\~ \\|\\|p\\|\\| \\` + "`c\\\\`" + ` \\# \\[a\\]\\(http://evil.example/a_b\\) 🔥 مرحبا` +
		`\n\nSeverity: critical\nhttps://hw.example/#/incidents/inc_1\n\na\\_b\nHost: db\\\\1\nValue: \\> 9 (threshold \\-1)` +
		`\n\n\\# read https://docs.example/a_b_c?d=*e then \\` + "`run\\\\`" + `","allowed_mentions":{"parse":[]}}`
	if got := chat(t, "discord", chatty); got != want {
		t.Errorf("%s\nwant\n%s", got, want)
	}
}

func TestFR_NOTIF_05_1_SlackGolden(t *testing.T) {
	want := `{"text":"&lt;b&gt;x&lt;/b&gt; &amp; &lt;!channel&gt; &lt;@1&gt; @everyone *y* _z_ ~s~ ||p|| ` + "`c`" + ` # [a](http://evil.example/a_b) 🔥 مرحبا` +
		`\n\nSeverity: critical\nhttps://hw.example/#/incidents/inc_1\n\na_b\nHost: db\\1\nValue: &gt; 9 (threshold -1)` +
		`\n\n# read https://docs.example/a_b_c?d=*e then ` + "`run`" + `","mrkdwn":false}`
	if got := chat(t, "slack", chatty); got != want {
		t.Errorf("%s\nwant\n%s", got, want)
	}
}

func TestFR_NOTIF_05_3_L5_4_ChatFormatsAreCutToTheirLimits(t *testing.T) {
	long := notify.Message{Event: notify.Firing, Urgency: "wake", Title: strings.Repeat("*", 500),
		Alerts: []notify.Alert{{Runbook: strings.Repeat("🔥é_", 4000)}}}
	var discord struct{ Content string }
	unmarshal(t, chat(t, "discord", long), &discord)
	if units := len(utf16.Encode([]rune(discord.Content))); units > 2000 || units < 1997 || !utf8.ValidString(discord.Content) ||
		strings.ContainsRune(discord.Content, utf8.RuneError) || !strings.HasSuffix(discord.Content, "…") ||
		!strings.HasPrefix(discord.Content, strings.Repeat(`\*`, 119)+"…\n\n") {
		t.Error(units, discord.Content[:300])
	}
	long.Alerts[0].Runbook = strings.Repeat("&", 4000)
	var slack struct{ Text string }
	unmarshal(t, chat(t, "slack", long), &slack)
	if n := utf8.RuneCountInString(slack.Text); n > 4000 || n < 3995 || !strings.HasSuffix(slack.Text, "&amp;…") {
		t.Error(n, slack.Text[len(slack.Text)-20:])
	}
}

func TestFR_NOTIF_01_1_WebhookFormatsAreJSONDiscordAndSlack(t *testing.T) {
	for format, summary := range map[string]string{"": "Webhook", "json": "Webhook", "discord": "Discord", "slack": "Slack"} {
		c := &notify.Webhook{URL: "https://hooks.example", Format: format}
		c.Normalize()
		if got := c.Check(); len(got) != 0 || c.Summary() != summary {
			t.Error(format, got, c.Summary())
		}
	}
	r := receive(t, nil)
	if _, err := send(&notify.Webhook{URL: r.URL, Format: "teams"}, chatty); err == nil || err.Error() != "connect_failed" || len(r.hits) != 0 {
		t.Error("an unknown format was sent", err)
	}
}
