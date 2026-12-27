package api

import (
	"cmp"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/18cygnus/hostwatch/internal/auth"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
)

const roleRule = "Must be admin or viewer."

func (f *invalid) role(role string) {
	f.require(role == "admin" || role == "viewer", "role", "invalid_format", roleRule)
}

func newestFirst(at time.Time, id string) string {
	return fmt.Sprintf("%020d%s", math.MaxInt64-at.Unix(), id)
}

func sendPage[T any](w http.ResponseWriter, r *http.Request, all []T, key func(T) string) error {
	out, err := paginate(r, all, key)
	if err != nil {
		return err
	}
	return respond(w, http.StatusOK, out)
}

func (a account) listUsers(w http.ResponseWriter, r *http.Request) error {
	users, err := a.auth.Users(r.Context())
	if err != nil {
		return err
	}
	q := strings.ToLower(r.URL.Query().Get("q"))
	var out []userView
	for _, u := range users {
		if strings.Contains(u.Email, q) || strings.Contains(strings.ToLower(u.DisplayName), q) {
			out = append(out, viewUser(u))
		}
	}
	return sendPage(w, r, out, func(u userView) string { return fmt.Sprintf("%020d%s", u.CreatedAt.Unix(), u.ID) })
}

func (a account) getUser(w http.ResponseWriter, r *http.Request) error {
	u, err := a.auth.User(r.Context(), r.PathValue("user_id"))
	if err != nil {
		return err
	}
	return respond(w, http.StatusOK, viewUser(u))
}

func (a account) updateUser(w http.ResponseWriter, r *http.Request) error {
	var body notNull[struct {
		Role        notNull[string] `json:"role"`
		Disabled    notNull[bool]   `json:"disabled"`
		DisplayName notNull[string] `json:"display_name"`
	}]
	if err := decode(r, &body); err != nil {
		return err
	}
	change := auth.UserChange{Role: body.value.Role.value, DisplayName: body.value.DisplayName.value, Disabled: body.value.Disabled.value}
	var bad invalid
	if change.Role != nil {
		bad.role(*change.Role)
	}
	if change.DisplayName != nil {
		bad.displayName(*change.DisplayName)
	}
	if err := bad.err(); err != nil {
		return err
	}
	u, revoked, err := a.auth.UpdateUser(r.Context(), principalOf(r), r.PathValue("user_id"), change, clientOf(r))
	if err != nil {
		return err
	}
	return respond(w, http.StatusOK, struct {
		userView
		RevokedInvites          int64 `json:"revoked_invites"`
		RevokedAPITokens        int64 `json:"revoked_api_tokens"`
		RevokedEnrollmentTokens int64 `json:"revoked_enrollment_tokens"`
	}{viewUser(u), revoked.Invites, revoked.APITokens, revoked.EnrollmentTokens})
}

func (a account) revokeUserSessions(w http.ResponseWriter, r *http.Request) error {
	if err := a.auth.RevokeUserSessions(r.Context(), principalOf(r), r.PathValue("user_id"), clientOf(r)); err != nil {
		return err
	}
	return noContent(w)
}

func (a account) listAllTokens(w http.ResponseWriter, r *http.Request) error {
	tokens, roles, err := a.auth.AllTokens(r.Context())
	if err != nil {
		return err
	}
	owner := r.URL.Query().Get("user_id")
	var out []tokenView
	for _, t := range tokens {
		if owner == "" || t.UserID == owner {
			out = append(out, viewToken(t, roles[t.UserID]))
		}
	}
	return sendPage(w, r, out, func(t tokenView) string { return newestFirst(t.CreatedAt, t.ID) })
}

func (a account) revokeAnyToken(w http.ResponseWriter, r *http.Request) error {
	if err := a.auth.RevokeAnyToken(r.Context(), principalOf(r), r.PathValue("token_id"), clientOf(r)); err != nil {
		return err
	}
	return noContent(w)
}

type inviteView struct {
	ID          string     `json:"id"`
	TokenPrefix string     `json:"token_prefix"`
	Role        string     `json:"role"`
	Email       *string    `json:"email"`
	Status      string     `json:"status"`
	CreatedBy   *userRef   `json:"created_by"`
	CreatedAt   time.Time  `json:"created_at"`
	ExpiresAt   time.Time  `json:"expires_at"`
	UsedAt      *time.Time `json:"used_at"`
	UsedBy      *userRef   `json:"used_by"`
}

func refTo(id, name string) *userRef {
	if id == "" {
		return nil
	}
	return &userRef{id, name}
}

func viewInvite(i storeconfig.Invite, now time.Time) inviteView {
	return inviteView{i.ID, i.Prefix, i.Role, optional(i.Email), auth.InviteStatus(i, now), refTo(i.CreatedBy, i.CreatedByName),
		stamp(i.CreatedAt), stamp(i.ExpiresAt), optionalTime(i.UsedAt), refTo(i.UsedBy, i.UsedByName)}
}

func (a account) listInvites(w http.ResponseWriter, r *http.Request) error {
	status := r.URL.Query().Get("status")
	if !slices.Contains([]string{"", "pending", "used", "expired", "revoked"}, status) {
		return errBody
	}
	invites, err := a.auth.Invites(r.Context())
	if err != nil {
		return err
	}
	now := a.clock.Now()
	var out []inviteView
	for _, i := range invites {
		if view := viewInvite(i, now); status == "" || view.Status == status {
			out = append(out, view)
		}
	}
	return sendPage(w, r, out, func(i inviteView) string { return newestFirst(i.CreatedAt, i.ID) })
}

func (a account) createInvite(w http.ResponseWriter, r *http.Request) error {
	var body notNull[struct {
		Role  string       `json:"role"`
		Email *string      `json:"email"`
		TTL   notNull[int] `json:"ttl_hours"`
	}]
	if err := decode(r, &body); err != nil {
		return err
	}
	in := body.value
	var bad invalid
	var email string
	var ttl time.Duration
	bad.role(in.Role)
	if in.Email != nil {
		var ok bool
		email, ok = auth.Email(*in.Email)
		bad.require(ok, "email", "invalid_format", emailRule)
	}
	if hours := in.TTL.value; hours != nil {
		bad.require(*hours >= 1 && *hours <= 8760, "ttl_hours", "out_of_range", "Must be 1 to 8760.")
		ttl = time.Duration(*hours) * time.Hour
	}
	if err := bad.err(); err != nil {
		return err
	}
	made, err := a.auth.CreateInvite(r.Context(), principalOf(r), in.Role, email, ttl, clientOf(r))
	if err != nil {
		return err
	}
	return respond(w, http.StatusCreated, struct {
		Invite inviteView `json:"invite"`
		Secret string     `json:"secret"`
		URL    string     `json:"url"`
	}{viewInvite(made.Invite, a.clock.Now()), made.Secret, made.PublicURL + "/invite#token=" + made.Secret})
}

func (a account) revokeInvite(w http.ResponseWriter, r *http.Request) error {
	if err := a.auth.RevokeInvite(r.Context(), principalOf(r), r.PathValue("invite_id"), clientOf(r)); err != nil {
		return err
	}
	return noContent(w)
}

func (a account) previewInvite(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Token string `json:"token"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	i, err := a.auth.Invite(r.Context(), in.Token)
	if err != nil {
		return err
	}
	return respond(w, http.StatusOK, struct {
		Role      string    `json:"role"`
		Email     *string   `json:"email"`
		ExpiresAt time.Time `json:"expires_at"`
	}{i.Role, optional(i.Email), stamp(i.ExpiresAt)})
}

func (a account) acceptInvite(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Token       string  `json:"token"`
		Email       *string `json:"email"`
		DisplayName string  `json:"display_name"`
		Password    string  `json:"password"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	var bad invalid
	bad.displayName(in.DisplayName)
	if !auth.ValidPassword(in.Password) {
		bad = append(bad, passwordLength("password"))
	}
	if err := bad.err(); err != nil {
		return err
	}
	invite, err := a.auth.Invite(r.Context(), in.Token)
	if err != nil {
		return err
	}
	email, ok := auth.Email(*cmp.Or(in.Email, &invite.Email))
	bad.require(ok, "email", "invalid_format", emailRule)
	bad.require(invite.Email == "" || email == invite.Email, "email", "invalid_format", "Must be the address the invite was made for.")
	if err := bad.err(); err != nil {
		return err
	}
	issued, err := a.auth.Accept(r.Context(), auth.Acceptance{Token: in.Token, Email: email, DisplayName: in.DisplayName,
		Password: in.Password, OldSecrets: sessionSecrets(r)}, clientOf(r))
	if err != nil {
		return err
	}
	return signedIn(w, http.StatusCreated, issued)
}
