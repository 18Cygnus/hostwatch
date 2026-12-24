package notify

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/18cygnus/hostwatch/internal/version"
)

const maxHeaderValue = 2048

type Webhook struct {
	URL         string `json:"url"`
	Format      string `json:"format"`
	HeaderName  string `json:"header_name"`
	HeaderValue string `json:"header_value"`
}

var formats = map[string]struct {
	summary string
	body    func(Message) any
}{"json": {"Webhook", structured}, "discord": {"Discord", discord}, "slack": {"Slack", slack}}

var (
	headerName = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]{1,100}$")
	ownHeaders = []string{"connection", "content-length", "content-type", "host", "transfer-encoding"}
)

func (c *Webhook) Normalize() {
	if c.Format == "" {
		c.Format = "json"
	}
}

func (c *Webhook) Check() (bad []Issue) {
	if _, ok := webURL(c.URL); !ok {
		bad = append(bad, Issue{"url", "invalid_format", "Must be an http or https URL."})
	}
	if _, known := formats[c.Format]; !known {
		bad = append(bad, Issue{"format", "invalid_format", "Must be json, discord or slack."})
	}
	switch {
	case c.HeaderName == "" && c.HeaderValue == "":
	case !headerName.MatchString(c.HeaderName) || slices.Contains(ownHeaders, strings.ToLower(c.HeaderName)):
		bad = append(bad, Issue{"header_name", "invalid_format", "Must be a header name the hub does not set itself."})
	case c.HeaderValue == "" || len(c.HeaderValue) > maxHeaderValue || c.HeaderValue != strings.TrimSpace(c.HeaderValue) ||
		strings.ContainsFunc(c.HeaderValue, func(r rune) bool { return r < ' ' || r > '~' }):
		bad = append(bad, Issue{"header_value", "invalid_format", "Must be one line of ASCII without spaces around it."})
	}
	return bad
}

func (c *Webhook) Destination() (string, string) { return "url", c.URL }

func (c *Webhook) Secrets() map[string]string {
	return present(map[string]string{"url": c.URL, "header_value": c.HeaderValue})
}

func (c *Webhook) Public() map[string]string {
	host := ""
	if u, ok := webURL(c.URL); ok {
		host = u.Hostname()
	}
	return present(map[string]string{"format": c.Format, "header_name": c.HeaderName, "url_host": host})
}

func (c *Webhook) Summary() string { return formats[c.Format].summary }

func (c *Webhook) request(ctx context.Context, m Message) (*http.Request, error) {
	format, known := formats[c.Format]
	if !known {
		return nil, errors.New("notify: unknown webhook format")
	}
	req, err := post(ctx, c.URL, format.body(m))
	if err != nil {
		return nil, err
	}
	if c.Format == "discord" {
		query := req.URL.Query()
		query.Set("wait", "true")
		req.URL.RawQuery = query.Encode()
		req.Header.Set("User-Agent", "DiscordBot (https://github.com/18cygnus/hostwatch, "+version.Version+")")
	}
	if c.HeaderName != "" {
		req.Header.Set(c.HeaderName, c.HeaderValue)
	}
	return req, nil
}

func structured(m Message) any {
	m.Title, m.Alerts = heading(m.Title), slices.Clone(m.Alerts)
	for i := range m.Alerts {
		a := &m.Alerts[i]
		a.Title, a.Host, a.Value, a.Threshold = heading(a.Title), heading(a.Host), heading(a.Value), heading(a.Threshold)
		a.Recovered = a.Recovered || m.Event == Resolved
	}
	return m
}

var markdown = regexp.MustCompile("https?://[^\\s<>]+|[\\\\*_~`|<>#\\-\\[\\]()]")

func escapeMarkdown(s string) string {
	return markdown.ReplaceAllStringFunc(s, func(found string) string {
		if len(found) == 1 {
			return `\` + found
		}
		link := trimLink(found)
		return "<" + link + ">" + escapeMarkdown(found[len(link):])
	})
}

func trimLink(s string) string {
	for {
		switch last := s[len(s)-1]; {
		case strings.IndexByte(".,:;!?'\"*~|`", last) >= 0,
			last == ')' && strings.Count(s, "(") < strings.Count(s, ")"),
			last == ']' && strings.Count(s, "[") < strings.Count(s, "]"):
			s = s[:len(s)-1]
		default:
			return s
		}
	}
}

func discord(m Message) any {
	type mentions struct {
		Parse []string `json:"parse"`
	}
	return struct {
		Content  string   `json:"content"`
		Mentions mentions `json:"allowed_mentions"`
	}{Content: clip(escapeMarkdown(title(m))+"\n\n"+text(m, escapeMarkdown), 2000, utf16.RuneLen)}
}

var entities = map[rune]string{'&': "&amp;", '<': "&lt;", '>': "&gt;"}

func slack(m Message) any {
	whole := clip(title(m)+"\n\n"+text(m, plain), 4000, func(r rune) int { return max(1, len(entities[r])) })
	return struct {
		Text     string `json:"text"`
		Markdown bool   `json:"mrkdwn"`
		Previews bool   `json:"unfurl_links"`
	}{Text: strings.NewReplacer("&", entities['&'], "<", entities['<'], ">", entities['>']).Replace(whole)}
}

func post(ctx context.Context, to string, body any) (*http.Request, error) {
	data, err := json.Marshal(body, jsontext.AllowInvalidUTF8(true))
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, to, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	return req, nil
}
