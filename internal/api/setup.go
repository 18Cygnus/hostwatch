package api

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/mail"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/18cygnus/hostwatch/internal/auth"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/config"
	"github.com/18cygnus/hostwatch/internal/httpx"
	"github.com/18cygnus/hostwatch/internal/secrets"
	"github.com/18cygnus/hostwatch/internal/version"
)

const publicURLRule = "Must be an http or https origin with no path, such as https://hub.example.net. Write a non-ASCII name in its xn-- form."

func validTimezone(name string) bool {
	_, err := time.LoadLocation(name)
	return err == nil && !slices.Contains([]string{"", "Local", "localtime", "posixrules", "Factory"}, name) &&
		!strings.HasPrefix(name, "right/") && !strings.HasPrefix(name, "posix/")
}

var sharedSpace = netip.MustParsePrefix("100.64.0.0/10")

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
	if httpx.Scheme(r.Context()) == "https" {
		recovery := h.key.Recovery()
		out.RecoveryKey, out.Delivery = &recovery, "shown"
	} else {
		Announce(r.Context(), h.log, h.clock.Now(), "the recovery key is sent over HTTPS only; run hw master-key show on the hub machine, or docker exec <container> /hw master-key show")
	}
	return respond(w, http.StatusOK, out)
}

func Announce(ctx context.Context, log *slog.Logger, at time.Time, message string, attributes ...any) {
	record := slog.NewRecord(at, slog.LevelInfo, message, 0)
	record.Add(attributes...)
	if err := log.Handler().Handle(ctx, record); err != nil {
		log.Error("a line that must be in the log was not written", "error", err)
	}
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
	return !address.IsLoopback() && !address.IsPrivate() && !sharedSpace.Contains(address)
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
	publicURL, isOrigin := config.PublicOrigin(in.PublicURL)
	var bad invalid
	bad.require(in.RecoveryKeySaved, "recovery_key_saved", "required", "Confirm that the recovery key is saved.")
	address, err := mail.ParseAddress(email)
	bad.require(err == nil && address.Address == email && len(email) <= 254, "email", "invalid_format", "Must be an e-mail address.")
	bad.length("display_name", in.DisplayName, 100)
	if !auth.ValidPassword(in.Password) {
		bad = append(bad, passwordLength("password"))
	}
	bad.require(isOrigin, "public_url", "invalid_format", publicURLRule)
	bad.require(validTimezone(in.Timezone), "timezone", "invalid_format", "Must be an IANA time zone name.")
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
