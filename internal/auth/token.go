package auth

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/18cygnus/hostwatch/internal/ids"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const (
	tokenScheme      = "hwt_"
	tokenPrefixSize  = len(tokenScheme) + 4
	tokenTouchPeriod = time.Minute
)

func (s *Service) Token(ctx context.Context, secret string) (Principal, error) {
	if !strings.HasPrefix(secret, tokenScheme) {
		return Principal{}, ErrUnauthenticated
	}
	var (
		token storeconfig.Token
		user  storeconfig.User
	)
	err := s.db.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		token, user, err = storeconfig.TokenByHash(ctx, tx, digest(secret))
		return err
	})
	now := s.clock.Now()
	switch {
	case errors.Is(err, ErrNotFound):
		return Principal{}, ErrUnauthenticated
	case err != nil:
		return Principal{}, err
	case !works(token, user, now):
		return Principal{}, ErrUnauthenticated
	}
	if now.Sub(token.LastUsedAt) >= tokenTouchPeriod {
		if err := s.db.Writer.Do(ctx, func(tx *sqlitex.Tx) error { return storeconfig.TouchToken(ctx, tx, token.ID, now) }); err != nil {
			s.log.Warn("last_used_at of a token was not updated", "error", err)
		}
	}
	return Principal{User: user, Token: &token}, nil
}

func works(t storeconfig.Token, owner storeconfig.User, now time.Time) bool {
	return t.RevokedAt.IsZero() && (t.ExpiresAt.IsZero() || now.Before(t.ExpiresAt)) && owner.DisabledAt.IsZero()
}

func (s *Service) Tokens(ctx context.Context, p Principal) (out []storeconfig.Token, err error) {
	err = s.db.Reader.Do(ctx, func(tx *sqlitex.Tx) error {
		out, err = storeconfig.Tokens(ctx, tx, p.User.ID)
		return err
	})
	return out, err
}

func (s *Service) CreateToken(ctx context.Context, p Principal, name, scope string, ttl time.Duration, c Client) (storeconfig.Token, string, error) {
	now, secret := s.clock.Now(), tokenScheme+newSecret()
	token := storeconfig.Token{ID: ids.New(ids.Token, now), UserID: p.User.ID, Name: name, Scope: scope,
		Hash: digest(secret), Prefix: secret[:tokenPrefixSize], CreatedAt: now}
	if ttl > 0 {
		token.ExpiresAt = now.Add(ttl)
	}
	err := s.db.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		user, err := storeconfig.UserByID(ctx, tx, p.User.ID)
		if err != nil {
			return err
		}
		if scope == "write" && user.Role != "admin" {
			return ErrScopeExceedsRole
		}
		if err := storeconfig.InsertToken(ctx, tx, token); err != nil {
			return err
		}
		return s.write(tx, p, c, "token.create", "api_token", token.ID)
	})
	if err != nil {
		return storeconfig.Token{}, "", err
	}
	return token, secret, nil
}

func (s *Service) RevokeToken(ctx context.Context, p Principal, id string, c Client) error {
	return s.db.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		token, err := storeconfig.TokenByID(ctx, tx, p.User.ID, id)
		if err != nil || !token.RevokedAt.IsZero() {
			return err
		}
		if err := storeconfig.RevokeToken(ctx, tx, id, s.clock.Now()); err != nil {
			return err
		}
		return s.write(tx, p, c, "token.revoke", "api_token", id)
	})
}
