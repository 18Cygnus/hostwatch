package api

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/18cygnus/hostwatch/internal/auth"
	"github.com/18cygnus/hostwatch/internal/ids"
	"github.com/18cygnus/hostwatch/internal/ingest"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/readmodel"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const (
	tokenActive  = "active"
	tokenExpired = "expired"
	tokenRevoked = "revoked"
)

type userRef struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
}

type enrolledHost struct {
	ID          string           `json:"id"`
	Name        string           `json:"name"`
	EnrolledAt  time.Time        `json:"enrolled_at"`
	FirstSeenAt *time.Time       `json:"first_seen_at"`
	Status      readmodel.Status `json:"status"`
}

type enrollmentView struct {
	ID           string           `json:"id"`
	Label        string           `json:"label"`
	TokenPrefix  string           `json:"token_prefix"`
	Status       string           `json:"status"`
	DefaultGroup *readmodel.Group `json:"default_group"`
	DefaultTags  []readmodel.Tag  `json:"default_tags"`
	AutoPing     bool             `json:"auto_ping"`
	CreatedBy    *userRef         `json:"created_by"`
	CreatedAt    time.Time        `json:"created_at"`
	ExpiresAt    time.Time        `json:"expires_at"`
	RevokedAt    *time.Time       `json:"revoked_at"`
	LastUsedAt   *time.Time       `json:"last_used_at"`
	UseCount     int              `json:"use_count"`
	Hosts        []enrolledHost   `json:"hosts"`
}

func viewEnrollment(now time.Time, t storeconfig.EnrollmentToken, tags []storeconfig.Tag) (enrollmentView, error) {
	var wanted []string
	if err := json.Unmarshal([]byte(t.TagIDsJSON), &wanted); err != nil {
		return enrollmentView{}, err
	}
	out := enrollmentView{ID: t.ID, Label: t.Label, TokenPrefix: t.Prefix, Status: tokenActive, AutoPing: t.AutoPing,
		CreatedAt: utc(t.CreatedAt), ExpiresAt: utc(t.ExpiresAt), RevokedAt: readmodel.UnixTime(t.RevokedAt),
		LastUsedAt: readmodel.UnixTime(t.LastUsedAt), UseCount: t.UseCount}
	switch {
	case t.RevokedAt != nil:
		out.Status = tokenRevoked
	case t.ExpiresAt <= now.Unix():
		out.Status = tokenExpired
	}
	if t.GroupID != "" {
		out.DefaultGroup = &readmodel.Group{ID: t.GroupID, Name: t.GroupName}
	}
	if t.CreatedBy != "" {
		out.CreatedBy = &userRef{t.CreatedBy, t.CreatedByName}
	}
	for _, tag := range tags {
		if slices.Contains(wanted, tag.ID) {
			out.DefaultTags = append(out.DefaultTags, readmodel.Tag{ID: tag.ID, Name: tag.Name, Color: tag.Color})
		}
	}
	return out, nil
}

func (v inventory) enrollments(ctx context.Context, tx *sqlitex.Tx, id string) ([]enrollmentView, error) {
	tokens, err := storeconfig.EnrollmentTokens(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	tags, err := storeconfig.Tags(ctx, tx)
	if err != nil {
		return nil, err
	}
	now := v.clock.Now()
	hosts, err := readmodel.Hosts(ctx, tx, "", now)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(hosts, func(a, b *readmodel.Host) int {
		return cmp.Or(b.CreatedAt.Compare(a.CreatedAt), strings.Compare(b.ID, a.ID))
	})
	enrolled := map[string][]enrolledHost{}
	for _, h := range hosts {
		if len(enrolled[h.TokenID]) < 50 {
			enrolled[h.TokenID] = append(enrolled[h.TokenID], enrolledHost{h.ID, h.Name, h.CreatedAt, h.FirstSeenAt, h.Status})
		}
	}
	out := make([]enrollmentView, len(tokens))
	for i, t := range tokens {
		if out[i], err = viewEnrollment(now, t, tags); err != nil {
			return nil, err
		}
		out[i].Hosts = enrolled[t.ID]
	}
	return out, nil
}

func (v inventory) listEnrollmentTokens(w http.ResponseWriter, r *http.Request) error {
	status := r.URL.Query().Get("status")
	if !slices.Contains([]string{"", tokenActive, tokenExpired, tokenRevoked}, status) {
		return errBody
	}
	var views []enrollmentView
	if err := v.read(r, func(tx *sqlitex.Tx) (err error) {
		views, err = v.enrollments(r.Context(), tx, "")
		return err
	}); err != nil {
		return err
	}
	if status != "" {
		views = slices.DeleteFunc(views, func(t enrollmentView) bool { return t.Status != status })
	}
	out, err := paginate(r, views, func(t enrollmentView) string { return fmt.Sprintf("%020d%s", math.MaxInt64-t.CreatedAt.Unix(), t.ID) })
	if err != nil {
		return err
	}
	return respond(w, http.StatusOK, out)
}

func (v inventory) getEnrollmentToken(w http.ResponseWriter, r *http.Request) error {
	var views []enrollmentView
	if err := v.read(r, func(tx *sqlitex.Tx) (err error) {
		views, err = v.enrollments(r.Context(), tx, r.PathValue("enrollment_token_id"))
		return err
	}); err != nil {
		return err
	}
	if len(views) == 0 {
		return storeconfig.ErrNotFound
	}
	return respond(w, http.StatusOK, views[0])
}

type installView struct {
	HubURL           string  `json:"hub_url"`
	InstallScriptURL string  `json:"install_script_url"`
	Group            *string `json:"group"`
	OneLiner         string  `json:"one_liner"`
	DockerCompose    string  `json:"docker_compose"`
}

func (v inventory) createEnrollmentToken(w http.ResponseWriter, r *http.Request) error {
	var body notNull[struct {
		Label    notNull[string]   `json:"label"`
		TTL      notNull[int]      `json:"ttl_seconds"`
		GroupID  *string           `json:"default_group_id"`
		TagIDs   notNull[[]string] `json:"default_tag_ids"`
		AutoPing notNull[bool]     `json:"auto_ping"`
	}]
	if err := decode(r, &body); err != nil {
		return err
	}
	in := body.value
	label, tags, autoPing := "", []string{}, in.AutoPing.value != nil && *in.AutoPing.value
	var bad invalid
	if in.Label.value != nil {
		label = *in.Label.value
		bad.require(utf8.RuneCountInString(label) <= 100, "label", "too_long", "Must be at most 100 characters.")
		bad.noNUL("label", label)
	}
	if ttl := in.TTL.value; ttl != nil {
		bad.require(slices.Contains([]int{900, 3600, 86400}, *ttl), "ttl_seconds", "out_of_range", "Must be 900, 3600 or 86400.")
	}
	if in.TagIDs.value != nil {
		tags = *in.TagIDs.value
		bad.tagList("default_tag_ids", tags)
	}
	if err := bad.err(); err != nil {
		return err
	}
	ctx := r.Context()
	secret, hash := ingest.NewSecret("hwe_")
	var publicURL string
	var view enrollmentView
	err := v.write(ctx, func(tx *sqlitex.Tx, now time.Time) error {
		if by, err := storeconfig.UserByID(ctx, tx, principalOf(r).User.ID); err != nil {
			return err
		} else if !auth.ActiveAdmin(by) {
			return refuse(http.StatusForbidden, "forbidden")
		}
		settings, err := storeconfig.ReadAgentSettings(ctx, tx)
		if err != nil {
			return err
		}
		if publicURL = settings.PublicURL; publicURL == "" {
			return refusal{Status: http.StatusUnprocessableEntity, Code: "invalid_config", Detail: "Set public_url in Settings before you add a host."}
		}
		list, err := knownTags(ctx, tx, "default_tag_ids", tags)
		if err != nil {
			return err
		}
		if in.GroupID != nil {
			if _, err := groupByID(ctx, tx, *in.GroupID); err != nil {
				return unknownGroup(err)
			}
		}
		ttl := *cmp.Or(in.TTL.value, &settings.EnrollmentTTL)
		token := storeconfig.EnrollmentToken{ID: ids.New(ids.Token, now), Label: label, Prefix: secret[:8],
			GroupID: *cmp.Or(in.GroupID, new(string)), TagIDsJSON: list, AutoPing: autoPing, CreatedBy: principalOf(r).User.ID,
			CreatedAt: now.Unix(), ExpiresAt: now.Unix() + int64(ttl)}
		if err := storeconfig.InsertEnrollmentToken(ctx, tx, token, hash); err != nil {
			return err
		}
		saved, err := storeconfig.EnrollmentTokens(ctx, tx, token.ID)
		if err != nil {
			return err
		}
		known, err := storeconfig.Tags(ctx, tx)
		if err != nil {
			return err
		}
		if view, err = viewEnrollment(now, saved[0], known); err != nil {
			return err
		}
		return audited(tx, r, now, "enrollment_token.create", "enrollment_token", token.ID,
			map[string]any{"token_prefix": token.Prefix, "ttl_seconds": ttl, "auto_ping": autoPing})
	})
	if err != nil {
		return err
	}
	return respond(w, http.StatusCreated, struct {
		Token   enrollmentView `json:"token"`
		Secret  string         `json:"secret"`
		Install installView    `json:"install"`
	}{view, secret, snippets(publicURL, secret, view.DefaultGroup)})
}

func (v inventory) revokeEnrollmentToken(w http.ResponseWriter, r *http.Request) error {
	ctx, id := r.Context(), r.PathValue("enrollment_token_id")
	if err := v.write(ctx, func(tx *sqlitex.Tx, now time.Time) error {
		tokens, err := storeconfig.EnrollmentTokens(ctx, tx, id)
		if err != nil {
			return err
		}
		if len(tokens) == 0 {
			return storeconfig.ErrNotFound
		}
		if tokens[0].RevokedAt != nil {
			return nil
		}
		if err := storeconfig.RevokeEnrollmentToken(ctx, tx, id, now.Unix()); err != nil {
			return err
		}
		return audited(tx, r, now, "enrollment_token.revoke", "enrollment_token", id, map[string]any{"token_prefix": tokens[0].Prefix})
	}); err != nil {
		return err
	}
	return noContent(w)
}
