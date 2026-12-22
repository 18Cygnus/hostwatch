package client

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/tls"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/18cygnus/hostwatch/internal/proto"
	"github.com/18cygnus/hostwatch/internal/version"
)

const (
	maxReplyBytes = 64 << 10
	badReply      = "the reply is not a valid hub response"
)

type Client struct {
	HTTP *http.Client
	base string
}

func New(hubURL string, allowPlainHTTP bool) (*Client, error) {
	u, err := url.Parse(hubURL)
	switch {
	case err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http"):
		return nil, errors.New("hub URL must look like https://hub.example.net")
	case u.User != nil || u.RawQuery != "" || u.Fragment != "":
		return nil, errors.New("hub URL must not contain a user, a query or a fragment")
	case u.Scheme == "http" && !allowPlainHTTP:
		return nil, errors.New("hub URL must use https, or pass --allow-insecure-http on a private LAN")
	}
	return &Client{
		base: strings.TrimRight(hubURL, "/"),
		HTTP: &http.Client{
			Timeout: 30 * time.Second,
			Transport: &http.Transport{
				DialContext:         (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
				TLSHandshakeTimeout: 10 * time.Second,
				TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12},
			},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

func (c *Client) Push(ctx context.Context, secret, hostID string, req proto.PushRequest) Outcome {
	data, out := c.post(ctx, "/agent/v1/push", secret, req, req.SentAt)
	if out.Kind != Acked {
		return out
	}
	r := &out.Response
	if json.Unmarshal(data, r) != nil || r.HostID != hostID || r.ServerTime.IsZero() ||
		min(r.Accepted, r.Duplicate, r.TooOld) < 0 || r.Accepted+r.Duplicate+r.TooOld != len(req.Samples) {
		return Outcome{Status: out.Status, Detail: badReply}
	}
	return out
}

func (c *Client) Enroll(ctx context.Context, token string, req proto.EnrollRequest) (proto.EnrollResponse, Outcome) {
	data, out := c.post(ctx, "/agent/v1/enroll", token, req, time.Time{})
	var r proto.EnrollResponse
	if out.Kind == Acked && (json.Unmarshal(data, &r) != nil || !strings.HasPrefix(r.HostID, "hst_") || !strings.HasPrefix(r.AgentSecret, "hwa_")) {
		return proto.EnrollResponse{}, Outcome{Status: out.Status, Detail: badReply}
	}
	return r, out
}

func (c *Client) post(ctx context.Context, path, bearer string, body any, now time.Time) ([]byte, Outcome) {
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	err := cmp.Or(json.MarshalWrite(w, body), w.Close())
	var req *http.Request
	if err == nil {
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, c.base+path, &buf)
	}
	if err != nil {
		return nil, Outcome{Detail: err.Error()}
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", fmt.Sprintf("hostwatch-agent/%s (%s; %s)", version.Version, runtime.GOOS, runtime.GOARCH))
	req.Header.Set("Content-Encoding", "gzip")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, Outcome{Detail: err.Error()}
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxReplyBytes+1))
	out := classify(resp.StatusCode, resp.Header, data, now)
	if out.Kind == Acked {
		switch {
		case err != nil:
			return nil, Outcome{Status: resp.StatusCode, Detail: err.Error()}
		case len(data) > maxReplyBytes:
			return nil, Outcome{Status: resp.StatusCode, Detail: badReply}
		}
	}
	return data, out
}

func classify(status int, header http.Header, body []byte, now time.Time) Outcome {
	var problem struct {
		Code      string `json:"code"`
		RequestID string `json:"request_id"`
	}
	if status >= 300 {
		_ = json.Unmarshal(body, &problem)
	}
	out := Outcome{Status: status, Code: problem.Code, RequestID: problem.RequestID, RetryAfter: retryAfter(header, now)}
	switch {
	case status >= 200 && status < 300:
		out.Kind = Acked
	case status == http.StatusUnauthorized:
		out.Kind = Unauthorized
	case status == http.StatusUpgradeRequired:
		out.Kind = Incompatible
	case status == http.StatusRequestEntityTooLarge:
		out.Kind = TooLarge
	case status == http.StatusBadRequest || status == http.StatusUnprocessableEntity:
		out.Kind = Rejected
	case status == http.StatusTooManyRequests:
		out.RetryAfter = cmp.Or(out.RetryAfter, 30*time.Second)
	case status >= 300 && status < 400:
		out.Detail = "unexpected_redirect: the hub URL must be the final URL"
	case status == http.StatusForbidden || status == http.StatusNotFound:
		out.Detail = "a proxy in front of the hub may block /agent/v1"
	}
	return out
}

func retryAfter(header http.Header, now time.Time) time.Duration {
	value := header.Get("Retry-After")
	seconds, err := strconv.ParseInt(value, 10, 64)
	if err == nil || errors.Is(err, strconv.ErrRange) {
		return time.Duration(min(max(seconds, 0), int64(maxRetryAfter/time.Second))) * time.Second
	}
	at, err := http.ParseTime(value)
	if date, dateErr := http.ParseTime(header.Get("Date")); dateErr == nil {
		now = date
	}
	if err != nil || now.IsZero() {
		return 0
	}
	return min(max(at.Sub(now), 0), maxRetryAfter)
}
