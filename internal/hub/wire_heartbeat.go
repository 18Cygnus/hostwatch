package hub

import (
	"cmp"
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

type part struct{ name, code string }

var (
	engineBeat     = part{"the alert engine", "alert_engine_stalled"}
	checkBeat      = part{"the check scheduler", "check_scheduler_stalled"}
	dispatcherBeat = part{"the alert dispatcher", "alert_dispatch_stalled"}
	senderBeat     = part{"the notification sender", "notification_sender_stalled"}
)

const (
	needsReentry      = "channels_need_reentry"
	databaseFailing   = "database_failing"
	folderNotWritable = "data_folder_not_writable"
	restartedOften    = "restarted_repeatedly"
	stalledOften      = "hub_stalling"
)

type vitals struct {
	timers clock.Timers
	calm   func() time.Duration
	mu     sync.Mutex
	seen   map[part]time.Duration
}

func newVitals(t clock.Timers) *vitals {
	return &vitals{timers: t, calm: func() time.Duration { return 0 }, seen: map[part]time.Duration{}}
}

func (v *vitals) stalling() bool { return v.calm() > 0 }

func (v *vitals) beat(p part) func() {
	return func() {
		at := v.timers.Elapsed()
		v.mu.Lock()
		defer v.mu.Unlock()
		v.seen[p] = at
	}
}

func (v *vitals) silent() (code string, err error) {
	now := v.timers.Elapsed()
	v.mu.Lock()
	defer v.mu.Unlock()
	var late []string
	var waiting time.Duration
	held := restartedOften
	for _, p := range []part{engineBeat, checkBeat, dispatcherBeat, senderBeat} {
		at, seen := v.seen[p]
		if seen && now-at <= silentLimit {
			continue
		}
		if need := v.calm(); p == engineBeat && need > 0 {
			waiting = need
			if seen {
				held = stalledOften
			}
			continue
		}
		code, late = cmp.Or(code, p.code), append(late, p.name)
	}
	switch {
	case late != nil:
		err = fmt.Errorf("no sign of work for 2 minutes from %s", strings.Join(late, ", "))
	case waiting > 0:
		code, err = held, fmt.Errorf("the hub stalled or started again three times in a row, waiting until it runs %s without either", waiting)
	}
	return code, err
}

func (v *vitals) health(db *sqlitex.DB, dataDir string) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		if err := within(writeBudget, map[string]writer{"hostwatch.db": db.Hostwatch.Writer, "metrics.db": db.Metrics.Writer}, rewrite); err != nil {
			return databaseFailing, err
		}
		if err := writable(dataDir); err != nil {
			return folderNotWritable, err
		}
		if code, err := v.silent(); err != nil {
			return code, err
		}
		var unreadable bool
		if err := db.Hostwatch.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
			unreadable, err = storeconfig.EveryChannelUnreadable(ctx, tx)
			return err
		}); err != nil {
			return databaseFailing, err
		}
		if unreadable {
			return needsReentry, errors.New("every notification channel needs its settings entered again")
		}
		return "", nil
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
