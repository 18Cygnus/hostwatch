package metrics_test

import (
	"testing"

	"github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func TestFR_METRIC_05_LastSeenGoesBackOnlyWhenTheHubClockDid(t *testing.T) {
	db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	for i, c := range []struct{ stored, received, now, want int64 }{
		{1000, 1005, 1005, 1005}, {1005, 1000, 1006, 1005}, {1270, 1000, 1270, 1270}, {1060, 1000, 1000, 1060}, {1061, 1000, 1000, 1000}, {22600, 1000, 1000, 1000},
	} {
		host := "hst_" + string(rune('a'+i))
		var got int64
		if err := db.Metrics.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
			if _, err := metrics.Touch(t.Context(), tx, host, c.stored, c.stored); err != nil {
				return err
			}
			if _, err := metrics.Touch(t.Context(), tx, host, c.received, c.now); err != nil {
				return err
			}
			return tx.QueryRow("SELECT last_seen_at FROM host_presence WHERE host_id = ?", host).Scan(&got)
		}); err != nil {
			t.Fatal(err)
		}
		if got != c.want {
			t.Errorf("stored %d, received %d, hub clock %d: %d, want %d", c.stored, c.received, c.now, got, c.want)
		}
	}
}
