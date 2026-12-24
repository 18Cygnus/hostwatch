package notify

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/18cygnus/hostwatch/internal/netguard"
)

type Event string

const (
	Firing    Event = "firing"
	Reminder  Event = "reminder"
	Recovered Event = "recovered"
	Summary   Event = "summary"
	Test      Event = "test"
)

type Message struct {
	Event   Event   `json:"event"`
	Urgency string  `json:"urgency"`
	Title   string  `json:"title"`
	Link    string  `json:"link,omitzero"`
	Alerts  []Alert `json:"alerts,omitzero"`
}

type Alert struct {
	Title     string `json:"title"`
	Host      string `json:"host,omitzero"`
	Value     string `json:"value,omitzero"`
	Threshold string `json:"threshold,omitzero"`
	Seconds   int64  `json:"duration_seconds,omitzero"`
	Link      string `json:"link,omitzero"`
	Runbook   string `json:"runbook,omitzero"`
}

type Issue struct{ Field, Code, Message string }

type Config interface {
	Normalize()
	Check() []Issue
	Destination() (field, url string)
	Secrets() map[string]string
	Public() map[string]string
	Summary() string
	request(context.Context, Message) (*http.Request, error)
}

func New(kind string) (Config, bool) {
	switch kind {
	case "ntfy":
		return &Ntfy{}, true
	case "telegram":
		return &Telegram{}, true
	case "webhook":
		return &Webhook{}, true
	}
	return nil, false
}

type Client interface {
	Do(*http.Request, netguard.Options) (*http.Response, error)
}

func Send(ctx context.Context, client Client, c Config, m Message) (status int, err error) {
	req, err := c.request(ctx, m)
	if err != nil {
		return 0, &netguard.Error{Code: netguard.ConnectFailed}
	}
	resp, err := client.Do(req, netguard.Options{})
	var failed *netguard.Error
	if errors.As(err, &failed) {
		return failed.Status, err
	}
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	return resp.StatusCode, netguard.StatusError(resp.StatusCode)
}

const maxTitle = 120

var prefixes = map[Event]string{Reminder: "Still firing: ", Recovered: "Recovered: "}

func heading(s string) string {
	line := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, "�"))
	return clip(line, maxTitle, func(rune) int { return 1 })
}

func title(m Message) string { return heading(prefixes[m.Event] + m.Title) }

func plain(s string) string { return s }

func text(m Message, escape func(string) string) string {
	head := "This is a test. Nothing is wrong."
	if m.Event != Test {
		head = "Severity: " + map[string]string{"wake": "critical", "today": "warning"}[m.Urgency]
	}
	blocks := []string{join("\n", head, m.Link)}
	for _, a := range m.Alerts {
		heading, host, value, lasted := escape(a.Title), "", "", ""
		if a.Title == m.Title {
			heading = ""
		}
		if a.Host != "" {
			host = "Host: " + escape(a.Host)
		}
		if a.Value != "" {
			value = "Value: " + escape(a.Value)
		}
		if a.Value != "" && a.Threshold != "" {
			value += " (threshold " + escape(a.Threshold) + ")"
		}
		if a.Seconds > 0 {
			label := "Duration: "
			if m.Event == Recovered {
				label = "Recovered after "
			}
			lasted = label + duration(a.Seconds)
		}
		blocks = append(blocks, join("\n", heading, host, value, lasted, a.Link), escape(a.Runbook))
	}
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, strings.TrimRight(strings.ToValidUTF8(join("\n\n", blocks...), "�"), "\n"))
}

func join(separator string, parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(s string) bool { return s == "" }), separator)
}

func duration(seconds int64) string {
	d, h, m := seconds/86400, seconds/3600%24, seconds/60%60
	switch {
	case d > 0:
		return fmt.Sprintf("%dd %dh", d, h)
	case h > 0:
		return fmt.Sprintf("%dh %dm", h, m)
	case m > 0:
		return fmt.Sprintf("%dm", m)
	}
	return fmt.Sprintf("%ds", seconds)
}

func clip(s string, most int, size func(rune) int) string {
	const ellipsis = '…'
	used, cut := 0, 0
	for i, r := range s {
		if used+size(r) <= most-size(ellipsis) {
			cut = i + utf8.RuneLen(r)
		}
		if used += size(r); used > most {
			return s[:cut] + string(ellipsis)
		}
	}
	return s
}
