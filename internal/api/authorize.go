package api

import (
	"cmp"
	"context"
	"crypto/subtle"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/18cygnus/hostwatch/internal/auth"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/httpx"
)

const csrfHeader = "X-CSRF-Token"

type (
	principalKey struct{}
	checkedKey   struct{}
)

func principalOf(r *http.Request) auth.Principal {
	p, _ := r.Context().Value(principalKey{}).(auth.Principal)
	return p
}

func clientOf(r *http.Request) auth.Client {
	ctx := r.Context()
	return auth.Client{IP: httpx.ClientIP(ctx).String(), Key: httpx.ClientKey(ctx), UserAgent: r.UserAgent()}
}

func Authorize(s *auth.Service, c clock.Clock, log *slog.Logger) func(http.ResponseWriter, *http.Request, Route) (*http.Request, string, *httpx.Problem) {
	denials := httpx.NewLimiter(c, time.Second, 100, limiterSize)
	return func(w http.ResponseWriter, r *http.Request, rt Route) (*http.Request, string, *httpx.Problem) {
		changes := s.Changes()
		if seen, again := r.Context().Value(checkedKey{}).(uint64); again && seen == changes {
			return r, principalOf(r).ID(), nil
		}
		r = r.WithContext(context.WithValue(r.Context(), checkedKey{}, changes))
		p, problem, err := check(w, r, s, rt)
		if err != nil {
			logFailure(log, r, "authorization failed", err)
			return r, "", &httpx.Problem{Status: http.StatusInternalServerError, Code: "internal"}
		}
		if p != nil {
			r = r.WithContext(context.WithValue(r.Context(), principalKey{}, *p))
			if problem == nil {
				r = r.WithContext(s.Guard(r.Context(), *p, rt.OperationID, rt.MinRole == "admin", clientOf(r)))
			}
		}
		principal := principalOf(r).ID()
		writes := r.Method != http.MethodGet && r.Method != http.MethodHead || rt.Scope == "write"
		if p != nil && problem != nil && problem.Status == http.StatusForbidden && (writes || problem.Code == "session_required") {
			if quota := denials.Take(principal); !quota.OK {
				quota.SetHeaders(w.Header())
				return r, "", &httpx.Problem{Status: http.StatusTooManyRequests, Code: "rate_limited"}
			}
			s.Denied(r.Context(), *p, rt.OperationID, problem.Code, clientOf(r))
		}
		return r, principal, problem
	}
}

func logFailure(log *slog.Logger, r *http.Request, message string, err error) {
	if r.Context().Err() == nil {
		log.Error(message, "request_id", httpx.RequestID(r.Context()), "error", err)
	}
}

func check(w http.ResponseWriter, r *http.Request, s *auth.Service, rt Route) (*auth.Principal, *httpx.Problem, error) {
	write := r.Method != http.MethodGet && r.Method != http.MethodHead
	forbidden := func(code string) *httpx.Problem {
		return &httpx.Problem{Status: http.StatusForbidden, Code: code}
	}
	unauthenticated := &httpx.Problem{Status: http.StatusUnauthorized, Code: "unauthenticated"}
	public := rt.MinRole == "public"
	switch {
	case public && !write:
		return nil, nil, nil
	case !public && rt.MinRole != "viewer" && rt.MinRole != "admin":
		return nil, unauthenticated, nil
	}

	var (
		p   auth.Principal
		err error
	)
	header := r.Header.Get("Authorization")
	switch {
	case public || header == "":
		settings, err := s.Settings(r.Context())
		if err != nil {
			return nil, nil, err
		}
		if public {
			if !originAllowed(r, settings.PublicURL) {
				return nil, forbidden("origin_mismatch"), nil
			}
			return nil, nil, nil
		}
		cookie, err := r.Cookie(cookieName(settings.PublicURL))
		if err != nil {
			return nil, unauthenticated, nil
		}
		if p, err = s.Session(r.Context(), cookie.Value); err != nil {
			return refused(unauthenticated, err)
		}
		if write && !originAllowed(r, settings.PublicURL) {
			return &p, forbidden("origin_mismatch"), nil
		}
		if write && subtle.ConstantTimeCompare([]byte(r.Header.Get(csrfHeader)), []byte(p.Session.CSRFToken)) != 1 {
			return &p, forbidden("csrf_failed"), nil
		}
	default:
		scheme, secret, _ := strings.Cut(header, " ")
		if !strings.EqualFold(scheme, "Bearer") {
			secret = ""
		}
		if p, err = s.Token(r.Context(), secret); err != nil {
			challenge(w)
			return refused(unauthenticated, err)
		}
	}

	switch {
	case p.Token != nil && rt.SessionOnly:
		return &p, forbidden("session_required"), nil
	case rt.MinRole == "admin" && p.User.Role != "admin":
		return &p, forbidden("forbidden"), nil
	case p.Token != nil && rt.Scope != "read" && !p.CanWrite():
		return &p, forbidden("scope_insufficient"), nil
	}
	return &p, nil, nil
}

func challenge(w http.ResponseWriter) { w.Header().Set("WWW-Authenticate", `Bearer realm="hostwatch"`) }

func refused(problem *httpx.Problem, err error) (*auth.Principal, *httpx.Problem, error) {
	if errors.Is(err, auth.ErrUnauthenticated) {
		return nil, problem, nil
	}
	return nil, nil, err
}

func originAllowed(r *http.Request, publicURL string) bool {
	site := r.Header.Get("Sec-Fetch-Site")
	if site == "cross-site" {
		return false
	}
	claimed := r.Header.Get("Origin")
	if claimed == "" {
		if site != "" {
			return site == "same-origin"
		}
		claimed = r.Header.Get("Referer")
	}
	got, ok := originOf(claimed)
	if !ok {
		return false
	}
	if publicURL == "" {
		publicURL = httpx.Scheme(r.Context()) + "://" + r.Host
	}
	if want, ok := originOf(publicURL); ok && want == got {
		return true
	}
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || !peer.Addr().Unmap().IsLoopback() || httpx.Proxied(r.Context()) {
		return false
	}
	return got.scheme == "http" && (got.host == "localhost" || got.host == "127.0.0.1" || got.host == "::1")
}

type origin struct{ scheme, host, port string }

func originOf(raw string) (origin, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
		return origin{}, false
	}
	port := cmp.Or(u.Port(), map[string]string{"http": "80", "https": "443"}[u.Scheme])
	return origin{u.Scheme, strings.ToLower(u.Hostname()), port}, true
}

func cookieName(publicURL string) string {
	if strings.HasPrefix(publicURL, "https://") {
		return "__Host-hw_session"
	}
	return "hw_session"
}

func sessionCookie(publicURL, value string, maxAge time.Duration) *http.Cookie {
	return &http.Cookie{Name: cookieName(publicURL), Value: value, Path: "/", MaxAge: int(maxAge / time.Second),
		Secure: strings.HasPrefix(publicURL, "https://"), HttpOnly: true, SameSite: http.SameSiteLaxMode}
}
