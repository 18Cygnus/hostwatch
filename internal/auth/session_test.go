package auth

import (
	"context"
	"encoding/base64"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
)

func TestFR_AUTH_01_1_LoginIssuesASession(t *testing.T) {
	h := newHarness(t)
	u := h.addUser(t, "ada@example.test", "admin", password)
	got, _, err := h.Login(t.Context(), "  ADA@example.test ", password, nil, client)
	if err != nil || got.User.ID != u.ID || got.Session.CSRFToken == "" || got.User.LastLoginAt.IsZero() {
		t.Fatalf("%+v %v", got, err)
	}
	p, err := h.Session(t.Context(), got.Secret)
	if err != nil || p.User.ID != u.ID || p.Session.ID != got.Session.ID || p.Session.IP != client.IP || p.Session.UserAgent != client.UserAgent {
		t.Fatalf("%+v %v", p, err)
	}
}

func TestFR_AUTH_01_2_UnknownWrongAndDisabledFailTheSameWay(t *testing.T) {
	h := newHarness(t)
	h.addUser(t, "ada@example.test", "admin", password)
	u := h.addUser(t, "bob@example.test", "viewer", password)
	h.exec(t, "UPDATE users SET disabled_at = 1 WHERE id = ?", u.ID)
	for name, c := range map[string][2]string{
		"unknown":  {"nobody@example.test", password},
		"wrong":    {"ada@example.test", otherPw},
		"disabled": {"bob@example.test", password},
	} {
		got, quota, err := h.Login(t.Context(), c[0], c[1], nil, from(name))
		if !errors.Is(err, ErrInvalidCredentials) || got.Secret != "" || quota.Remaining != 4 {
			t.Errorf("%s: %v %+v", name, err, quota)
		}
	}
}

func TestFR_AUTH_01_2_AC_SEC_01_S1_07_TimingDoesNotRevealTheAccount(t *testing.T) {
	h := newHarness(t)
	h.addUser(t, "ada@example.test", "admin", password)
	u := h.addUser(t, "bob@example.test", "viewer", password)
	h.exec(t, "UPDATE users SET disabled_at = 1 WHERE id = ?", u.ID)
	cases := [][2]string{{"nobody@example.test", otherPw}, {"ada@example.test", otherPw}, {"bob@example.test", password}}
	samples := make([][]time.Duration, len(cases))
	const rounds = 200
	for i := range rounds {
		for j := range cases {
			k := (i + j) % len(cases)
			h.advance(time.Hour)
			start := time.Now()
			_, _, err := h.Login(t.Context(), cases[k][0], cases[k][1], nil, client)
			samples[k] = append(samples[k], time.Since(start))
			if !errors.Is(err, ErrInvalidCredentials) {
				t.Fatal(err)
			}
		}
	}
	median := func(d []time.Duration) time.Duration { return slices.Sorted(slices.Values(d))[len(d)/2] }
	unknown := median(samples[0])
	for k := 1; k < len(cases); k++ {
		apart := make([]time.Duration, rounds)
		for i, took := range samples[k] {
			apart[i] = took - samples[0][i]
		}
		shift := median(apart)
		t.Logf("%s: median %v, unknown e-mail %v, median difference within a round %v", cases[k][0], median(samples[k]), unknown, shift)
		if shift.Abs() > unknown/5 {
			t.Errorf("%s takes %v longer than an unknown e-mail (%v) in the same round", cases[k][0], shift, unknown)
		}
	}
}

func TestFR_AUTH_01_3_UserWithoutPasswordHashCannotLogIn(t *testing.T) {
	h := newHarness(t)
	h.addUser(t, "oidc@example.test", "admin", "")
	for _, pw := range []string{"", password} {
		if _, _, err := h.Login(t.Context(), "oidc@example.test", pw, nil, client); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatal(err)
		}
	}
}

func TestFR_AUTH_02_1_OnlyHashesOfSessionIDsAreStored(t *testing.T) {
	h := newHarness(t)
	h.addUser(t, "ada@example.test", "admin", password)
	got := h.login(t, "ada@example.test")
	raw, err := base64.RawURLEncoding.DecodeString(got.Secret)
	if err != nil || len(raw) != 32 {
		t.Fatalf("session id is not 256 bits: %d %v", len(raw), err)
	}
	for _, row := range h.strings(t, "SELECT id || '|' || user_id || '|' || token_hash || '|' || csrf_token FROM sessions") {
		if strings.Contains(row, got.Secret) || !strings.Contains(row, digest(got.Secret)) {
			t.Fatalf("row %q", row)
		}
	}
}

func TestFR_AUTH_02_2_IdleAndAbsoluteExpiry(t *testing.T) {
	h := newHarness(t)
	h.addUser(t, "ada@example.test", "admin", password)
	idle := h.login(t, "ada@example.test").Secret
	h.advance(7*24*time.Hour - time.Second)
	if _, err := h.Session(t.Context(), idle); err != nil {
		t.Fatal(err)
	}
	h.advance(7 * 24 * time.Hour)
	if _, err := h.Session(t.Context(), idle); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("idle session: %v", err)
	}

	busy := h.login(t, "ada@example.test").Secret
	for range 29 {
		h.advance(24 * time.Hour)
		if _, err := h.Session(t.Context(), busy); err != nil {
			t.Fatal(err)
		}
	}
	h.advance(24 * time.Hour)
	if _, err := h.Session(t.Context(), busy); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("absolute expiry: %v", err)
	}
}

func TestFR_AUTH_02_S1_09_LastSeenMovesAtMostEveryFiveMinutes(t *testing.T) {
	h := newHarness(t)
	h.addUser(t, "ada@example.test", "admin", password)
	secret := h.login(t, "ada@example.test").Secret
	seen := func() string { return h.strings(t, "SELECT last_seen_at FROM sessions")[0] }
	first := seen()
	h.advance(5*time.Minute - time.Second)
	h.Session(t.Context(), secret)
	if seen() != first {
		t.Fatal("moved too early")
	}
	h.advance(time.Second)
	h.Session(t.Context(), secret)
	if seen() == first {
		t.Fatal("did not move after five minutes")
	}
}

func TestFR_AUTH_02_3_RevokedSessionIsRefusedOnTheNextRequest(t *testing.T) {
	h := newHarness(t)
	h.addUser(t, "ada@example.test", "admin", password)
	got := h.login(t, "ada@example.test")
	h.exec(t, "UPDATE sessions SET revoked_at = 1, revoked_reason = 'admin'")
	if _, err := h.Session(t.Context(), got.Secret); !errors.Is(err, ErrUnauthenticated) {
		t.Fatal(err)
	}
}

func TestFR_AUTH_02_5_AC_SEC_02_LoginDiscardsTheOldSession(t *testing.T) {
	h := newHarness(t)
	h.addUser(t, "ada@example.test", "admin", password)
	old := h.login(t, "ada@example.test")
	fresh, _, err := h.Login(t.Context(), "ada@example.test", password, []string{"planted", old.Secret}, client)
	if err != nil || fresh.Secret == old.Secret || fresh.Session.ID == old.Session.ID {
		t.Fatal(err)
	}
	if _, err := h.Session(t.Context(), old.Secret); !errors.Is(err, ErrUnauthenticated) {
		t.Fatal(err)
	}
	if _, err := h.Session(t.Context(), "planted"); !errors.Is(err, ErrUnauthenticated) {
		t.Fatal(err)
	}
}

func TestFR_AUTH_03_1_LogoutRefusesTheOldCookie(t *testing.T) {
	h := newHarness(t)
	h.addUser(t, "ada@example.test", "admin", password)
	secret := h.login(t, "ada@example.test").Secret
	p, _ := h.Session(t.Context(), secret)
	if err := h.Logout(t.Context(), p, client); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Session(t.Context(), secret); !errors.Is(err, ErrUnauthenticated) {
		t.Fatal(err)
	}
}

func TestFR_AUTH_03_2_RevokeOneAndAllOtherSessions(t *testing.T) {
	h := newHarness(t)
	h.addUser(t, "ada@example.test", "admin", password)
	h.addUser(t, "eve@example.test", "viewer", password)
	a := h.principal(t, "ada@example.test")
	b, c, d := h.login(t, "ada@example.test"), h.login(t, "ada@example.test"), h.login(t, "ada@example.test")
	eve := h.principal(t, "eve@example.test")

	if list, err := h.Sessions(t.Context(), a); err != nil || len(list) != 4 {
		t.Fatal(len(list), err)
	}
	if err := h.RevokeSession(t.Context(), eve, b.Session.ID, client); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another user's session: %v", err)
	}
	for range 2 {
		if err := h.RevokeSession(t.Context(), a, b.Session.ID, client); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.Session(t.Context(), b.Secret); !errors.Is(err, ErrUnauthenticated) {
		t.Fatal(err)
	}
	if _, err := h.Session(t.Context(), c.Secret); err != nil {
		t.Fatal(err)
	}
	if err := h.RevokeOtherSessions(t.Context(), a, client); err != nil {
		t.Fatal(err)
	}
	for _, s := range []Issued{c, d} {
		if _, err := h.Session(t.Context(), s.Secret); !errors.Is(err, ErrUnauthenticated) {
			t.Fatal(err)
		}
	}
	if list, _ := h.Sessions(t.Context(), a); len(list) != 1 || list[0].ID != a.Session.ID {
		t.Fatal(list)
	}
	if list, _ := h.Sessions(t.Context(), eve); len(list) != 1 {
		t.Fatal("touched another user")
	}
}

func TestFR_AUTH_03_3_AC_SEC_02_PasswordChangeKeepsOnlyARotatedCurrentSession(t *testing.T) {
	h := newHarness(t)
	h.addUser(t, "ada@example.test", "admin", password)
	current := h.login(t, "ada@example.test")
	other := h.login(t, "ada@example.test")
	p, _ := h.Session(t.Context(), current.Secret)
	secret, _, err := h.ChangePassword(t.Context(), p, password, otherPw, client)
	if err != nil || secret == current.Secret {
		t.Fatal(err)
	}
	for _, stale := range []string{current.Secret, other.Secret} {
		if _, err := h.Session(t.Context(), stale); !errors.Is(err, ErrUnauthenticated) {
			t.Fatalf("stale session: %v", err)
		}
	}
	if got, err := h.Session(t.Context(), secret); err != nil || got.Session.ID != current.Session.ID {
		t.Fatal(err)
	}
}

func TestFR_AUTH_03_4_DisabledUserLosesEverySession(t *testing.T) {
	h := newHarness(t)
	u := h.addUser(t, "ada@example.test", "viewer", password)
	secret := h.login(t, "ada@example.test").Secret
	h.exec(t, "UPDATE users SET disabled_at = 1 WHERE id = ?", u.ID)
	if _, err := h.Session(t.Context(), secret); !errors.Is(err, ErrUnauthenticated) {
		t.Fatal(err)
	}
}

func TestFR_AUTH_03_S1_09_LoginRacingAPasswordChangeGetsNoSession(t *testing.T) {
	h := newHarness(t)
	u := h.addUser(t, "ada@example.test", "admin", password)
	newHash, err := h.HashPassword(t.Context(), otherPw)
	if err != nil {
		t.Fatal(err)
	}
	afterVerify(t, func() { h.exec(t, "UPDATE users SET password_hash = ? WHERE id = ?", newHash, u.ID) })
	if _, _, err := h.Login(t.Context(), "ada@example.test", password, nil, client); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatal(err)
	}
	if rows := h.strings(t, "SELECT id FROM sessions"); len(rows) != 0 {
		t.Fatal(rows)
	}
}

func TestFR_AUTH_03_S1_09_PasswordChangeFromASessionRevokedMidwayChangesNothing(t *testing.T) {
	h := newHarness(t)
	u := h.addUser(t, "ada@example.test", "admin", password)
	p := h.principal(t, "ada@example.test")
	afterVerify(t, func() { h.exec(t, "UPDATE sessions SET revoked_at = 1, revoked_reason = 'admin'") })
	if _, _, err := h.ChangePassword(h.Guard(t.Context(), p, "changeMyPassword", false, client), p, password, otherPw, client); !errors.Is(err, ErrUnauthenticated) {
		t.Fatal(err)
	}
	if got := h.strings(t, "SELECT password_hash FROM users")[0]; got != u.PasswordHash {
		t.Fatal("password changed")
	}
}

func TestFR_AUTH_07_2_S1_10_DemotionNarrowsSessionsAndTokensAtOnce(t *testing.T) {
	h := newHarness(t)
	u := h.addUser(t, "ada@example.test", "admin", password)
	h.addUser(t, "root@example.test", "admin", password)
	secret := h.login(t, "ada@example.test").Secret
	p, _ := h.Session(t.Context(), secret)
	_, token, err := h.CreateToken(t.Context(), p, "ci", "write", 0, client)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := h.Token(t.Context(), token); err != nil || !got.CanWrite() {
		t.Fatal(err)
	}
	h.exec(t, "UPDATE users SET role = 'viewer' WHERE id = ?", u.ID)
	for _, auth := range []func() (Principal, error){
		func() (Principal, error) { return h.Session(t.Context(), secret) },
		func() (Principal, error) { return h.Token(t.Context(), token) },
	} {
		got, err := auth()
		if err != nil || got.User.Role != "viewer" || got.CanWrite() {
			t.Fatal(got.User.Role, err)
		}
	}
	p, _ = h.Token(t.Context(), token)
	if p.Token.Scope != "write" || EffectiveScope(*p.Token, p.User.Role) != "read" {
		t.Fatal("effective scope did not narrow")
	}
}

func TestFR_AUTH_07_1_ViewerCannotCreateAWriteToken(t *testing.T) {
	h := newHarness(t)
	h.addUser(t, "eve@example.test", "viewer", password)
	p := h.principal(t, "eve@example.test")
	if _, secret, err := h.CreateToken(t.Context(), p, "x", "write", 0, client); !errors.Is(err, ErrScopeExceedsRole) || secret != "" {
		t.Fatal(err)
	}
	if rows := h.strings(t, "SELECT id FROM api_tokens"); len(rows) != 0 {
		t.Fatal(rows)
	}
}

func TestFR_AUTH_07_4_RevokedExpiredAndDisabledTokensAreRefused(t *testing.T) {
	h := newHarness(t)
	u := h.addUser(t, "ada@example.test", "viewer", password)
	p := h.principal(t, "ada@example.test")
	create := func(ttl time.Duration) (storeconfig.Token, string) {
		tok, secret, err := h.CreateToken(t.Context(), p, "x", "read", ttl, client)
		if err != nil {
			t.Fatal(err)
		}
		return tok, secret
	}
	refused := func(secret string) {
		t.Helper()
		if _, err := h.Token(t.Context(), secret); !errors.Is(err, ErrUnauthenticated) {
			t.Fatal(err)
		}
	}
	revoked, secret := create(0)
	for range 2 {
		if err := h.RevokeToken(t.Context(), p, revoked.ID, client); err != nil {
			t.Fatal(err)
		}
	}
	refused(secret)

	_, expiring := create(time.Hour)
	h.advance(time.Hour - time.Second)
	if _, err := h.Token(t.Context(), expiring); err != nil {
		t.Fatal(err)
	}
	h.advance(time.Second)
	refused(expiring)

	_, ownerDisabled := create(0)
	h.exec(t, "UPDATE users SET disabled_at = 1 WHERE id = ?", u.ID)
	refused(ownerDisabled)
	refused("hwt_" + strings.Repeat("A", 43))
	refused("hwa_" + strings.Repeat("A", 43))
}

func TestFR_AUTH_07_5_TokensAreHashedPrefixedAndTrackLastUse(t *testing.T) {
	h := newHarness(t)
	h.addUser(t, "ada@example.test", "admin", password)
	h.addUser(t, "eve@example.test", "viewer", password)
	p := h.principal(t, "ada@example.test")
	tok, secret, err := h.CreateToken(t.Context(), p, "ci", "read", 0, client)
	if err != nil || !strings.HasPrefix(secret, "hwt_") || len(secret) != 4+43 || tok.Prefix != secret[:8] {
		t.Fatal(secret, tok.Prefix, err)
	}
	row := h.strings(t, "SELECT token_hash || '|' || token_prefix || '|' || name FROM api_tokens")[0]
	if strings.Contains(row, secret) || !strings.HasPrefix(row, digest(secret)) {
		t.Fatal(row)
	}
	if list, _ := h.Tokens(t.Context(), p); len(list) != 1 || !list[0].LastUsedAt.IsZero() {
		t.Fatal(list)
	}
	h.advance(time.Minute)
	if _, err := h.Token(t.Context(), secret); err != nil {
		t.Fatal(err)
	}
	if list, _ := h.Tokens(t.Context(), p); !list[0].LastUsedAt.Equal(h.clock.Now()) {
		t.Fatal(list[0].LastUsedAt)
	}
	if err := h.RevokeToken(t.Context(), h.principal(t, "eve@example.test"), tok.ID, client); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another user's token: %v", err)
	}
}

func TestFR_AUTH_10_1_PasswordChangeNeedsTheCurrentPassword(t *testing.T) {
	h := newHarness(t)
	u := h.addUser(t, "ada@example.test", "admin", password)
	p := h.principal(t, "ada@example.test")
	if _, _, err := h.ChangePassword(t.Context(), p, otherPw, otherPw, client); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatal(err)
	}
	if got := h.strings(t, "SELECT password_hash FROM users")[0]; got != u.PasswordHash {
		t.Fatal("password changed")
	}
}

func TestFR_AUTH_10_2_NewPasswordFollowsThePolicy(t *testing.T) {
	h := newHarness(t)
	h.addUser(t, "ada@example.test", "admin", password)
	p := h.principal(t, "ada@example.test")
	for _, bad := range []string{strings.Repeat("a", 11), strings.Repeat("a", 129)} {
		if _, _, err := h.ChangePassword(t.Context(), p, password, bad, client); !errors.Is(err, ErrPasswordLength) {
			t.Fatal(len(bad), err)
		}
	}
	if _, _, err := h.ChangePassword(context.Background(), p, password, strings.Repeat("é", 12), client); err != nil {
		t.Fatal(err)
	}
}

func TestFR_AUTH_07_S1_09_NoTokenAfterTheSessionUserOrRoleWentAway(t *testing.T) {
	for name, c := range map[string]struct {
		change string
		want   error
	}{
		"session revoked": {"UPDATE sessions SET revoked_at = 1, revoked_reason = 'password_change'", ErrUnauthenticated},
		"session expired": {"UPDATE sessions SET expires_at = 1", ErrUnauthenticated},
		"session idle":    {"UPDATE sessions SET last_seen_at = 1", ErrUnauthenticated},
		"user disabled":   {"UPDATE users SET disabled_at = 1 WHERE email = 'ada@example.test'", ErrUnauthenticated},
		"admin demoted":   {"UPDATE users SET role = 'viewer' WHERE email = 'ada@example.test'", ErrScopeExceedsRole},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.addUser(t, "ada@example.test", "admin", password)
			h.addUser(t, "root@example.test", "admin", password)
			p := h.principal(t, "ada@example.test")
			h.exec(t, c.change)
			if _, secret, err := h.CreateToken(h.Guard(t.Context(), p, "createMyToken", false, client), p, "late", "write", 0, client); !errors.Is(err, c.want) || secret != "" {
				t.Fatal(err)
			}
			if rows := h.strings(t, "SELECT id FROM api_tokens"); len(rows) != 0 {
				t.Fatal(rows)
			}
		})
	}
}

func TestFR_AUTH_03_2_ListShowsOnlyLiveSessions(t *testing.T) {
	h := newHarness(t)
	h.addUser(t, "ada@example.test", "admin", password)
	current := h.principal(t, "ada@example.test")
	expired, idle := h.login(t, "ada@example.test"), h.login(t, "ada@example.test")
	h.exec(t, "UPDATE sessions SET expires_at = 1 WHERE id = ?", expired.Session.ID)
	h.exec(t, "UPDATE sessions SET last_seen_at = 1 WHERE id = ?", idle.Session.ID)
	list, err := h.Sessions(t.Context(), current)
	if err != nil || len(list) != 1 || list[0].ID != current.Session.ID {
		t.Fatal(list, err)
	}
}

func TestFR_AUTH_02_1_LongUserAgentsAreCutTo256Characters(t *testing.T) {
	h := newHarness(t)
	h.addUser(t, "ada@example.test", "admin", password)
	long := client
	long.UserAgent = strings.Repeat("é", 300)
	got, _, err := h.Login(t.Context(), "ada@example.test", password, nil, long)
	if err != nil || got.Session.UserAgent != strings.Repeat("é", 256) {
		t.Fatal(err)
	}
}

func TestFR_AUTH_07_5_LastUseMovesAtMostOncePerMinute(t *testing.T) {
	h := newHarness(t)
	h.addUser(t, "ada@example.test", "admin", password)
	_, secret, err := h.CreateToken(t.Context(), h.principal(t, "ada@example.test"), "ci", "read", 0, client)
	if err != nil {
		t.Fatal(err)
	}
	use := func(after time.Duration) string {
		h.advance(after)
		if _, err := h.Token(t.Context(), secret); err != nil {
			t.Fatal(err)
		}
		return h.strings(t, "SELECT last_used_at FROM api_tokens")[0]
	}
	first := use(0)
	if use(time.Minute-time.Second) != first {
		t.Fatal("written on every request")
	}
	if use(time.Second) == first {
		t.Fatal("not written after a minute")
	}
}

func TestFR_AUTH_10_1_PasswordChangedMidwayIsNotOverwritten(t *testing.T) {
	h := newHarness(t)
	u := h.addUser(t, "ada@example.test", "admin", password)
	p := h.principal(t, "ada@example.test")
	theirs, err := h.HashPassword(t.Context(), "a third passphrase")
	if err != nil {
		t.Fatal(err)
	}
	afterVerify(t, func() { h.exec(t, "UPDATE users SET password_hash = ? WHERE id = ?", theirs, u.ID) })
	if _, _, err := h.ChangePassword(t.Context(), p, password, otherPw, client); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatal(err)
	}
	if h.strings(t, "SELECT password_hash FROM users")[0] != theirs {
		t.Fatal("the newer password was overwritten")
	}
}

func TestFR_AUTH_03_S1_09_UserDisabledDuringAPasswordChangeChangesNothing(t *testing.T) {
	h := newHarness(t)
	u := h.addUser(t, "ada@example.test", "viewer", password)
	p := h.principal(t, "ada@example.test")
	afterVerify(t, func() { h.exec(t, "UPDATE users SET disabled_at = 1") })
	if _, _, err := h.ChangePassword(h.Guard(t.Context(), p, "changeMyPassword", false, client), p, password, otherPw, client); !errors.Is(err, ErrUnauthenticated) {
		t.Fatal(err)
	}
	if h.strings(t, "SELECT password_hash FROM users")[0] != u.PasswordHash {
		t.Fatal("password changed")
	}
}

func TestFR_AUTH_03_S1_09_UserDisabledDuringLoginGetsNoSession(t *testing.T) {
	h := newHarness(t)
	h.addUser(t, "ada@example.test", "viewer", password)
	afterVerify(t, func() { h.exec(t, "UPDATE users SET disabled_at = 1") })
	if _, _, err := h.Login(t.Context(), "ada@example.test", password, nil, client); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatal(err)
	}
	if rows := h.strings(t, "SELECT id FROM sessions"); len(rows) != 0 {
		t.Fatal(rows)
	}
}

func TestFR_AUTH_05_3_BusyPasswordChangesDoNotCountAsFailures(t *testing.T) {
	h := newHarness(t)
	h.addUser(t, "ada@example.test", "admin", password)
	p := h.principal(t, "ada@example.test")
	for range hashSlots {
		h.slots <- struct{}{}
	}
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	for range 10 {
		if _, _, err := h.ChangePassword(gone, p, password, otherPw, client); !errors.Is(err, ErrBusy) {
			t.Fatal(err)
		}
	}
	for range hashSlots {
		<-h.slots
	}
	if _, q, err := h.ChangePassword(t.Context(), p, otherPw, otherPw, client); !errors.Is(err, ErrInvalidCredentials) || q.Remaining != 4 {
		t.Fatal(err, q.Remaining)
	}
}

func TestFR_AUTH_04_K2_WrongOldPasswordsOnAccountLockOnlyTheirOwnAddress(t *testing.T) {
	h := newHarness(t)
	h.addUser(t, "ada@example.test", "admin", password)
	p := h.principal(t, "ada@example.test")
	for range pairLimit {
		if _, _, err := h.ChangePassword(t.Context(), p, otherPw, otherPw, client); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatal(err)
		}
	}
	if _, _, err := h.Login(t.Context(), "ada@example.test", password, nil, client); !errors.Is(err, ErrLocked) {
		t.Error("the same address:", err)
	}
	if _, _, err := h.Login(t.Context(), "ada@example.test", password, nil, from("198.51.100.7")); err != nil {
		t.Error("another address:", err)
	}
}
