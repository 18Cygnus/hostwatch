package auth

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/httpx"
	"github.com/18cygnus/hostwatch/internal/ids"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

const otherPw = "a different passphrase"

var client = Client{IP: "203.0.113.9", Key: "203.0.113.9", UserAgent: "test/1"}

func from(ip string) Client { return Client{IP: ip, Key: ip, UserAgent: "test/1"} }

type harness struct {
	*Service
	db    *sqlitex.DB
	clock *clock.Fake
	logs  *bytes.Buffer
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: t.TempDir(), Readers: 2})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	c, logs := testkit.NewClock(), &bytes.Buffer{}
	return &harness{New(db.Hostwatch, c, slog.New(slog.NewTextHandler(logs, nil)), httpx.LoginFailureAudits(c)), db, c, logs}
}

func (h *harness) write(t *testing.T, fn func(tx *sqlitex.Tx) error) {
	t.Helper()
	if err := h.db.Hostwatch.Writer.Do(context.Background(), fn); err != nil {
		t.Fatal(err)
	}
}

func (h *harness) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	h.write(t, func(tx *sqlitex.Tx) error {
		_, err := tx.Exec(query, args...)
		return err
	})
}

func (h *harness) strings(t *testing.T, query string, args ...any) (out []string) {
	t.Helper()
	err := h.db.Hostwatch.Reader.Do(context.Background(), func(tx *sqlitex.Tx) error {
		rows, err := tx.QueryContext(context.Background(), query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				return err
			}
			out = append(out, s)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (h *harness) addUser(t *testing.T, email, role, pw string) storeconfig.User {
	t.Helper()
	u := storeconfig.User{ID: ids.New(ids.User, h.clock.Now()), Email: email, DisplayName: strings.Split(email, "@")[0],
		Role: role, CreatedVia: "cli", CreatedAt: h.clock.Now()}
	if pw != "" {
		hash, err := h.HashPassword(t.Context(), pw)
		if err != nil {
			t.Fatal(err)
		}
		u.PasswordHash = hash
	}
	h.write(t, func(tx *sqlitex.Tx) error { return storeconfig.InsertUser(context.Background(), tx, u) })
	return u
}

func (h *harness) advance(d time.Duration) { h.clock.Advance(d) }
