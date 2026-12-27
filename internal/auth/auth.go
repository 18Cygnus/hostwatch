package auth

import (
	"context"
	"errors"
	"log/slog"
	"sync"

	"github.com/18cygnus/hostwatch/internal/audit"
	"github.com/18cygnus/hostwatch/internal/clock"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

var (
	ErrInvalidCredentials = errors.New("auth: invalid credentials")
	ErrUnauthenticated    = errors.New("auth: unauthenticated")
	ErrLocked             = errors.New("auth: too many failed attempts")
	ErrScopeExceedsRole   = errors.New("auth: a viewer cannot create a write token")
	ErrNotFound           = storeconfig.ErrNotFound
)

type Service struct {
	db        sqlitex.File
	clock     clock.Clock
	log       *slog.Logger
	slots     chan struct{}
	throttle  *throttle
	auditable func(address string) bool

	setupMu       sync.Mutex
	setupThrottle *throttle
	setupCode     setupCode
}

func New(db sqlitex.File, c clock.Clock, log *slog.Logger, auditable func(address string) bool) *Service {
	setup := newThrottle(maxSources)
	setup.delay = maxDelay
	return &Service{db: db, clock: c, log: log, slots: make(chan struct{}, hashSlots), throttle: newThrottle(maxSources),
		auditable: auditable, setupThrottle: setup}
}

type Client struct {
	IP, Key, UserAgent string
}

type Principal struct {
	User    storeconfig.User
	Session *storeconfig.Session
	Token   *storeconfig.Token
}

func (p Principal) ID() string {
	if p.Token != nil {
		return p.Token.ID
	}
	return p.User.ID
}

func (p Principal) Label() string {
	if p.Token != nil {
		return "token:" + p.Token.Prefix
	}
	return p.User.Email
}

func (p Principal) CanWrite() bool {
	return p.User.Role == "admin" && (p.Token == nil || p.Token.Scope == "write")
}

func EffectiveScope(t storeconfig.Token, role string) string {
	if role != "admin" {
		return "read"
	}
	return t.Scope
}

func (s *Service) Settings(ctx context.Context) (settings storeconfig.AuthSettings, err error) {
	err = s.db.Reader.Do(ctx, func(tx *sqlitex.Tx) error {
		settings, err = storeconfig.ReadAuthSettings(ctx, tx)
		return err
	})
	return settings, err
}

func (s *Service) entry(p Principal, c Client, action, targetType, targetID string) audit.Entry {
	return audit.Entry{ActorUserID: p.User.ID, ActorLabel: p.Label(), Action: action, TargetType: targetType, TargetID: targetID, IP: c.IP}
}

func (s *Service) Denied(ctx context.Context, p Principal, operation, code string, c Client) {
	e := s.entry(p, c, "authz.denied", "operation", operation)
	e.Outcome, e.Meta = "denied", map[string]any{"code": code}
	s.record(ctx, e)
}

func (s *Service) record(ctx context.Context, e audit.Entry) {
	ctx = s.db.Writer.Unguarded(context.WithoutCancel(ctx))
	if err := s.db.Writer.Do(ctx, func(tx *sqlitex.Tx) error { return audit.Write(tx, s.clock.Now(), e) }); err != nil {
		s.log.Error("audit of a refusal was not written", "action", e.Action, "error", err)
	}
}
