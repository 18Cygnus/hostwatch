package e2e

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func (w *world) checks(n int, target func(int) string) {
	w.t.Helper()
	db, err := sqlitex.Open(context.Background(), sqlitex.Options{Dir: w.data, Readers: 1})
	if err != nil {
		w.t.Fatal(err)
	}
	defer db.Close()
	if err := db.Hostwatch.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
		for i := range n {
			c := storeconfig.NewCheck(w.hubTime().Unix())
			c.ID, c.Name, c.Type, c.Target = fmt.Sprintf("chk_%026d", i), fmt.Sprintf("check %d", i), "tcp", target(i)
			if err := storeconfig.SaveCheck(context.Background(), tx, c); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		w.t.Fatal(err)
	}
}

func TestFR_CHECK_02_06_07_C2_TheHubRunsItsChecksOnItsOwnTimers(t *testing.T) {
	w := newWorld(t)
	w.checks(3, func(i int) string { return fmt.Sprintf("127.0.0.1:%d", 9+i) })
	w.start()
	live := w.admin().stream()
	w.pass(70 * time.Second)
	w.eventually("check.updated on the stream", func() bool { return len(live.events("check.updated")) >= 3 })
	w.pass(time.Minute)
	w.terminate()
	got := w.database(true, "SELECT state, consecutive_failures >= 2, last_error FROM check_state ORDER BY check_id")
	if got != "crit|1|blocked\ncrit|1|blocked\ncrit|1|blocked" {
		t.Fatal(got)
	}
	if got := w.database(true, "SELECT count(*) >= 6 FROM check_results"); got != "1" {
		t.Fatal("the checks did not run again", got)
	}
}

func TestFR_CHECK_02_C2_02_AHubStoppedOrKilledWithSixteenProbesOutWritesNoFailure(t *testing.T) {
	w := newWorld(t, hangDNS+"=1")
	w.checks(16, func(i int) string { return fmt.Sprintf("hang-%d.test:80", i) })
	for _, stop := range []func(){w.terminate, w.kill} {
		w.start()
		seen := strings.Count(w.log.String(), "e2e: a lookup hangs")
		if _, err := fmt.Fprintln(w.current().in, w.hubTime().Add(time.Minute).UnixNano()); err != nil {
			t.Fatal(err)
		}
		w.eventually("sixteen probes are out", func() bool { return strings.Count(w.log.String(), "e2e: a lookup hangs") >= seen+32 })
		stop()
		for _, table := range []string{"check_results", "check_state", "hub_events"} {
			if got := w.database(true, "SELECT count(*) FROM "+table); got != "0" {
				t.Fatal(table, got)
			}
		}
		w.intact()
	}
}
