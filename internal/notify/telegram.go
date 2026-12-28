package notify

import (
	"context"
	"encoding/json/v2"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/18cygnus/hostwatch/internal/netguard"
)

type Telegram struct {
	BotToken string `json:"bot_token"`
	ChatID   string `json:"chat_id"`
	TopicID  string `json:"message_thread_id,omitzero"`
}

var (
	botToken = regexp.MustCompile(`^[0-9]{1,20}:[A-Za-z0-9_-]{1,100}$`)
	chatID   = regexp.MustCompile(`^(-?[0-9]{1,20}|@[A-Za-z0-9_]{1,64})$`)
	topicID  = regexp.MustCompile(`^([1-9][0-9]{0,8})?$`)
)

const (
	generalTopic = "1"
	noTopic      = "telegram_no_topic"
	topicGone    = "The topic of this channel no longer exists, so this was sent to the group without it."
)

var telegramRefusals = []struct {
	said string
	code netguard.Code
}{
	{"message thread not found", noTopic},
	{"TOPIC_DELETED", noTopic},
	{"TOPIC_CLOSED", "telegram_topic_closed"},
	{"CHAT_RESTRICTED", "telegram_chat_restricted"},
	{"CHAT_SEND_PLAIN_FORBIDDEN", "telegram_no_text"},
	{"USER_BANNED_IN_CHANNEL", "telegram_banned"},
	{"chat not found", "telegram_not_in_chat"},
	{"bot is not a member", "telegram_not_in_chat"},
	{"bot was kicked", "telegram_not_in_chat"},
	{"not enough rights", "telegram_no_rights"},
	{"have no rights to send", "telegram_no_rights"},
	{"CHAT_WRITE_FORBIDDEN", "telegram_no_rights"},
	{"need administrator rights", "telegram_no_rights"},
}

func (c *Telegram) Normalize() {
	if c.TopicID == generalTopic {
		c.TopicID = ""
	}
}

func (c *Telegram) Check() (bad []Issue) {
	if !botToken.MatchString(c.BotToken) {
		bad = append(bad, Issue{"bot_token", "invalid_format", "Must be the token BotFather gave, digits, a colon and letters."})
	}
	if !chatID.MatchString(c.ChatID) {
		bad = append(bad, Issue{"chat_id", "invalid_format", "Must be a numeric chat ID or an @channel name."})
	}
	if !topicID.MatchString(c.TopicID) {
		bad = append(bad, Issue{"message_thread_id", "invalid_format", "Must be the number of the topic, or empty."})
	}
	return bad
}

const telegramAPI = "https://api.telegram.org"

func (c *Telegram) Destination() (string, string) { return "", telegramAPI }

func (c *Telegram) Secrets() map[string]string {
	return present(map[string]string{"bot_token": c.BotToken})
}

func (c *Telegram) Public() map[string]string {
	return present(map[string]string{"chat_id": c.ChatID, "message_thread_id": c.TopicID})
}

func (c *Telegram) Summary() string { return "Telegram" }

func (c *Telegram) request(ctx context.Context, m Message) (*http.Request, error) {
	type preview struct {
		Disabled bool `json:"is_disabled"`
	}
	topic, _ := strconv.Atoi(c.TopicID)
	return post(ctx, telegramAPI+"/bot"+c.BotToken+"/sendMessage", struct {
		ChatID  string  `json:"chat_id"`
		Topic   int     `json:"message_thread_id,omitzero"`
		Text    string  `json:"text"`
		Silent  bool    `json:"disable_notification"`
		Preview preview `json:"link_preview_options"`
	}{c.ChatID, topic, text(m, title(m), plain, 4096, utf16.RuneLen), !wakes(m), preview{true}})
}

func (c *Telegram) refused(body io.Reader) netguard.Code {
	var answer struct {
		Description string `json:"description"`
	}
	if json.UnmarshalRead(io.LimitReader(body, 4096), &answer) != nil {
		return ""
	}
	for _, r := range telegramRefusals {
		if strings.Contains(answer.Description, r.said) {
			private := r.said == "chat not found" && !strings.HasPrefix(c.ChatID, "-") && !strings.HasPrefix(c.ChatID, "@")
			if private {
				return ""
			}
			return r.code
		}
	}
	return ""
}
