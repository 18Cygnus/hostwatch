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

func TestFR_CHECK_02_06_07_10_C2_TheHubRunsItsChecksOnItsOwnTimers(t *testing.T) {
	w := newWorld(t)
	w.checks(3, func(i int) string { return fmt.Sprintf("127.0.0.1:%d", 9+i) })
	w.start()
	b := w.admin()
	live := b.stream()
	w.pass(70 * time.Second)
	id := fmt.Sprintf("chk_%026d", 0)
	detail := b.want(200, "GET", "/api/v1/checks/"+id, "")
	if detail.at("check", "status") != "crit" || detail.at("check", "last_result", "error") != "blocked" {
		t.Fatal(detail.raw)
	}
	w.eventually("check.updated on the stream", func() bool { return len(live.events("check.updated")) >= 3 })
	b.want(200, "PATCH", "/api/v1/checks/"+id, `{"paused":true}`)
	before := len(b.want(200, "GET", "/api/v1/checks/"+id+"/results", "").at("items").([]any))
	w.pass(3 * time.Minute)
	after := len(b.want(200, "GET", "/api/v1/checks/"+id+"/results", "").at("items").([]any))
	other := len(b.want(200, "GET", "/api/v1/checks/"+fmt.Sprintf("chk_%026d", 1)+"/results", "").at("items").([]any))
	if before < 1 || after != before || other < before+2 {
		t.Fatal("a paused check ran, or the others did not", before, after, other)
	}
	w.eventually("the dead checks opened incidents", func() bool { return len(live.events("incident.changed")) >= 2 })
	w.terminate()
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

func TestFR_CHECK_12_2_TheWiredHubReadsAllowPrivateTargets(t *testing.T) {
	w := newWorld(t)
	w.start()
	b := w.admin()
	body := `{"name":"lan","type":"tcp","target":"10.0.0.5:22"}`
	if got := b.want(422, "POST", "/api/v1/checks", body); got.at("code") != "target_blocked" {
		t.Fatal(got.raw)
	}
	b.want(200, "PATCH", "/api/v1/hub/settings", `{"allow_private_targets":true}`)
	b.want(201, "POST", "/api/v1/checks", body)
}
