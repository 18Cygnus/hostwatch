package notify

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/18cygnus/hostwatch/internal/netguard"
	"github.com/18cygnus/hostwatch/internal/secrets"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/version"
)

type (
	Event   = storemetrics.Event
	Message = storemetrics.Message
	Alert   = storemetrics.Alert
)

const (
	Firing      = storemetrics.Firing
	Repeat      = storemetrics.Repeat
	Resolved    = storemetrics.Resolved
	MuteExpired = storemetrics.MuteExpired
	Digest      = storemetrics.Digest
	Test        = storemetrics.Test
)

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

func Open(key secrets.Key, channelID, kind string, sealed []byte) (Config, bool) {
	config, known := New(kind)
	if !known {
		return nil, false
	}
	data, err := key.Open(secrets.ChannelConfig(channelID), sealed)
	return config, err == nil && json.Unmarshal(data, config) == nil
}

type Client interface {
	Do(*http.Request, netguard.Options) (*http.Response, error)
}

type Result struct {
	Status     int
	RetryAfter time.Duration
	Final      bool
	Delivered  bool
}

const maxRetryAfter = time.Hour

func Send(ctx context.Context, client Client, c Config, m Message) (Result, error) {
	result, err := once(ctx, client, c, m)
	var refused *netguard.Error
	if telegram, ok := c.(*Telegram); ok && errors.As(err, &refused) && refused.Code == noTopic {
		general := *telegram
		general.TopicID, m.Note = "", join("\n", m.Note, topicGone)
		if again, failed := once(ctx, client, &general, m); failed != nil {
			return again, failed
		}
		result.Delivered = true
	}
	return result, err
}

func once(ctx context.Context, client Client, c Config, m Message) (Result, error) {
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	req, err := c.request(ctx, m)
	if err != nil {
		return Result{Final: true}, &netguard.Error{Code: netguard.ConnectFailed}
	}
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", "hostwatch/"+version.Version)
	}
	resp, err := client.Do(req, netguard.Options{})
	var failed *netguard.Error
	if errors.As(err, &failed) {
		return Result{Status: failed.Status}, err
	}
	if err != nil {
		return Result{}, err
	}
	defer resp.Body.Close()
	status := resp.StatusCode
	failure := netguard.StatusError(status)
	if telegram, ok := c.(*Telegram); ok && status >= 400 && status < 500 {
		if code := telegram.refused(resp.Body); code != "" {
			failure = &netguard.Error{Code: code, Status: status}
		}
	}
	after, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
	return Result{
		Status:     status,
		RetryAfter: time.Duration(max(0, min(after, int(maxRetryAfter/time.Second)))) * time.Second,
		Final:      status >= 300 && status < 500 && status != http.StatusRequestTimeout && status != http.StatusTooManyRequests,
	}, failure
}

const maxTitle = 120

var prefixes = map[Event]string{Repeat: "Still firing: ", Resolved: "Recovered: ", MuteExpired: "Still firing: "}

func wakes(m Message) bool { return m.Urgency == "wake" && m.Event != Resolved }

func heading(s string) string {
	line := strings.Map(func(r rune) rune {
		switch {
		case unicode.IsControl(r) || r == '\u2028' || r == '\u2029':
			return ' '
		case r >= '\u202a' && r <= '\u202e' || r >= '\u2066' && r <= '\u2069':
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, "�"))
	return clip(line, maxTitle, func(rune) int { return 1 })
}

func title(m Message) string {
	prefix, ended := prefixes[m.Event], ""
	switch {
	case m.Maintenance:
		ended = " (maintenance ended)"
	case m.Event == MuteExpired:
		ended = " (mute ended)"
	case m.Event == Resolved && slices.ContainsFunc(m.Alerts, func(a Alert) bool { return a.Closed }):
		prefix = ""
	}
	return heading(prefix + m.Title + ended)
}

func plain(s string) string { return s }

func text(m Message, lead string, escape func(string) string, most int, size func(rune) int) string {
	head := "Severity: " + map[string]string{"wake": "critical", "today": "warning"}[m.Urgency]
	switch m.Event {
	case Test:
		head = "This is a test. Nothing is wrong."
	case Resolved:
		head = ""
	}
	top, bottom, shared := m.Link, "", ""
	if m.Event == Digest {
		head, top, bottom = "", "", m.Link
	} else if len(m.Alerts) > 0 && !slices.ContainsFunc(m.Alerts, func(a Alert) bool { return a.Host != m.Alerts[0].Host }) {
		shared = m.Alerts[0].Host
	}
	at := func(host string) string {
		if host == "" {
			return ""
		}
		return "Host: " + escape(heading(host))
	}
	var alerts, runbooks []string
	under := ""
	for _, a := range m.Alerts {
		name, host, value, lasted := escape(heading(a.Title)), "", "", ""
		if a.Title == m.Title && strings.Contains(title(m), heading(a.Title)) {
			name = ""
		}
		if shared == "" {
			host = at(a.Host)
		}
		if a.When != "" {
			mark := map[bool]string{true: "Acknowledged. "}[a.Acknowledged]
			name, host = escape(mark+a.When)+": "+escape(heading(a.Title)), ""
			if a.Host != "" && !slices.Contains(strings.Fields(a.Title), a.Host) {
				name += " on " + escape(heading(a.Host))
			}
		}
		if a.Value != "" {
			value = "Value: " + escape(heading(a.Value))
		}
		if a.Value != "" && a.Threshold != "" {
			value += " (threshold " + escape(heading(a.Threshold)) + ")"
		}
		if a.Seconds > 0 && a.When == "" {
			lasted = "Duration: " + duration(a.Seconds)
		}
		if a.Recovered || m.Event == Resolved && !a.Closed {
			lasted = "Recovered"
			switch {
			case a.Seconds > 0 && a.SinceOpened:
				lasted += ", the alert was open for " + duration(a.Seconds)
			case a.Seconds > 0:
				lasted += " after " + duration(a.Seconds)
			}
		}
		detail := escape(a.Detail)
		if len(m.Alerts) == 1 && shared != "" {
			under, detail = detail, ""
		}
		alerts = append(alerts, join("\n", name, host, detail, value, lasted, a.Link))
		if runbook := escape(a.Runbook); !slices.Contains(runbooks, runbook) {
			runbooks = append(runbooks, runbook)
		}
	}
	whole := join("\n\n", lead, escape(m.Note), join("\n", at(shared), under, head, top))
	for i, alert := range alerts {
		longer := join("\n\n", whole, alert)
		if full := join("\n\n", longer, unshown(len(alerts)-i-1), bottom); clip(full, most, size) != full {
			whole, runbooks = join("\n\n", whole, unshown(len(alerts)-i)), nil
			break
		}
		whole = longer
	}
	return clip(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, strings.ToValidUTF8(join("\n\n", append(append([]string{whole}, runbooks...), bottom)...), "�")), most, size)
}

func unshown(alerts int) string {
	if alerts == 0 {
		return ""
	}
	return fmt.Sprintf("%d more not shown, open the dashboard", alerts)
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
