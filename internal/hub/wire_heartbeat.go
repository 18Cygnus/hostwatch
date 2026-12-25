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
)

type vitals struct {
	timers clock.Timers
	mu     sync.Mutex
	seen   map[part]time.Duration
}

func newVitals(t clock.Timers) *vitals { return &vitals{timers: t, seen: map[part]time.Duration{}} }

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
	for _, p := range []part{engineBeat, checkBeat, dispatcherBeat, senderBeat} {
		if at, seen := v.seen[p]; !seen || now-at > silentLimit {
			code, late = cmp.Or(code, p.code), append(late, p.name)
		}
	}
	if late != nil {
		err = fmt.Errorf("no sign of work for 2 minutes from %s", strings.Join(late, ", "))
	}
	return code, err
}

func (v *vitals) health(db *sqlitex.DB, dataDir string) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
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
		if err := within(writeBudget, map[string]writer{"hostwatch.db": db.Hostwatch.Writer, "metrics.db": db.Metrics.Writer}, rewrite); err != nil {
			return databaseFailing, err
		}
		if err := writable(dataDir); err != nil {
			return folderNotWritable, err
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
