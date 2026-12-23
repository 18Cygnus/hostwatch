package ingest

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/proto"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/version"
)

const minAgentVersion = "0.1.0"

type Poker interface{ Poke(hostID string) }

type Service struct {
	Alerts Poker

	db    *sqlitex.DB
	clock clock.Clock
	log   *slog.Logger
	queue *storemetrics.Queue

	retention  time.Duration
	unrecorded clock.Tally

	mu       sync.RWMutex
	bySecret map[string]string
	byHost   map[string]string
}

func New(ctx context.Context, db *sqlitex.DB, c clock.Clock, log *slog.Logger) (*Service, error) {
	s := &Service{db: db, clock: c, log: log, queue: storemetrics.NewQueue(db.Metrics.Writer), bySecret: map[string]string{}, byHost: map[string]string{}}
	var hosts map[string]string
	err := db.Hostwatch.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		hosts, err = storeconfig.AgentSecretHashes(ctx, tx)
		return err
	})
	if err != nil {
		return nil, err
	}
	now := c.Now().Unix()
	return s, db.Metrics.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		for hash, id := range hosts {
			s.remember(hash, id)
			if err := storemetrics.EnsurePresence(ctx, tx, id, now); err != nil {
				return err
			}
		}
		return nil
	})
}

func digest(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func NewSecret(prefix string) (secret, hash string) {
	random := make([]byte, 32)
	rand.Read(random)
	secret = prefix + base64.RawURLEncoding.EncodeToString(random)
	return secret, digest(secret)
}

func AgentOutdated(version string) bool {
	number := func(v string) (n [3]int, ok bool) {
		_, err := fmt.Sscanf(strings.TrimPrefix(v, "v"), "%d.%d.%d", &n[0], &n[1], &n[2])
		return n, err == nil
	}
	got, ok := number(version)
	minimum, _ := number(minAgentVersion)
	return ok && slices.Compare(got[:], minimum[:]) < 0
}

func (s *Service) PublicURL(ctx context.Context) (string, error) {
	return storeconfig.PublicURL(ctx, s.db.Hostwatch.Reader)
}

func (s *Service) Host(secret string) (string, bool) {
	hash := digest(secret)
	s.mu.RLock()
	defer s.mu.RUnlock()
	id, ok := s.bySecret[hash]
	return id, ok
}

func (s *Service) remember(hash, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bySecret[hash], s.byHost[id] = id, hash
}

func (s *Service) alive(id string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.byHost[id]
	return ok
}

func (s *Service) forget(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.bySecret, s.byHost[id])
	delete(s.byHost, id)
}

func (s *Service) Revoke(ctx context.Context, hostID string) error {
	s.forget(hostID)
	ctx = context.WithoutCancel(ctx)
	done, _ := s.queue.Add(0, func(tx *sqlitex.Tx) error { return storemetrics.DeleteHost(ctx, tx, hostID) })
	return <-done
}

func (s *Service) hints(settings storeconfig.AgentSettings) proto.Hints {
	return proto.Hints{
		IntervalSeconds:    settings.IntervalSeconds,
		MinAgentVersion:    minAgentVersion,
		LatestAgentVersion: version.Version,
		PublicURL:          settings.PublicURL,
	}
}
