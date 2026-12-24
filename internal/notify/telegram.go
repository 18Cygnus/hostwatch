package notify

import (
	"context"
	"net/http"
	"regexp"
	"unicode/utf16"
)

type Telegram struct {
	BotToken string `json:"bot_token"`
	ChatID   string `json:"chat_id"`
}

var (
	botToken = regexp.MustCompile(`^[0-9]{1,20}:[A-Za-z0-9_-]{1,100}$`)
	chatID   = regexp.MustCompile(`^(-?[0-9]{1,20}|@[A-Za-z0-9_]{1,64})$`)
)

func (c *Telegram) Normalize() {}

func (c *Telegram) Check() (bad []Issue) {
	if !botToken.MatchString(c.BotToken) {
		bad = append(bad, Issue{"bot_token", "invalid_format", "Must be the token BotFather gave, digits, a colon and letters."})
	}
	if !chatID.MatchString(c.ChatID) {
		bad = append(bad, Issue{"chat_id", "invalid_format", "Must be a numeric chat ID or an @channel name."})
	}
	return bad
}

func (c *Telegram) Destination() (string, string) { return "", "" }

func (c *Telegram) Secrets() map[string]string {
	return present(map[string]string{"bot_token": c.BotToken})
}

func (c *Telegram) Public() map[string]string { return map[string]string{"chat_id": c.ChatID} }

func (c *Telegram) Summary() string { return "Telegram" }

func (c *Telegram) request(ctx context.Context, m Message) (*http.Request, error) {
	type preview struct {
		Disabled bool `json:"is_disabled"`
	}
	return post(ctx, "https://api.telegram.org/bot"+c.BotToken+"/sendMessage", struct {
		ChatID  string  `json:"chat_id"`
		Text    string  `json:"text"`
		Silent  bool    `json:"disable_notification"`
		Preview preview `json:"link_preview_options"`
	}{c.ChatID, clip(title(m)+"\n\n"+text(m, plain), 4096, utf16.RuneLen), !m.wakes(), preview{true}})
}
