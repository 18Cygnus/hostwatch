package readmodel_test

import (
	"context"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/store/readmodel"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const hostID = "hst_00000000000000000000000001"

var now = time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)

func exec(t *testing.T, w *sqlitex.Writer, query string, args ...any) {
	t.Helper()
	if err := w.Do(context.Background(), func(tx *sqlitex.Tx) error {
		_, err := tx.Exec(query, args...)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func oneHost(t *testing.T) *sqlitex.DB {
	t.Helper()
	db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: t.TempDir(), Readers: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	exec(t, db.Hostwatch.Writer, "INSERT INTO hosts (id, name, agent_secret_hash) VALUES (?, 'app', ?)", hostID, "0000000000000000000000000000000000000000000000000000000000000000")
	return db
}

func report(t *testing.T, db *sqlitex.DB, seen, sampled time.Time, cpu float64) {
	t.Helper()
	exec(t, db.Metrics.Writer, `INSERT INTO host_presence (host_id, first_seen_at, last_seen_at) VALUES (?1, ?2, ?2)
		ON CONFLICT(host_id) DO UPDATE SET last_seen_at = ?2`, hostID, seen.Unix())
	exec(t, db.Metrics.Writer, "INSERT INTO host_samples (host_id, ts, agent_ts, cpu_pct) VALUES (?1, ?2, ?2, ?3)", hostID, sampled.Unix(), cpu)
}

func read(t *testing.T, db *sqlitex.DB, at time.Time) *readmodel.Host {
	t.Helper()
	var hosts []*readmodel.Host
	if err := db.Hostwatch.Reader.Do(t.Context(), func(tx *sqlitex.Tx) (err error) {
		hosts, err = readmodel.Hosts(t.Context(), tx, "", at)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(hosts) != 1 {
		t.Fatal(hosts)
	}
	return hosts[0]
}

func TestFR_HOST_05_HostsCarryStatusAndNoNumbersWhenNotOnline(t *testing.T) {
	db := oneHost(t)
	if got := read(t, db, now); got.Status != readmodel.StatusPending || got.Latest != nil || got.Presence.LastSeenAt != nil {
		t.Errorf("%+v", got)
	}
	report(t, db, now, now, 7)
	if got := read(t, db, now.Add(45*time.Second)); got.Status != readmodel.StatusOK || got.Latest == nil || *got.Latest.CPUPct != 7 {
		t.Errorf("%+v", got)
	}
	got := read(t, db, now.Add(46*time.Second))
	if got.Status != readmodel.StatusCrit || got.Latest != nil || !got.Presence.LastSeenAt.Equal(now) || *got.StatusReason != "No heartbeat since 12:00" {
		t.Errorf("%+v", got)
	}
}

func TestFR_METRIC_05_NoLatestFromASampleOlderThanTenMinutes(t *testing.T) {
	for age, shown := range map[time.Duration]bool{0: true, 10 * time.Minute: true, 10*time.Minute + time.Second: false, 24 * time.Hour: false} {
		db := oneHost(t)
		report(t, db, now, now.Add(-age), 12.5)
		got := read(t, db, now)
		if got.Status != readmodel.StatusOK || (got.Latest != nil) != shown {
			t.Errorf("a sample %s old: %s, latest %+v", age, got.Status, got.Latest)
		}
	}
}

func TestFR_AGENT_09_R0_10_OnlyOlderAgentsAreOutdated(t *testing.T) {
	db := oneHost(t)
	for agent, outdated := range map[string]bool{"0.0.9": true, "0.1.0-alpha.1": false, "0.1.0-alpha.2": false, "0.1.0-rc.1": false, "0.1.0": false, "dev": false} {
		exec(t, db.Hostwatch.Writer, "UPDATE hosts SET agent_version = ?", agent)
		if got := read(t, db, now); got.AgentOutdated != outdated {
			t.Errorf("agent %s: outdated %v", agent, got.AgentOutdated)
		}
	}
}
