package backup

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/store/readmodel"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func TestFR_BACKUP_08_FR_ALERT_13_ABackupMadeWhileTheClockWasAheadHidesNoFailure(t *testing.T) {
	w := newWorld(t)
	w.daily(2)
	w.clock.Advance(4 * 365 * 24 * time.Hour)
	w.wake()
	w.clock.Advance(-4 * 365 * 24 * time.Hour)
	w.must(os.Rename(w.folder(), w.folder()+".gone"))
	w.must(os.WriteFile(w.folder(), nil, 0o600))
	for range 10 {
		w.clock.Advance(24 * time.Hour)
		w.s.scheduled(t.Context())
	}
	var got string
	w.must(w.db.Hostwatch.Reader.Do(t.Context(), func(tx *sqlitex.Tx) error {
		status, err := readmodel.HubStatus(t.Context(), tx, readmodel.StatusInput{Now: w.clock.Now().Unix(), Admin: true, WithoutMetrics: true})
		got = string(status)
		return err
	}))
	if !strings.Contains(got, `"last_status":"failed"`) || !strings.Contains(got, `"backup_stale"`) {
		t.Fatal("ten nights failed and nothing says so:", got)
	}
}
