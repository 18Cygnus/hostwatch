package auth

import (
	"encoding/base64"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
	"golang.org/x/crypto/argon2"
)

const password = "correct horse battery"

func hasher() *Service {
	return New(sqlitex.File{}, testkit.NewClock(), slog.New(slog.DiscardHandler), nil)
}

func TestFR_AUTH_05_1_HashesAreArgon2idPHCStrings(t *testing.T) {
	h := hasher()
	start := time.Now()
	a, err := h.HashPassword(t.Context(), password)
	t.Logf("one argon2id hash took %v", time.Since(start))
	b, _ := h.HashPassword(t.Context(), password)
	if err != nil || !strings.HasPrefix(a, "$argon2id$v=19$m=19456,t=2,p=1$") || a == b {
		t.Fatal(a, err)
	}
	parts := strings.Split(a, "$")
	salt, _ := base64.RawStdEncoding.DecodeString(parts[4])
	key, _ := base64.RawStdEncoding.DecodeString(parts[5])
	if len(parts) != 6 || len(salt) != 16 || len(key) != 32 || string(argon2.IDKey([]byte(password), salt, 2, 19456, 1, 32)) != string(key) {
		t.Fatal(a)
	}
}

func TestFR_AUTH_05_1_AHashFromTheReferenceLibraryMatches(t *testing.T) {
	const argon2cffi = "$argon2id$v=19$m=19456,t=2,p=1$tM7jHKWZTLBeXqlV47kbOQ$utqy85xoiWy/bhwwio2zxGN5wyCcNVdDyBa+/g6am3U"
	h := hasher()
	for pw, want := range map[string]bool{password: true, "a wrong passphrase": false} {
		if ok, err := h.verify(t.Context(), pw, argon2cffi); ok != want || err != nil {
			t.Error(pw, ok, err)
		}
	}
	if weakHash(argon2cffi) {
		t.Error("current parameters count as weak")
	}
}

func TestFR_AUTH_05_2_PasswordLengthIs12To128Characters(t *testing.T) {
	h := hasher()
	for n, ok := range map[int]bool{11: false, 12: true, 128: true, 129: false} {
		_, err := h.HashPassword(t.Context(), strings.Repeat("é", n))
		if ok != (err == nil) || (!ok && !errors.Is(err, ErrPasswordLength)) {
			t.Error(n, err)
		}
	}
}

func TestFR_AUTH_05_BrokenStoredHashesNeverMatchOrPanic(t *testing.T) {
	h := hasher()
	for _, bad := range []string{"$argon2id$", "$argon2id$v=19$", "$argon2id$m=19456,t=2,p=1$c2FsdA$a2V5", "$argon2id$v=16$m=19456,t=2,p=1$c2FsdA$a2V5", "$argon2id$v=19$m=19456,t=0,p=1$c2FsdA$a2V5", "$argon2id$v=19$m=19456,t=2,p=0$c2FsdA$a2V5", "$argon2id$v=19$m=19456,t=2,p=1$c2FsdA$", "$argon2id$v=19$m=19456,t=2,p=1$!$!"} {
		if ok, err := h.verify(t.Context(), password, bad); ok || err != nil {
			t.Error(bad, ok, err)
		}
	}
}

func TestFR_AUTH_05_OnlyCheaperParametersCountAsWeak(t *testing.T) {
	for phc, weak := range map[string]bool{dummyHash: false, "$argon2id$v=19$m=4096,t=2,p=1$c2FsdA$a2V5": true,
		"$argon2id$v=19$m=19456,t=1,p=1$c2FsdA$a2V5": true, "$argon2id$v=19$m=65536,t=3,p=1$c2FsdA$a2V5": false} {
		if weakHash(phc) != weak {
			t.Error(phc)
		}
	}
}
