package api

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/18cygnus/hostwatch/internal/auth"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/httpx"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
)

type account struct {
	auth  *auth.Service
	clock clock.Clock
	log   *slog.Logger
}

func AccountHandlers(s *auth.Service, c clock.Clock, log *slog.Logger) map[string]http.Handler {
	a := account{s, c, log}
	return a.handlers(map[string]func(http.ResponseWriter, *http.Request) error{
		"login":                 a.login,
		"logout":                a.logout,
		"getMe":                 a.getMe,
		"updateMe":              a.updateMe,
		"changeMyPassword":      a.changePassword,
		"listMySessions":        a.listSessions,
		"revokeMySession":       a.revokeSession,
		"revokeMyOtherSessions": a.revokeOtherSessions,
		"listMyTokens":          a.listTokens,
		"createMyToken":         a.createToken,
		"revokeMyToken":         a.revokeToken,
		"listUsers":             a.listUsers,
		"getUser":               a.getUser,
		"updateUser":            a.updateUser,
		"revokeUserSessions":    a.revokeUserSessions,
		"listInvites":           a.listInvites,
		"createInvite":          a.createInvite,
		"revokeInvite":          a.revokeInvite,
		"previewInvite":         a.previewInvite,
		"acceptInvite":          a.acceptInvite,
		"listAllApiTokens":      a.listAllTokens,
		"revokeAnyApiToken":     a.revokeAnyToken,
	})
}

func (a account) handlers(fns map[string]func(http.ResponseWriter, *http.Request) error) map[string]http.Handler {
	out := map[string]http.Handler{}
	for id, fn := range fns {
		out[id] = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := fn(w, r); err != nil {
				a.fail(w, r, err)
			}
		})
	}
	return out
}

func passwordLength(field string) httpx.FieldError {
	return httpx.FieldError{Field: field, Code: "out_of_range", Message: "Must be 12 to 128 characters."}
}

var errBody = errors.New("api: the body is not the expected JSON object")

type invalid []httpx.FieldError

func (invalid) Error() string { return "api: invalid fields" }

func (f *invalid) require(ok bool, field, code, message string) {
	if !ok {
		*f = append(*f, httpx.FieldError{Field: field, Code: code, Message: message})
	}
}

func (f *invalid) length(field, value string, most int) {
	n := utf8.RuneCountInString(value)
	f.require(n >= 1 && n <= most, field, "out_of_range", fmt.Sprintf("Must be 1 to %d characters.", most))
}

func (f *invalid) displayName(value string) {
	f.length("display_name", value, 100)
	f.noNUL("display_name", value)
}

func (f invalid) err() error {
	if len(f) == 0 {
		return nil
	}
	return f
}

var problems = map[error]httpx.Problem{
	errBody:                    {Status: http.StatusBadRequest, Code: "bad_request"},
	auth.ErrInvalidCredentials: {Status: http.StatusUnauthorized, Code: "invalid_credentials"},
	auth.ErrUnauthenticated:    {Status: http.StatusUnauthorized, Code: "unauthenticated"},
	auth.ErrScopeExceedsRole:   {Status: http.StatusForbidden, Code: "scope_exceeds_role"},
	auth.ErrNotFound:           {Status: http.StatusNotFound, Code: "not_found"},
	auth.ErrLocked:             {Status: http.StatusTooManyRequests, Code: "rate_limited"},
	auth.ErrBusy:               {Status: http.StatusServiceUnavailable, Code: "unavailable"},
	auth.ErrInvalidSetupCode:   {Status: http.StatusUnauthorized, Code: "invalid_setup_code"},
	auth.ErrSetupCompleted:     {Status: http.StatusNotFound, Code: "setup_completed"},
	auth.ErrForbidden:          {Status: http.StatusForbidden, Code: "forbidden"},
	auth.ErrLastAdmin:          {Status: http.StatusConflict, Code: "last_admin", Detail: "The hub needs at least one active admin."},
	auth.ErrInviteGone:         {Status: http.StatusGone, Code: "invite_gone"},
	auth.ErrInviteUsed:         {Status: http.StatusConflict, Code: "invite_already_used"},
	auth.ErrEmailTaken:         {Status: http.StatusConflict, Code: "email_taken"},
	auth.ErrNoPublicURL:        {Status: http.StatusUnprocessableEntity, Code: "invalid_config", Detail: "Set public_url in Settings before you invite anyone."},
}

func (a account) fail(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, auth.ErrPasswordLength) {
		err = invalid{passwordLength("new_password")}
	}
	if errors.Is(err, auth.ErrUnauthenticated) && principalOf(r).Token != nil {
		challenge(w)
	}
	if errors.Is(err, auth.ErrBusy) {
		w.Header().Set("Retry-After", "1")
	}
	var fields invalid
	if errors.As(err, &fields) {
		httpx.WriteProblem(w, r, httpx.Problem{Status: http.StatusUnprocessableEntity, Code: "validation_failed", Errors: fields})
		return
	}
	for known, problem := range problems {
		if errors.Is(err, known) {
			httpx.WriteProblem(w, r, problem)
			return
		}
	}
	logFailure(a.log, r, "request failed", err)
	httpx.WriteProblem(w, r, httpx.Problem{Status: http.StatusInternalServerError, Code: "internal"})
}

func decode(r *http.Request, into any) error {
	if err := json.UnmarshalRead(r.Body, into, json.RejectUnknownMembers(true)); err != nil {
		return errBody
	}
	return nil
}

type notNull[T any] struct{ value *T }

func (n *notNull[T]) UnmarshalJSONFrom(d *jsontext.Decoder) error {
	if d.PeekKind() == 'n' {
		return errBody
	}
	return json.UnmarshalDecode(d, &n.value)
}

func respond(w http.ResponseWriter, status int, body any) error {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	return json.MarshalWrite(w, body)
}

func noContent(w http.ResponseWriter) error {
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func quotaHeaders(w http.ResponseWriter, q auth.Quota) {
	httpx.Quota{OK: q.Wait == 0, Limit: q.Limit, Remaining: q.Remaining, Reset: q.Reset, RetryAfter: q.Wait}.SetHeaders(w.Header())
}

func stamp(t time.Time) time.Time { return t.UTC().Truncate(time.Second) }

func optionalTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	t = stamp(t)
	return &t
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

type userView struct {
	ID                    string     `json:"id"`
	Email                 string     `json:"email"`
	DisplayName           string     `json:"display_name"`
	Role                  string     `json:"role"`
	CreatedVia            string     `json:"created_via"`
	HasPassword           bool       `json:"has_password"`
	CreatedAt             time.Time  `json:"created_at"`
	LastLoginAt           *time.Time `json:"last_login_at"`
	DisabledAt            *time.Time `json:"disabled_at"`
	OnboardingDismissedAt *time.Time `json:"onboarding_dismissed_at"`
}

func viewUser(u storeconfig.User) userView {
	return userView{u.ID, u.Email, u.DisplayName, u.Role, u.CreatedVia, u.PasswordHash != "", stamp(u.CreatedAt),
		optionalTime(u.LastLoginAt), optionalTime(u.DisabledAt), optionalTime(u.OnboardingDismissedAt)}
}

type sessionView struct {
	ID         string    `json:"id"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	IP         *string   `json:"ip"`
	UserAgent  *string   `json:"user_agent"`
	Current    bool      `json:"current"`
}

func viewSession(s storeconfig.Session, current bool) sessionView {
	return sessionView{s.ID, stamp(s.CreatedAt), stamp(s.LastSeenAt), stamp(s.ExpiresAt), optional(s.IP), optional(s.UserAgent), current}
}

type tokenView struct {
	ID             string     `json:"id"`
	UserID         string     `json:"user_id"`
	Name           string     `json:"name"`
	Scope          string     `json:"scope"`
	EffectiveScope string     `json:"effective_scope"`
	TokenPrefix    string     `json:"token_prefix"`
	CreatedAt      time.Time  `json:"created_at"`
	ExpiresAt      *time.Time `json:"expires_at"`
	LastUsedAt     *time.Time `json:"last_used_at"`
	RevokedAt      *time.Time `json:"revoked_at"`
}

func viewToken(t storeconfig.Token, role string) tokenView {
	return tokenView{t.ID, t.UserID, t.Name, t.Scope, auth.EffectiveScope(t, role), t.Prefix, stamp(t.CreatedAt),
		optionalTime(t.ExpiresAt), optionalTime(t.LastUsedAt), optionalTime(t.RevokedAt)}
}

func (a account) login(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	var bad invalid
	bad.length("email", in.Email, 254)
	bad.length("password", in.Password, 128)
	if err := bad.err(); err != nil {
		return err
	}
	issued, quota, err := a.auth.Login(r.Context(), in.Email, in.Password, sessionSecrets(r), clientOf(r))
	quotaHeaders(w, quota)
	if err != nil {
		return err
	}
	return signedIn(w, http.StatusOK, issued)
}

func sessionSecrets(r *http.Request) (out []string) {
	for _, cookie := range r.Cookies() {
		if cookie.Name == "hw_session" || cookie.Name == "__Host-hw_session" {
			out = append(out, cookie.Value)
		}
	}
	return out
}

func signedIn(w http.ResponseWriter, status int, issued auth.Issued) error {
	http.SetCookie(w, sessionCookie(issued.Settings.PublicURL, issued.Secret, issued.Settings.SessionAbsolute))
	return respond(w, status, struct {
		User      userView    `json:"user"`
		CSRFToken string      `json:"csrf_token"`
		Session   sessionView `json:"session"`
	}{viewUser(issued.User), issued.Session.CSRFToken, viewSession(issued.Session, true)})
}

func (a account) endSession(w http.ResponseWriter, r *http.Request) error {
	settings, err := a.auth.Settings(r.Context())
	if err != nil {
		return err
	}
	http.SetCookie(w, sessionCookie(settings.PublicURL, "", -time.Second))
	return noContent(w)
}

func (a account) logout(w http.ResponseWriter, r *http.Request) error {
	if err := a.auth.Logout(r.Context(), principalOf(r), clientOf(r)); err != nil {
		return err
	}
	return a.endSession(w, r)
}

func (a account) getMe(w http.ResponseWriter, r *http.Request) error {
	p := principalOf(r)
	type permissions struct {
		Role       string  `json:"role"`
		CanWrite   bool    `json:"can_write"`
		TokenScope *string `json:"token_scope"`
	}
	out := struct {
		User        userView     `json:"user"`
		Permissions permissions  `json:"permissions"`
		Session     *sessionView `json:"session"`
		CSRFToken   *string      `json:"csrf_token"`
	}{User: viewUser(p.User), Permissions: permissions{Role: p.User.Role, CanWrite: p.CanWrite()}}
	if p.Token != nil {
		out.Permissions.TokenScope = &p.Token.Scope
	} else {
		session := viewSession(*p.Session, true)
		out.Session, out.CSRFToken = &session, &p.Session.CSRFToken
	}
	return respond(w, http.StatusOK, out)
}

func (a account) updateMe(w http.ResponseWriter, r *http.Request) error {
	var body notNull[struct {
		DisplayName         notNull[string] `json:"display_name"`
		OnboardingDismissed notNull[bool]   `json:"onboarding_dismissed"`
	}]
	if err := decode(r, &body); err != nil {
		return err
	}
	name, dismissed := body.value.DisplayName.value, body.value.OnboardingDismissed.value
	var bad invalid
	if name != nil {
		bad.displayName(*name)
	}
	if err := bad.err(); err != nil {
		return err
	}
	u, err := a.auth.UpdateProfile(r.Context(), principalOf(r), name, dismissed, clientOf(r))
	if err != nil {
		return err
	}
	return respond(w, http.StatusOK, viewUser(u))
}

func (a account) changePassword(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Current string `json:"current_password"`
		New     string `json:"new_password"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	var bad invalid
	bad.length("current_password", in.Current, 128)
	if err := bad.err(); err != nil {
		return err
	}
	settings, err := a.auth.Settings(r.Context())
	if err != nil {
		return err
	}
	p := principalOf(r)
	secret, quota, err := a.auth.ChangePassword(r.Context(), p, in.Current, in.New, clientOf(r))
	quotaHeaders(w, quota)
	if err != nil {
		return err
	}
	http.SetCookie(w, sessionCookie(settings.PublicURL, secret, p.Session.ExpiresAt.Sub(a.clock.Now())))
	return noContent(w)
}

type items[T any] struct {
	Items []T `json:"items"`
}

func (a account) listSessions(w http.ResponseWriter, r *http.Request) error {
	p := principalOf(r)
	sessions, err := a.auth.Sessions(r.Context(), p)
	if err != nil {
		return err
	}
	var out items[sessionView]
	for _, s := range sessions {
		out.Items = append(out.Items, viewSession(s, s.ID == p.Session.ID))
	}
	return respond(w, http.StatusOK, out)
}

func (a account) revokeSession(w http.ResponseWriter, r *http.Request) error {
	p, id := principalOf(r), r.PathValue("session_id")
	if err := a.auth.RevokeSession(r.Context(), p, id, clientOf(r)); err != nil {
		return err
	}
	if id == p.Session.ID {
		return a.endSession(w, r)
	}
	return noContent(w)
}

func (a account) revokeOtherSessions(w http.ResponseWriter, r *http.Request) error {
	if err := a.auth.RevokeOtherSessions(r.Context(), principalOf(r), clientOf(r)); err != nil {
		return err
	}
	return noContent(w)
}

func (a account) listTokens(w http.ResponseWriter, r *http.Request) error {
	p := principalOf(r)
	tokens, err := a.auth.Tokens(r.Context(), p)
	if err != nil {
		return err
	}
	var out items[tokenView]
	for _, t := range tokens {
		out.Items = append(out.Items, viewToken(t, p.User.Role))
	}
	return respond(w, http.StatusOK, out)
}

func (a account) createToken(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Name          string `json:"name"`
		Scope         string `json:"scope"`
		ExpiresInDays *int   `json:"expires_in_days"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	var bad invalid
	var ttl time.Duration
	bad.length("name", in.Name, 100)
	bad.require(in.Scope == "read" || in.Scope == "write", "scope", "invalid_format", "Must be read or write.")
	if days := in.ExpiresInDays; days != nil {
		bad.require(*days >= 1 && *days <= 3650, "expires_in_days", "out_of_range", "Must be 1 to 3650.")
		ttl = time.Duration(*days) * 24 * time.Hour
	}
	if err := bad.err(); err != nil {
		return err
	}
	p := principalOf(r)
	token, secret, err := a.auth.CreateToken(r.Context(), p, in.Name, in.Scope, ttl, clientOf(r))
	if errors.Is(err, auth.ErrScopeExceedsRole) {
		a.auth.Denied(r.Context(), p, "createMyToken", "scope_exceeds_role", clientOf(r))
	}
	if err != nil {
		return err
	}
	return respond(w, http.StatusCreated, struct {
		Token  tokenView `json:"token"`
		Secret string    `json:"secret"`
	}{viewToken(token, p.User.Role), secret})
}

func (a account) revokeToken(w http.ResponseWriter, r *http.Request) error {
	if err := a.auth.RevokeToken(r.Context(), principalOf(r), r.PathValue("token_id"), clientOf(r)); err != nil {
		return err
	}
	return noContent(w)
}
