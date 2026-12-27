package alert

import (
	"fmt"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/store/readmodel"
)

func (w *world) described(preset string) readmodel.RuleStatus {
	s := readmodel.RuleStatus{State: "ok", Health: "ok"}
	w.engine.Describe(w.rule(preset), &s)
	return s
}

func (w *world) says(preset, want string) {
	w.t.Helper()
	s := w.described(preset)
	got := s.State + " " + s.Health
	for _, silent := range s.NoData {
		got += fmt.Sprintf(" [%s %s]", silent.SubjectName, silent.Reason)
	}
	if got != want {
		w.t.Errorf("%s: %q, want %q", preset, got, want)
	}
}

func TestFR_ALERT_05_K2_ARuleThatStillJudgesAServerNamesTheSilentOnes(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	w := newWorld(t)
	w.only("cpu_busy", "host_offline")
	a, b := w.host("web-1"), w.host("db-1")
	a.up, b.up = true, true
	w.wait(5 * time.Minute)
	w.says("cpu_busy", "ok ok")
	b.up = false
	w.wait(90 * time.Second)
	w.says("cpu_busy", "ok ok [db-1 not_reporting]")
	w.wait(4 * time.Minute)
	w.want("SELECT count(*) FROM incidents WHERE rule_kind = 'host_offline'", "1")
	w.says("cpu_busy", "ok ok [db-1 offline]")
	w.says("host_offline", "ok ok")
	a.cpu = 99
	w.wait(time.Minute)
	w.says("cpu_busy", "pending ok [db-1 offline]")
	a.up = false
	w.wait(5 * time.Minute)
	w.says("cpu_busy", "ok no_data")
	w.exec("UPDATE alert_rules SET ignore_no_data = 1 WHERE id = ?", w.rule("cpu_busy"))
	w.wait(time.Minute)
	w.says("cpu_busy", "ok ok")
}

func TestFR_ALERT_05_K2_AServerWithAClosedOfflineAlertIsOnlySilent(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	w := newWorld(t)
	w.only("cpu_busy", "host_offline")
	a, b := w.host("web-1"), w.host("db-1")
	a.up, b.up = true, true
	w.wait(5 * time.Minute)
	b.up = false
	w.wait(5 * time.Minute)
	w.resolve("host_offline", "db-1")
	w.wait(time.Minute)
	w.says("cpu_busy", "ok ok [db-1 not_reporting]")
}

func TestFR_ALERT_05_K2_ADiskRuleNamesTheDiskThatIsGoneBesideOthersItStillJudges(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	w := newWorld(t)
	w.only("disk_almost_full")
	a, b := w.host("web-1"), w.host("db-1")
	a.up, b.up, b.extra["/data"] = true, true, 97
	w.wait(5 * time.Minute)
	delete(b.extra, "/data")
	w.wait(time.Minute)
	s := w.described("disk_almost_full")
	if s.Health != "ok" || len(s.NoData) != 1 || s.NoData[0] != (readmodel.Silent{SubjectName: "db-1 /data", Reason: "not_reporting"}) {
		t.Error(s.Health, s.NoData)
	}
}

func TestFR_ALERT_05_K2_AForecastWithoutPointsIsNotCalledSilent(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	w := newWorld(t)
	w.only("disk_will_fill")
	w.filling("web-1", 30, 0)
	b := w.host("db-1")
	b.up = true
	w.wait(8 * time.Minute)
	w.says("disk_will_fill", "ok ok [db-1 no_value]")
}

func TestFR_ALERT_05_K2_ACheckThatNeverRanIsNamedBesideOneThatDid(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	w := newWorld(t)
	w.only("check_failing")
	w.check("shop", "").runs = true
	w.check("api", "")
	w.wait(2 * time.Minute)
	w.says("check_failing", "ok ok [api no_value]")
}
