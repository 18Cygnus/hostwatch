package e2e

import (
	"context"
	"database/sql/driver"
	"net/http"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"modernc.org/sqlite"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func init() {
	sqlite.MustRegisterScalarFunction("hw_die", 0, func(*sqlite.FunctionContext, []driver.Value) (driver.Value, error) {
		if os.Getenv(childEnv) != "" {
			syscall.Kill(os.Getpid(), syscall.SIGKILL)
			select {}
		}
		return nil, nil
	})
}

type killPoint struct {
	metrics bool
	event   string
}

var killPoints = []killPoint{
	{true, "INSERT ON host_rollups_1m"},
	{true, "UPDATE ON metrics_meta WHEN NEW.key = 'rollup_1m.watermark'"},
	{true, "INSERT ON host_rollups_1h"},
	{true, "UPDATE ON metrics_meta WHEN NEW.key = 'rollup_1h.watermark'"},
	{true, "INSERT ON host_samples"},
	{true, "INSERT ON host_disks_1m"},
	{true, "UPDATE ON host_presence"},
	{false, "INSERT ON tags"},
	{false, "INSERT ON audit_events"},
}

func (w *world) alter(metrics bool, statement string) {
	w.t.Helper()
	db, err := sqlitex.Open(context.Background(), sqlitex.Options{Dir: w.data, Readers: 1})
	if err != nil {
		w.t.Fatal(err)
	}
	defer db.Close()
	file := db.Hostwatch
	if metrics {
		file = db.Metrics
	}
	if err := file.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
		_, err := tx.Exec(statement)
		return err
	}); err != nil {
		w.t.Fatal(statement, err)
	}
}

func (s *scenario) rolledUp() {
	w := s.w
	w.t.Helper()
	const mark = "(SELECT CAST(value AS INTEGER) FROM metrics_meta WHERE key = 'rollup_%s.watermark')"
	for tier, raw := range map[string]string{
		"1m": "SELECT host_id, ts / 60 * 60 AS bucket, count(*) FROM host_samples",
		"1h": "SELECT host_id, ts / 3600 * 3600 AS bucket, sum(n) FROM host_rollups_1m",
	} {
		upTo := strings.ReplaceAll(mark, "%s", tier)
		missing := w.database(true, raw+" WHERE bucket <= "+upTo+" GROUP BY host_id, bucket EXCEPT SELECT host_id, ts, n FROM host_rollups_"+tier)
		if missing != "" {
			w.t.Fatal("rolled past but not rolled up in "+tier+":\n", missing)
		}
	}
}

func TestNFR_10_H6_04_KilledAtEveryStepOfEveryWriteKind(t *testing.T) {
	s := busy(t)
	w := s.w
	w.pass(time.Minute)
	for i, point := range killPoints {
		w.kill()
		w.alter(point.metrics, "CREATE TRIGGER hw_kill BEFORE "+point.event+" BEGIN SELECT hw_die(); END")
		p := w.spawn()
		dead := func() bool {
			select {
			case <-p.exited:
				return true
			default:
				return false
			}
		}
		w.eventually(point.event+": the hub neither starts nor dies", func() bool {
			res, err := http.Get(w.url + "/healthz")
			if err == nil {
				res.Body.Close()
			}
			return dead() || err == nil && res.StatusCode == http.StatusOK
		})
		for minute := 0; !dead(); minute++ {
			if minute > 150 {
				t.Fatal("never written:", point.event)
			}
			s.tag("kill-point", i, minute)
			w.advance(time.Minute)
		}
		if status := p.cmd.ProcessState.Sys().(syscall.WaitStatus); status.Signal() != syscall.SIGKILL {
			t.Fatal(point.event, p.cmd.ProcessState, tail(w.log.String(), 20))
		}
		w.kill()
		w.alter(point.metrics, "DROP TRIGGER hw_kill")
		w.intact()
		before := make([]int, len(s.agents))
		for i, a := range s.agents {
			before[i] = a.wire.accepted()
		}
		w.start()
		w.until(point.event+": every agent reports again", time.Minute, func() bool {
			for i, a := range s.agents {
				if a.wire.accepted() == before[i] {
					return false
				}
			}
			return true
		})
		if got := s.b.call("GET", "/api/v1/me", ""); got.status != 200 {
			t.Fatal(point.event, "the session is gone", got.raw)
		}
	}
	for range 75 {
		w.advance(time.Minute)
	}
	for _, a := range s.agents {
		a.stop()
	}
	w.terminate()
	s.whole()
	if got := w.database(true, "SELECT (SELECT count(*) > 0 FROM host_rollups_1m), (SELECT count(*) > 0 FROM host_rollups_1h)"); got != "1|1" {
		t.Fatal("nothing was rolled up", got)
	}
}
