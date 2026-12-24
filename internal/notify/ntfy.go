package notify

import (
	"context"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxURL   = 2048
	maxToken = 256
)

type Ntfy struct {
	BaseURL     string `json:"base_url"`
	Topic       string `json:"topic"`
	AccessToken string `json:"access_token"`
}

var topicName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func (c *Ntfy) Normalize() {
	if c.BaseURL == "" {
		c.BaseURL = "https://ntfy.sh"
	}
	c.BaseURL = strings.TrimRight(c.BaseURL, "/")
}

func (c *Ntfy) Check() (bad []Issue) {
	if u, ok := webURL(c.BaseURL); !ok || u.RawQuery != "" || u.ForceQuery {
		bad = append(bad, Issue{"base_url", "invalid_format", "Must be an http or https URL without a query."})
	}
	if !topicName.MatchString(c.Topic) {
		bad = append(bad, Issue{"topic", "invalid_format", "Must be 1 to 64 letters, digits, - or _."})
	}
	if c.AccessToken != "" && !token(c.AccessToken) {
		bad = append(bad, Issue{"access_token", "invalid_format", "Must be a token without spaces or line breaks."})
	}
	return bad
}

func webURL(raw string) (*url.URL, bool) {
	u, err := url.Parse(raw)
	ok := err == nil && len(raw) <= maxURL && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" &&
		!strings.ContainsFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) && !strings.Contains(raw, "#")
	return u, ok
}

func token(s string) bool {
	return len(s) <= maxToken && !strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r > '~' })
}

func (c *Ntfy) Destination() (string, string) { return "base_url", c.BaseURL }

func (c *Ntfy) Secrets() map[string]string {
	return present(map[string]string{"topic": c.Topic, "access_token": c.AccessToken})
}

func present(values map[string]string) map[string]string {
	for name, v := range values {
		if v == "" {
			delete(values, name)
		}
	}
	return values
}

func (c *Ntfy) Public() map[string]string { return map[string]string{"base_url": c.BaseURL} }

func (c *Ntfy) Summary() string {
	u, _ := webURL(c.BaseURL)
	return u.Host
}

func (c *Ntfy) request(ctx context.Context, m Message) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/"+c.Topic, strings.NewReader(clip(text(m, plain), 4096, utf8.RuneLen)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Title", mime.BEncoding.Encode("utf-8", strings.ReplaceAll(title(m), "=?", "= ?")))
	priority := "3"
	if m.wakes() {
		priority = "5"
	}
	req.Header.Set("Priority", priority)
	if c.AccessToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.AccessToken)
	}
	return req, nil
}
