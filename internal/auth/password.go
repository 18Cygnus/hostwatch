package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"runtime/debug"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

const (
	argonMemory  = 19456
	argonTime    = 2
	argonThreads = 1
	argonKeySize = 32
	saltSize     = 16
	hashSlots    = 2
	hashWait     = 5 * time.Second
)

var (
	ErrBusy           = errors.New("auth: password hashing is busy")
	ErrPasswordLength = errors.New("auth: a password has 12 to 128 characters")

	derive    = argon2.IDKey
	dummyHash = encodeHash(make([]byte, saltSize), make([]byte, argonKeySize))
)

func encodeHash(salt, key []byte) string {
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key))
}

type parsedHash struct {
	memory, time uint32
	threads      uint8
	salt, key    []byte
}

func parseHash(phc string) (p parsedHash, ok bool) {
	var rest string
	if _, err := fmt.Sscanf(phc, "$argon2id$v=19$m=%d,t=%d,p=%d$%s", &p.memory, &p.time, &p.threads, &rest); err != nil {
		return p, false
	}
	salt, key, _ := strings.Cut(rest, "$")
	var saltErr, keyErr error
	p.salt, saltErr = base64.RawStdEncoding.DecodeString(salt)
	p.key, keyErr = base64.RawStdEncoding.DecodeString(key)
	return p, saltErr == nil && keyErr == nil && p.time > 0 && p.threads > 0 && len(p.key) > 0
}

func weakHash(phc string) bool {
	p, ok := parseHash(phc)
	return ok && (p.memory < argonMemory || p.time < argonTime)
}

func (s *Service) withHashSlot(ctx context.Context, fn func()) error {
	wait, cancel := context.WithTimeout(ctx, hashWait)
	defer cancel()
	select {
	case s.slots <- struct{}{}:
	case <-wait.Done():
		return ErrBusy
	}
	defer func() { <-s.slots }()
	fn()
	debug.FreeOSMemory()
	return nil
}

func ValidPassword(password string) bool {
	n := utf8.RuneCountInString(password)
	return n >= 12 && n <= 128
}

func (s *Service) HashPassword(ctx context.Context, password string) (string, error) {
	if !ValidPassword(password) {
		return "", ErrPasswordLength
	}
	salt := make([]byte, saltSize)
	rand.Read(salt)
	var phc string
	err := s.withHashSlot(ctx, func() {
		phc = encodeHash(salt, derive([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeySize))
	})
	return phc, err
}

func (s *Service) verify(ctx context.Context, password, phc string) (match bool, err error) {
	p, ok := parseHash(phc)
	if !ok {
		return false, nil
	}
	err = s.withHashSlot(ctx, func() {
		match = subtle.ConstantTimeCompare(derive([]byte(password), p.salt, p.time, p.memory, p.threads, uint32(len(p.key))), p.key) == 1
	})
	return match, err
}
