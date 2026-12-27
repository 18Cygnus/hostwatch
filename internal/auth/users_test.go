package auth

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func (h *harness) signedIn(t *testing.T, email string) Principal {
	t.Helper()
	issued, _, err := h.Login(t.Context(), email, otherPw, nil, client)
	if err != nil {
		t.Fatal(err)
	}
	p, err := h.Session(t.Context(), issued.Secret)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestFR_USER_01_03_AC_A2_A4_APermissionThatEndedAfterTheRequestCheckWritesNothing(t *testing.T) {
	h := newHarness(t)
	h.exec(t, "UPDATE hub_settings SET public_url = 'http://hub.example.test'")
	h.addUser(t, "ada@example.test", "admin", otherPw)
	bob := h.addUser(t, "bob@example.test", "admin", otherPw)
	eve := h.addUser(t, "eve@example.test", "viewer", otherPw)
	session := h.signedIn(t, "bob@example.test")
	h.signedIn(t, "bob@example.test")
	_, secret, err := h.CreateToken(t.Context(), session, "script", "write", 0, client)
	if err != nil {
		t.Fatal(err)
	}
	token, err := h.Token(t.Context(), secret)
	if err != nil {
		t.Fatal(err)
	}
	made, err := h.CreateInvite(t.Context(), session, "viewer", "", 0, client)
	if err != nil {
		t.Fatal(err)
	}
	viewer := "viewer"
	asked := func(p Principal, operation string) context.Context {
		return h.Guard(t.Context(), p, operation, true, client)
	}
	writes := map[string]func(Principal) error{
		"update a user": func(p Principal) error {
			_, _, err := h.UpdateUser(asked(p, "updateUser"), p, eve.ID, UserChange{DisplayName: &viewer}, client)
			return err
		},
		"invite": func(p Principal) error {
			_, err := h.CreateInvite(asked(p, "createInvite"), p, "admin", "", 0, client)
			return err
		},
		"revoke invite": func(p Principal) error { return h.RevokeInvite(asked(p, "revokeInvite"), p, made.Invite.ID, client) },
		"end sessions": func(p Principal) error {
			return h.RevokeUserSessions(asked(p, "revokeUserSessions"), p, eve.ID, client)
		},
		"revoke a token": func(p Principal) error {
			return h.RevokeAnyToken(asked(p, "revokeAnyApiToken"), p, token.Token.ID, client)
		},
	}
	const rows = `SELECT (SELECT count(*) || coalesce(sum(revoked_at), '') FROM invites) || '|' || (SELECT group_concat(display_name) FROM users) ||
		'|' || (SELECT count(*) || coalesce(sum(revoked_at), '') FROM api_tokens)`
	for name, c := range map[string]struct {
		change string
		want   error
		as     []Principal
	}{
		"demoted":         {"UPDATE users SET role = 'viewer' WHERE id = ?", ErrForbidden, []Principal{session, token}},
		"disabled":        {"UPDATE users SET disabled_at = 1 WHERE id = ?", ErrUnauthenticated, []Principal{session, token}},
		"session revoked": {"UPDATE sessions SET revoked_at = 1 WHERE user_id = ?", ErrUnauthenticated, []Principal{session}},
		"one of two sessions revoked": {"UPDATE sessions SET revoked_at = 1 WHERE user_id = ? AND id = '" + session.Session.ID + "'",
			ErrUnauthenticated, []Principal{session}},
		"token revoked": {"UPDATE api_tokens SET revoked_at = 1 WHERE user_id = ?", ErrUnauthenticated, []Principal{token}},
		"token expired": {"UPDATE api_tokens SET expires_at = 1 WHERE user_id = ?", ErrUnauthenticated, []Principal{token}},
	} {
		h.exec(t, "UPDATE users SET role = 'admin', disabled_at = NULL WHERE id = ?", bob.ID)
		h.exec(t, "UPDATE sessions SET revoked_at = NULL")
		h.exec(t, "UPDATE api_tokens SET revoked_at = NULL, expires_at = NULL")
		h.exec(t, c.change, bob.ID)
		before := h.strings(t, rows)
		for _, p := range c.as {
			for what, write := range writes {
				if err := write(p); !errors.Is(err, c.want) {
					t.Errorf("%s, %s: %v, want %v", name, what, err, c.want)
				}
			}
		}
		if after := h.strings(t, rows); !slices.Equal(before, after) {
			t.Error(name, before, after)
		}
	}
	denied := h.strings(t, "SELECT DISTINCT target_id FROM audit_events WHERE action = 'authz.denied' ORDER BY 1")
	if want := []string{"createInvite", "revokeAnyApiToken", "revokeInvite", "revokeUserSessions", "updateUser"}; !slices.Equal(denied, want) {
		t.Error(denied)
	}
}

func TestFR_USER_04_TheDatabaseAlsoKeepsTheLastAdmin(t *testing.T) {
	h := newHarness(t)
	ada := h.addUser(t, "ada@example.test", "admin", "")
	for _, change := range []string{"UPDATE users SET role = 'viewer'", "UPDATE users SET disabled_at = 1"} {
		err := h.db.Hostwatch.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
			_, err := tx.Exec(change)
			return err
		})
		if err == nil {
			t.Error(change)
		}
	}
	if u, err := h.User(t.Context(), ada.ID); err != nil || !ActiveAdmin(u) {
		t.Error(u, err)
	}
}
