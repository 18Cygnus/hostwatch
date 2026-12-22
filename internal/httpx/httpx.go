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
	"strconv"
	"strings"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/ids"
)

const (
	csp = "default-src 'none'; script-src 'self'; style-src 'self'; style-src-attr 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'; object-src 'none'"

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

func ClientKey(ctx context.Context) string {
	ip := ClientIP(ctx)
	if ip.Is6() {
		prefix, _ := ip.Prefix(64)
		return prefix.String()
	}
	return ip.String()
}

func Wrap(next http.Handler, o Options) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := o.Clock.Now()
		i := info{ids.New(requestPrefix, start), clientIP(r, o.TrustedProxies)}
		r = r.WithContext(context.WithValue(r.Context(), infoKey{}, i))
		h := w.Header()
		h.Set("X-Request-Id", i.requestID)
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		if u, err := url.Parse(o.PublicURL()); err == nil && u.Scheme == "https" {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		rec := &recorder{ResponseWriter: w}
		defer func() {
			o.Log.Info("request", "method", r.Method, "route", r.Pattern, "status", max(rec.status, http.StatusOK),
				"duration", o.Clock.Now().Sub(start), "client_ip", i.clientIP, "request_id", i.requestID)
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

func clientIP(r *http.Request, trusted []netip.Prefix) netip.Addr {
	isTrusted := func(a netip.Addr) bool {
		for _, p := range trusted {
			if p.Contains(a) {
				return true
			}
		}
		return false
	}
	ip, _ := parseAddr(r.RemoteAddr)
	if !isTrusted(ip) {
		return ip
	}
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for n := len(hops) - 1; n >= 0; n-- {
		hop, ok := parseAddr(strings.TrimSpace(hops[n]))
		if !ok {
			break
		}
		if ip = hop; !isTrusted(ip) {
			break
		}
	}
	return ip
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

type Problem struct {
	Status       int
	Code, Detail string
}

func WriteProblem(w http.ResponseWriter, r *http.Request, p Problem) {
	h := w.Header()
	retry, _ := strconv.Atoi(h.Get("Retry-After"))
	h.Del("Content-Length")
	h.Set("Content-Type", "application/problem+json")
	w.WriteHeader(p.Status)
	json.NewEncoder(w).Encode(struct {
		Type       string `json:"type"`
		Title      string `json:"title"`
		Status     int    `json:"status"`
		Code       string `json:"code"`
		Detail     string `json:"detail,omitempty"`
		RequestID  string `json:"request_id"`
		RetryAfter int    `json:"retry_after_seconds,omitempty"`
	}{"about:blank", http.StatusText(p.Status), p.Status, p.Code, p.Detail, RequestID(r.Context()), retry})
}
