package notify_test

import (
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/18cygnus/hostwatch/internal/notify"
)

func TestFR_NOTIF_01_ARY107_ATopicIsSentAsANumberAndGeneralIsNotSent(t *testing.T) {
	t.Parallel()
	for topic, want := range map[string]string{"45": `{"chat_id":"-1001234567890","message_thread_id":45,"text":`, "": `{"chat_id":"-1001234567890","text":`,
		"1": `{"chat_id":"-1001234567890","text":`} {
		r := receive(t, nil)
		c := &notify.Telegram{BotToken: "123456:TESTTESTTEST", ChatID: "-1001234567890", TopicID: topic}
		c.Normalize()
		if issues := c.Check(); len(issues) != 0 {
			t.Fatal(topic, issues)
		}
		if _, err := telegram(t, r, c, firing); err != nil {
			t.Fatal(err)
		}
		if body := r.only(t).body; !strings.HasPrefix(body, want) {
			t.Error(topic, body)
		}
	}
	for _, bad := range []string{"0", "-45", "+45", "045", "45/678", "General", "2147483648", "45\n"} {
		c := &notify.Telegram{BotToken: "123456:TESTTESTTEST", ChatID: "-1001234567890", TopicID: bad}
		c.Normalize()
		if issues := c.Check(); len(issues) != 1 || issues[0].Field != "message_thread_id" {
			t.Error(bad, issues)
		}
	}
}

func TestFR_NOTIF_05_ARY107_WhatTelegramRefusesIsNamed(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		chat   string
		status int
		said   string
		want   string
	}{
		{"-1001234", 400, "Bad Request: message thread not found", "telegram_no_topic (400)"},
		{"-1001234", 400, "Bad Request: TOPIC_DELETED", "telegram_no_topic (400)"},
		{"-1001234", 400, "Bad Request: chat not found", "telegram_not_in_chat (400)"},
		{"@alerts", 400, "Bad Request: chat not found", "telegram_not_in_chat (400)"},
		{"1234", 400, "Bad Request: chat not found", "http_4xx (400)"},
		{"-1001234", 403, "Forbidden: bot is not a member of the supergroup chat", "telegram_not_in_chat (403)"},
		{"-1001234", 403, "Forbidden: bot was kicked from the group chat", "telegram_not_in_chat (403)"},
		{"-1001234", 400, "Bad Request: not enough rights to send text messages to the chat", "telegram_no_rights (400)"},
		{"-1001234", 400, "Bad Request: have no rights to send a message", "telegram_no_rights (400)"},
		{"-1001234", 403, "Forbidden: CHAT_WRITE_FORBIDDEN", "telegram_no_rights (403)"},
		{"-1001234", 400, "Bad Request: need administrator rights in the channel chat", "telegram_no_rights (400)"},
		{"-1001234", 401, "Unauthorized", "http_4xx (401)"},
		{"-1001234", 500, "Internal Server Error: chat not found", "http_5xx (500)"},
	} {
		r := receive(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(c.status)
			io.WriteString(w, `{"ok":false,"error_code":`+strconv.Itoa(c.status)+`,"description":`+strconv.Quote(c.said)+`}`)
		})
		_, err := telegram(t, r, &notify.Telegram{BotToken: "123456:TESTTESTTEST", ChatID: c.chat}, firing)
		if err == nil || err.Error() != c.want {
			t.Error(c.chat, c.said, err)
		}
	}
	for _, body := range []string{"", "not json", `{"description":7}`, strings.Repeat(" ", 8192) + `{"description":"chat not found"}`} {
		r := receive(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(400)
			io.WriteString(w, body)
		})
		if _, err := telegram(t, r, &notify.Telegram{BotToken: "123456:TESTTESTTEST", ChatID: "-1001234"}, firing); err == nil || err.Error() != "http_4xx (400)" {
			t.Error(len(body), err)
		}
	}
}
