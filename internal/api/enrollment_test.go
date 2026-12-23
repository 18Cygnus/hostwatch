package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/ingest"
)

type createdToken struct {
	Token   enrollmentView `json:"token"`
	Secret  string         `json:"secret"`
	Install installView    `json:"install"`
}

func (f *fleet) token(t *testing.T, body string) createdToken {
	t.Helper()
	f.clock.Advance(6 * time.Minute)
	return into[createdToken](t, f.call(t, "/api/v1/enrollment-tokens", request{method: "POST", body: body, as: f.admin}), 201)
}

func TestFR_HOST_03_1_2_3_5_H4_7_FR_CHECK_13_1_EnrollmentTokens(t *testing.T) {
	f := newFleet(t)
	group, tag := f.group(t, "Production"), f.tag(t, "db")
	made := f.token(t, `{"label":"db servers","default_group_id":"`+group.ID+`","default_tag_ids":["`+tag.ID+`"]}`)
	secret, token := made.Secret, made.Token
	if !strings.HasPrefix(secret, "hwe_") || len(secret) != 47 || token.TokenPrefix != secret[:8] || token.Status != "active" ||
		token.AutoPing || token.ExpiresAt.Sub(token.CreatedAt) != time.Hour || token.UseCount != 0 || token.DefaultGroup.Name != "Production" ||
		len(token.DefaultTags) != 1 || token.CreatedBy == nil || *made.Install.Group != "Production" {
		t.Fatalf("%+v %q", token, secret)
	}
	one, two := f.enroll(t, secret, "db"), f.enroll(t, secret, "db")
	got := into[enrollmentView](t, f.get(t, "/api/v1/enrollment-tokens/{enrollment_token_id}", "/api/v1/enrollment-tokens/"+token.ID, f.admin), 200)
	if got.UseCount != 2 || got.LastUsedAt == nil || len(got.Hosts) != 2 || got.Hosts[0].ID != two.HostID || got.Hosts[1].ID != one.HostID ||
		got.Hosts[0].Status != "pending" || got.Hosts[0].FirstSeenAt != nil {
		t.Fatalf("%+v", got)
	}
	if err := f.push(t, two.HostID); err != nil {
		t.Fatal(err)
	}
	got = into[enrollmentView](t, f.get(t, "/api/v1/enrollment-tokens/{enrollment_token_id}", "/api/v1/enrollment-tokens/"+token.ID, f.admin), 200)
	if got.Hosts[0].Status != "ok" || got.Hosts[0].FirstSeenAt == nil {
		t.Errorf("%+v", got.Hosts)
	}
	if h := f.host(t, one.HostID); h.Group.ID != group.ID || len(h.Tags) != 1 || h.Name != "db" || f.host(t, two.HostID).Name != "db-2" {
		t.Error(h)
	}

	short, day := f.token(t, `{"ttl_seconds":900,"auto_ping":true}`), f.token(t, `{"ttl_seconds":86400}`)
	if !short.Token.AutoPing || short.Token.ExpiresAt.Sub(short.Token.CreatedAt) != 15*time.Minute ||
		day.Token.ExpiresAt.Sub(day.Token.CreatedAt) != 24*time.Hour || short.Token.DefaultGroup != nil {
		t.Error(short.Token, day.Token)
	}
	f.send(t, "DELETE", "/api/v1/enrollment-tokens/{enrollment_token_id}", "/api/v1/enrollment-tokens/"+day.Token.ID, "", 204)
	f.send(t, "DELETE", "/api/v1/enrollment-tokens/{enrollment_token_id}", "/api/v1/enrollment-tokens/"+day.Token.ID, "", 204)
	f.send(t, "DELETE", "/api/v1/enrollment-tokens/{enrollment_token_id}", "/api/v1/enrollment-tokens/tok_00000000000000000000000000", "", 404)
	if err := f.agents.CheckToken(t.Context(), day.Secret); !errors.Is(err, ingest.ErrTokenRevoked) {
		t.Error(err)
	}
	f.clock.Advance(16 * time.Minute)
	if err := f.agents.CheckToken(t.Context(), short.Secret); !errors.Is(err, ingest.ErrTokenExpired) {
		t.Error(err)
	}
	for status, want := range map[string]string{"active": token.ID, "expired": short.Token.ID, "revoked": day.Token.ID} {
		list := into[listPage[enrollmentView]](t, f.get(t, "/api/v1/enrollment-tokens", "/api/v1/enrollment-tokens?status="+status, f.admin), 200)
		if len(list.Items) != 1 || list.Items[0].ID != want || list.Items[0].Status != status {
			t.Error(status, list.Items)
		}
	}

	var seen []string
	url := "/api/v1/enrollment-tokens?limit=1"
	for next := url; next != ""; {
		page := into[listPage[enrollmentView]](t, f.get(t, "/api/v1/enrollment-tokens", next, f.admin), 200)
		for _, item := range page.Items {
			seen = append(seen, item.ID)
		}
		next = ""
		if page.NextCursor != nil {
			next = url + "&cursor=" + *page.NextCursor
		}
	}
	if !slices.Equal(seen, []string{day.Token.ID, short.Token.ID, token.ID}) {
		t.Error("newest first, one per page:", seen)
	}

	listed := f.get(t, "/api/v1/enrollment-tokens", "", f.admin).Body.String() +
		f.get(t, "/api/v1/enrollment-tokens/{enrollment_token_id}", "/api/v1/enrollment-tokens/"+token.ID, f.admin).Body.String()
	for _, s := range []string{secret, short.Secret, day.Secret} {
		for place, text := range map[string]string{"responses": listed, "database": f.dump(t), "log": f.logs.String()} {
			if strings.Contains(text, s) {
				t.Errorf("a token secret is in the %s", place)
			}
		}
	}
	want := []string{"enrollment_token.create ok 1 enrollment_token 1", "enrollment_token.revoke ok 1 enrollment_token 1"}
	rows := f.auditRows(t)
	for _, w := range want {
		if !slices.Contains(rows, w) {
			t.Error("audit is missing", w)
		}
	}
	if n := len(f.strings(t, "SELECT id FROM audit_events WHERE action = 'enrollment_token.revoke'")); n != 1 {
		t.Error("revoke audited", n, "times")
	}

	for body, want := range map[string]int{
		`{"ttl_seconds":60}`: 422, `{"ttl_seconds":null}`: 400, `{"default_group_id":null}`: 201,
		`{"default_group_id":"grp_00000000000000000000000000"}`:  422,
		`{"default_tag_ids":["tag_00000000000000000000000000"]}`: 422,
		`{"label":"` + strings.Repeat("é", 101) + `"}`:           422,
		`{"label":"a\u0000b"}`:                                   422,
		`{"label":"` + strings.Repeat("é", 100) + `"}`:           201,
	} {
		f.clock.Advance(6 * time.Minute)
		f.send(t, "POST", "/api/v1/enrollment-tokens", "", body, want)
	}
	f.setPublicURL(t, "")
	f.clock.Advance(6 * time.Minute)
	req := request{method: "POST", url: "/api/v1/enrollment-tokens", body: `{}`, as: f.admin}
	if rec := f.do(req); rec.Code != 422 || code(rec) != "invalid_config" || !strings.Contains(rec.Body.String(), "public_url in Settings") {
		t.Error(rec.Code, rec.Body)
	}
}

func TestFR_HOST_03_B2_LimitsDefaultsAndTheLastSecondOfAToken(t *testing.T) {
	f := newFleet(t)
	var tags []string
	for i := range 21 {
		tags = append(tags, fmt.Sprintf("tag_%026d", i))
		f.exec(t, "INSERT INTO tags (id, name) VALUES (?, ?)", tags[i], fmt.Sprintf("t%d", i))
	}
	for _, list := range [][]string{tags, {tags[0], tags[0]}} {
		body, _ := json.Marshal(map[string]any{"default_tag_ids": list})
		f.clock.Advance(6 * time.Minute)
		f.send(t, "POST", "/api/v1/enrollment-tokens", "", string(body), 422)
	}
	if rec := f.get(t, "/api/v1/enrollment-tokens", "/api/v1/enrollment-tokens?status=used", f.admin); rec.Code != 400 {
		t.Error("unknown status filter:", rec.Code)
	}

	f.exec(t, "UPDATE hub_settings SET enrollment_token_ttl_seconds = 900")
	f.exec(t, "UPDATE users SET display_name = 'Ada L.'")
	made := f.token(t, `{"label":"web servers"}`)
	token := made.Token
	if token.ExpiresAt.Sub(token.CreatedAt) != 15*time.Minute || token.Label != "web servers" || token.CreatedBy.DisplayName != "Ada L." {
		t.Errorf("%+v %+v", token, token.CreatedBy)
	}
	for i := range 51 {
		f.exec(t, "INSERT INTO hosts (id, name, agent_secret_hash, created_via_token_id, created_at) VALUES (?, ?, ?, ?, ?)",
			fmt.Sprintf("hst_%026d", i), fmt.Sprintf("h%02d", i), fmt.Sprintf("%064d", i), token.ID, i+1)
	}
	view := func() enrollmentView {
		return into[enrollmentView](t, f.call(t, "/api/v1/enrollment-tokens/{enrollment_token_id}",
			request{method: "GET", url: "/api/v1/enrollment-tokens/" + token.ID, as: f.admin}), 200)
	}
	f.clock.Advance(token.ExpiresAt.Sub(f.clock.Now()) - time.Second)
	if got := view(); got.Status != "active" || len(got.Hosts) != 50 || got.Hosts[0].Name != "h50" || got.Hosts[49].Name != "h01" {
		t.Error(got.Status, len(got.Hosts))
	}
	f.clock.Advance(time.Second)
	if got := view(); got.Status != "expired" {
		t.Error("at expires_at the list says", got.Status)
	}
	if err := f.agents.CheckToken(t.Context(), made.Secret); !errors.Is(err, ingest.ErrTokenExpired) {
		t.Error("at expires_at enroll says", err)
	}

	revoked := f.token(t, `{}`).Token
	f.send(t, "DELETE", "/api/v1/enrollment-tokens/{enrollment_token_id}", "/api/v1/enrollment-tokens/"+revoked.ID, "", 204)
	f.clock.Advance(time.Hour)
	token.ID = revoked.ID
	if got := view(); got.Status != "revoked" {
		t.Error("revoked, then expired:", got.Status)
	}
	got := f.strings(t, "SELECT meta_json FROM audit_events WHERE action = 'enrollment_token.revoke'")
	if !slices.Equal(got, []string{`{"token_prefix":"` + revoked.TokenPrefix + `"}`}) {
		t.Error(got)
	}
}
