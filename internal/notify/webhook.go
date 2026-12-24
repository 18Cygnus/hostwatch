package notify

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"net/http"
	"regexp"
	"slices"
	"strings"
)

const maxHeaderValue = 2048

type Webhook struct {
	URL         string `json:"url"`
	Format      string `json:"format"`
	HeaderName  string `json:"header_name"`
	HeaderValue string `json:"header_value"`
}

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
	if c.Format != "json" {
		bad = append(bad, Issue{"format", "invalid_format", "Must be json."})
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

func (c *Webhook) Summary() string { return "Webhook" }

func (c *Webhook) request(ctx context.Context, m Message) (*http.Request, error) {
	m.Title, m.Alerts = heading(m.Title), slices.Clone(m.Alerts)
	for i := range m.Alerts {
		a := &m.Alerts[i]
		a.Title, a.Host, a.Value, a.Threshold = heading(a.Title), heading(a.Host), heading(a.Value), heading(a.Threshold)
		a.Recovered = a.Recovered || m.Event == Resolved
	}
	req, err := post(ctx, c.URL, m)
	if err == nil && c.HeaderName != "" {
		req.Header.Set(c.HeaderName, c.HeaderValue)
	}
	return req, err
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
