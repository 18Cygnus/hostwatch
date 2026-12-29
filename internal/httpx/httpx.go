package httpx

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/ids"
)

const (
	csp = "default-src 'none'; script-src 'self'; style-src 'self'; style-src-attr 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; manifest-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'; object-src 'none'"

	requestPrefix ids.Prefix = "req_"
)

var secretText = regexp.MustCompile(`(?i)(hw[a-z]_|hw_session=|bearer )[^\s"'&;\]]+|\?[^\s"']*`)

type Options struct {
	Log            *slog.Logger
	Clock          clock.Clock
	TrustedProxies []netip.Prefix
	PublicURL      func() string
}

type info struct {
	requestID string
	clientIP  netip.Addr
	scheme    string
	proxied   bool
}

type infoKey struct{}

func RequestID(ctx context.Context) string {
	i, _ := ctx.Value(infoKey{}).(info)
	return i.requestID
}

func ClientIP(ctx context.Context) netip.Addr {
	i, _ := ctx.Value(infoKey{}).(info)
	return i.clientIP
}

func Scheme(ctx context.Context) string {
	i, _ := ctx.Value(infoKey{}).(info)
	return i.scheme
}

func Proxied(ctx context.Context) bool {
	i, _ := ctx.Value(infoKey{}).(info)
	return i.proxied
}

func ClientKey(ctx context.Context) string { return addressKey(ClientIP(ctx)) }

func addressKey(ip netip.Addr) string {
	if ip.Is6() {
		prefix, _ := ip.Prefix(64)
		return prefix.String()
	}
	return ip.String()
}

func Wrap(next http.Handler, o Options) http.Handler {
	var refused, ignored clock.Tally
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := o.Clock.Now()
		i := origin(r, o.TrustedProxies)
		i.requestID = ids.New(requestPrefix, start)
		r = r.WithContext(context.WithValue(r.Context(), infoKey{}, i))
		if (r.Method == http.MethodGet || r.Method == http.MethodHead) && r.ContentLength != 0 {
			IgnoreBody(w)
		}
		if !i.proxied && r.Header.Get("X-Forwarded-For") != "" {
			if n := ignored.Add(start, 1); n > 0 {
				o.Log.Warn("X-Forwarded-For is ignored, the peer is not in trusted_proxies", "peer", i.clientIP, "requests", n)
			}
		}
		h := w.Header()
		h.Set("X-Request-Id", i.requestID)
		h.Set("Cache-Control", "no-store")
		h.Set("Content-Security-Policy", csp)
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("X-Content-Type-Options", "nosniff")
		if u, err := url.Parse(o.PublicURL()); err == nil && u.Scheme == "https" {
			h.Set("Strict-Transport-Security", "max-age=31536000")
			h.Set("Cross-Origin-Opener-Policy", "same-origin")
		}
		rec := &recorder{ResponseWriter: w}
		defer func() {
			events := 0
			if rec.status == http.StatusTooManyRequests && strings.HasPrefix(r.URL.Path, "/agent/") {
				events = 1
			} else {
				o.Log.Info("request", "method", r.Method, "route", r.Pattern, "status", max(rec.status, http.StatusOK),
					"duration", o.Clock.Now().Sub(start), "client_ip", i.clientIP, "request_id", i.requestID)
			}
			if n := refused.Add(o.Clock.Now(), events); n > 0 {
				o.Log.Info("agent requests refused", "status", http.StatusTooManyRequests, "count", n)
			}
		}()
		defer func() {
			p := recover()
			if p == nil {
				return
			}
			if p != http.ErrAbortHandler {
				o.Log.Error("panic", "request_id", i.requestID, "panic", secretText.ReplaceAllString(fmt.Sprint(p), "[redacted]"), "stack", string(debug.Stack()))
			}
			if rec.status != 0 || p == http.ErrAbortHandler {
				panic(http.ErrAbortHandler)
			}
			WriteProblem(rec, r, Problem{Status: http.StatusInternalServerError, Code: "internal"})
		}()
		next.ServeHTTP(rec, r)
	})
}

func origin(r *http.Request, trusted []netip.Prefix) info {
	ip, _ := parseAddr(r.RemoteAddr)
	i := info{clientIP: ip, scheme: "http", proxied: contains(trusted, ip)}
	if r.TLS != nil {
		i.scheme = "https"
	}
	if !i.proxied {
		return i
	}
	protos := strings.Split(strings.Join(r.Header.Values("X-Forwarded-Proto"), ","), ",")
	if proto := strings.ToLower(strings.TrimSpace(protos[len(protos)-1])); proto == "http" || proto == "https" {
		i.scheme = proto
	}
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for n := len(hops) - 1; n >= 0; n-- {
		hop, ok := parseAddr(strings.TrimSpace(hops[n]))
		if !ok {
			break
		}
		if i.clientIP = hop; !contains(trusted, hop) {
			break
		}
	}
	return i
}

func contains(prefixes []netip.Prefix, a netip.Addr) bool {
	return slices.ContainsFunc(prefixes, func(p netip.Prefix) bool { return p.Contains(a) })
}

func parseAddr(s string) (netip.Addr, bool) {
	a, err := netip.ParseAddr(s)
	if err != nil {
		var ap netip.AddrPort
		ap, err = netip.ParseAddrPort(s)
		a = ap.Addr()
	}
	return a.Unmap().WithZone(""), err == nil
}

type recorder struct {
	http.ResponseWriter
	status int
}

func (r *recorder) started(status int) {
	if r.status == 0 && status >= http.StatusOK {
		r.status = status
	}
}

func (r *recorder) WriteHeader(status int) {
	r.started(status)
	r.ResponseWriter.WriteHeader(status)
}

func (r *recorder) Write(p []byte) (int, error) {
	r.started(http.StatusOK)
	return r.ResponseWriter.Write(p)
}

func (r *recorder) FlushError() error {
	r.started(http.StatusOK)
	return http.NewResponseController(r.ResponseWriter).Flush()
}

func (r *recorder) Flush() { r.FlushError() }

func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

type FieldError struct {
	Field   string `json:"field"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

type Problem struct {
	Status       int
	Code, Detail string
	Errors       []FieldError
	IncidentID   string
}

func WriteProblem(w http.ResponseWriter, r *http.Request, p Problem) {
	h := w.Header()
	retry, _ := strconv.Atoi(h.Get("Retry-After"))
	h.Del("Content-Length")
	h.Set("Content-Type", "application/problem+json")
	w.WriteHeader(p.Status)
	json.NewEncoder(w).Encode(struct {
		Type       string       `json:"type"`
		Title      string       `json:"title"`
		Status     int          `json:"status"`
		Code       string       `json:"code"`
		Detail     string       `json:"detail,omitempty"`
		RequestID  string       `json:"request_id"`
		RetryAfter int          `json:"retry_after_seconds,omitempty"`
		Errors     []FieldError `json:"errors,omitempty"`
		IncidentID string       `json:"incident_id,omitempty"`
	}{"about:blank", http.StatusText(p.Status), p.Status, p.Code, p.Detail, RequestID(r.Context()), retry, p.Errors, p.IncidentID})
}
