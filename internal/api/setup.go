package api

import (
	"cmp"
	"errors"
	"log/slog"
	"net/http"
	"net/mail"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/18cygnus/hostwatch/internal/auth"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/httpx"
	"github.com/18cygnus/hostwatch/internal/secrets"
	"github.com/18cygnus/hostwatch/internal/version"
)

type setup struct {
	account
	key       secrets.Key
	suggested string
}

func SetupHandlers(s *auth.Service, c clock.Clock, log *slog.Logger, key secrets.Key, suggestedPublicURL string) map[string]http.Handler {
	h := setup{account{s, c, log}, key, suggestedPublicURL}
	return h.handlers(map[string]func(http.ResponseWriter, *http.Request) error{
		"getSetupStatus": h.status,
		"getRecoveryKey": h.whileOpen(h.recoveryKey),
		"bootstrapHub":   h.whileOpen(h.bootstrap),
	})
}

func (h setup) whileOpen(next func(http.ResponseWriter, *http.Request) error) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		if err := h.auth.SetupOpen(r.Context()); err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		return next(w, r)
	}
}

func (h setup) status(w http.ResponseWriter, r *http.Request) error {
	out := struct {
		NeedsSetup         bool   `json:"needs_setup"`
		Version            string `json:"version"`
		HTTPS              *bool  `json:"https,omitzero"`
		SuggestedPublicURL string `json:"suggested_public_url,omitzero"`
	}{Version: version.Version}
	switch err := h.auth.SetupOpen(r.Context()); {
	case err == nil:
		https := httpx.Scheme(r.Context()) == "https"
		out.NeedsSetup, out.HTTPS = true, &https
		out.SuggestedPublicURL = cmp.Or(h.suggested, httpx.Scheme(r.Context())+"://"+r.Host)
	case !errors.Is(err, auth.ErrSetupCompleted):
		return err
	}
	return respond(w, http.StatusOK, out)
}

func (h setup) checkCode(w http.ResponseWriter, r *http.Request, code string) error {
	quota, err := h.auth.CheckSetupCode(r.Context(), code, clientOf(r))
	if errors.Is(err, auth.ErrLocked) {
		quotaHeaders(w, quota)
	}
	return err
}

func keyMayBeSent(r *http.Request) bool {
	if httpx.Scheme(r.Context()) == "https" {
		return true
	}
	for _, name := range []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Real-Ip"} {
		if _, forwarded := r.Header[name]; forwarded {
			return false
		}
	}
	return loopbackPeer(r)
}

func (h setup) recoveryKey(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		SetupCode string `json:"setup_code"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	if err := h.checkCode(w, r, in.SetupCode); err != nil {
		return err
	}
	out := struct {
		RecoveryKey *string `json:"recovery_key"`
		Delivery    string  `json:"delivery"`
		KeyID       string  `json:"key_id"`
	}{Delivery: "cli", KeyID: h.key.ID()}
	if keyMayBeSent(r) {
		recovery := h.key.Recovery()
		out.RecoveryKey, out.Delivery = &recovery, "shown"
	}
	return respond(w, http.StatusOK, out)
}

func publicOrigin(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.Path != "" && u.Path != "/" || u.RawQuery != "" || u.ForceQuery || strings.Contains(raw, "#") {
		return "", false
	}
	return u.Scheme + "://" + strings.ToLower(u.Host), true
}

func InsecurePublicURL(publicURL string) bool {
	u, err := url.Parse(publicURL)
	if err != nil || u.Scheme != "http" {
		return false
	}
	address, err := netip.ParseAddr(u.Hostname())
	if err != nil {
		return !strings.EqualFold(u.Hostname(), "localhost")
	}
	return !address.IsLoopback() && !address.IsPrivate()
}

func (h setup) bootstrap(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		SetupCode        string `json:"setup_code"`
		RecoveryKeySaved bool   `json:"recovery_key_saved"`
		Email            string `json:"email"`
		DisplayName      string `json:"display_name"`
		Password         string `json:"password"`
		PublicURL        string `json:"public_url"`
		Timezone         string `json:"timezone"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	if err := h.checkCode(w, r, in.SetupCode); err != nil {
		return err
	}
	email := strings.ToLower(strings.TrimSpace(in.Email))
	publicURL, isOrigin := publicOrigin(in.PublicURL)
	_, zoneErr := time.LoadLocation(in.Timezone)
	var bad invalid
	bad.require(in.RecoveryKeySaved, "recovery_key_saved", "required", "Confirm that the recovery key is saved.")
	address, err := mail.ParseAddress(email)
	bad.require(err == nil && address.Address == email && len(email) <= 254, "email", "invalid_format", "Must be an e-mail address.")
	bad.length("display_name", in.DisplayName, 100)
	if !auth.ValidPassword(in.Password) {
		bad = append(bad, passwordLength("password"))
	}
	bad.require(isOrigin, "public_url", "invalid_format", "Must be an http or https origin, such as https://hub.example.net.")
	bad.require(zoneErr == nil && in.Timezone != "" && in.Timezone != "Local", "timezone", "invalid_format", "Must be an IANA time zone name.")
	if err := bad.err(); err != nil {
		return err
	}
	issued, err := h.auth.Bootstrap(r.Context(), auth.Setup{Code: in.SetupCode, Email: email, DisplayName: in.DisplayName,
		Password: in.Password, PublicURL: publicURL, Timezone: in.Timezone}, clientOf(r))
	if err != nil {
		return err
	}
	if InsecurePublicURL(publicURL) {
		h.log.Warn("public_url is plain HTTP on a public address; put the hub behind HTTPS", "public_url", publicURL)
	}
	return signedIn(w, http.StatusCreated, issued)
}
