package hub

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const (
	silentLimit = 2 * time.Minute
	writeBudget = 10 * time.Second
)

const (
	engineBeat     = "the alert engine"
	checkBeat      = "the check scheduler"
	dispatcherBeat = "the alert dispatcher"
	senderBeat     = "the notification sender"
)

type vitals struct {
	timers clock.Timers
	mu     sync.Mutex
	seen   map[string]time.Duration
}

func newVitals(t clock.Timers) *vitals { return &vitals{timers: t, seen: map[string]time.Duration{}} }

func (v *vitals) beat(part string) func() {
	return func() {
		at := v.timers.Elapsed()
		v.mu.Lock()
		defer v.mu.Unlock()
		v.seen[part] = at
	}
}

func (v *vitals) silent() error {
	now := v.timers.Elapsed()
	v.mu.Lock()
	defer v.mu.Unlock()
	var late []string
	for _, part := range []string{engineBeat, checkBeat, dispatcherBeat, senderBeat} {
		if at, seen := v.seen[part]; !seen || now-at > silentLimit {
			late = append(late, part)
		}
	}
	if late != nil {
		return fmt.Errorf("no sign of work for 2 minutes from %s", strings.Join(late, ", "))
	}
	return nil
}

func (v *vitals) health(db *sqlitex.DB, dataDir string) func(context.Context) error {
	return func(ctx context.Context) error {
		if err := v.silent(); err != nil {
			return err
		}
		var unreadable bool
		if err := db.Hostwatch.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
			unreadable, err = storeconfig.EveryChannelUnreadable(ctx, tx)
			return err
		}); err != nil {
			return err
		}
		if unreadable {
			return errors.New("every notification channel needs its settings entered again")
		}
		if err := within(writeBudget, map[string]writer{"hostwatch.db": db.Hostwatch.Writer, "metrics.db": db.Metrics.Writer}, rewrite); err != nil {
			return err
		}
		return writable(dataDir)
	}
}

func rewrite(tx *sqlitex.Tx) error {
	_, err := tx.Exec("PRAGMA user_version = 0")
	return err
}

func writable(dir string) error {
	probe := filepath.Join(dir, ".heartbeat-probe")
	return errors.Join(os.WriteFile(probe, []byte("ok"), 0o600), os.Remove(probe))
}
