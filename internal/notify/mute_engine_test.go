package notify_test

import (
	"strings"
	"testing"
	"time"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
)

func newMutedWorld(t *testing.T) *law {
	t.Helper()
	s := newLaw(t, newQueueWorld(t), 1)
	s.config("DELETE FROM notification_channels")
	s.channels = nil
	s.addChannel()
	s.elapse(3 * time.Minute)
	return s
}

func (s *law) titles() (out []string) {
	for _, p := range s.net.received() {
		out = append(out, p.title)
	}
	return out
}

func (s *law) down(length time.Duration, meanwhile func()) {
	s.clock.Advance(length)
	meanwhile()
	s.boot()
}

func TestFR_ALERT_08_M2a_AnIncidentOpenedUnderAMuteIsHeldAsItIsWritten(t *testing.T) {
	t.Parallel()
	s := newMutedWorld(t)
	s.silence(time.Hour, storeconfig.Silence{RuleID: diskFull})
	s.hosts[1].disk = 99
	s.config(refuseWrite("UPDATE OF held_since ON incidents"))
	s.elapse(20 * time.Minute)
	want(t, "no incident without its mark", []string{s.scalar(s.db.Hostwatch, "SELECT count(*) FROM incidents")}, []string{"0"})
	s.config("DROP TRIGGER refused")
	s.elapse(20 * time.Minute)
	want(t, "held", []string{s.scalar(s.db.Hostwatch, "SELECT count(*) FROM incidents WHERE held_since IS NOT NULL")}, []string{"1"})
}

func TestFR_ALERT_08_S3_AMuteThatEndsInTheRecoveryWindowSaysOnlyThatItRecovered(t *testing.T) {
	t.Parallel()
	s := newMutedWorld(t)
	s.hosts[1].disk = 99
	s.elapse(20 * time.Minute)
	s.silence(10*time.Minute, storeconfig.Silence{RuleID: diskFull})
	s.elapse(8 * time.Minute)
	s.hosts[1].disk = 20
	s.elapse(30 * time.Minute)
	want(t, "messages", s.titles(), []string{"h1 disk / at 99%", "Recovered: h1 disk /"})
}

func TestFR_ALERT_08_S3_AHubThatWasOffSaysNothingIsStillWrongThatIsNot(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		rule        string
		break_, fix func(s *law)
	}{
		"a host":  {hostOffline, func(s *law) { s.hosts[2].up = false }, func(s *law) { s.hosts[2].up = true }},
		"a disk":  {diskFull, func(s *law) { s.hosts[1].disk = 99 }, func(s *law) { s.hosts[1].disk = 20 }},
		"a check": {checkFails, func(s *law) { s.checks[1].failing = true }, func(s *law) { s.checks[1].failing = false }},
	} {
		t.Run(name, func(t *testing.T) {
			s := newMutedWorld(t)
			c.break_(s)
			s.elapse(20 * time.Minute)
			s.silence(time.Hour, storeconfig.Silence{RuleID: c.rule})
			s.down(2*time.Hour, func() { c.fix(s) })
			s.elapse(30 * time.Minute)
			got := s.titles()
			if len(got) != 2 || got[1][:11] != "Recovered: " {
				t.Fatal(got)
			}
		})
		t.Run(name+" still", func(t *testing.T) {
			s := newMutedWorld(t)
			c.break_(s)
			s.elapse(20 * time.Minute)
			s.silence(time.Hour, storeconfig.Silence{RuleID: c.rule})
			s.down(2*time.Hour, func() {})
			s.elapse(30 * time.Minute)
			got := s.titles()
			if len(got) != 2 || !strings.HasSuffix(got[1], " (mute ended)") {
				t.Fatal(got)
			}
		})
	}
}

func TestFR_ALERT_08_S2_AHubThatSleptDoesNotSpeakFromWhatItJudgedBefore(t *testing.T) {
	t.Parallel()
	s := newMutedWorld(t)
	s.hosts[1].disk = 99
	s.elapse(20 * time.Minute)
	s.silence(time.Hour, storeconfig.Silence{RuleID: diskFull})
	s.elapse(time.Minute)
	s.clock.jump(2 * time.Hour)
	s.d.Dispatch(s.ctx)
	want(t, "nothing queued before the hub looked again", []string{s.scalar(s.db.Metrics, "SELECT count(*) FROM notification_outbox WHERE kind = 'mute_expired'")}, []string{"0"})
	s.elapse(10 * time.Minute)
	want(t, "messages", s.titles(), []string{"h1 disk / at 99%", "Still firing: h1 disk / at 99% (mute ended)"})
}

func TestFR_ALERT_08_S3_AMuteThatEndedWhileTheHubWasOffWaitsForEvidence(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		rule         string
		break_       func(s *law)
		after, fixed func(s *law)
		late         time.Duration
	}{
		"a host that reports again only after the grace": {hostOffline,
			func(s *law) { s.hosts[2].up = false },
			func(*law) {}, func(s *law) { s.hosts[2].up = true }, 2 * time.Minute},
		"a disk whose host has not reported yet": {diskFull,
			func(s *law) { s.hosts[1].disk = 99 },
			func(s *law) { s.hosts[1].up = false }, func(s *law) { s.hosts[1].up, s.hosts[1].disk = true, 20 }, 30 * time.Second},
		"a check that passed once": {checkFails,
			func(s *law) { s.checks[1].failing = true },
			func(s *law) {
				s.metrics("UPDATE check_state SET consecutive_failures = 0, consecutive_successes = 1, last_result_at = ? WHERE check_id = ?",
					s.clock.Now().Unix()+1, s.checks[1].id)
				s.checks = []*lawCheck{s.checks[0], s.checks[2]}
			}, func(*law) {}, 5 * time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			s := newMutedWorld(t)
			c.break_(s)
			s.elapse(20 * time.Minute)
			s.silence(time.Hour, storeconfig.Silence{RuleID: c.rule})
			s.down(2*time.Hour, func() { c.after(s) })
			s.elapse(c.late)
			c.fixed(s)
			s.elapse(5 * time.Minute)
			for _, title := range s.titles() {
				if strings.HasSuffix(title, " ended)") {
					t.Fatal(s.titles())
				}
			}
		})
	}
}

func TestFR_ALERT_08_S2_S6_ACheckTheHubMayNoLongerPingIsStillSaidWhenTheMuteEnds(t *testing.T) {
	t.Parallel()
	s := newMutedWorld(t)
	s.checks[1].failing = true
	s.elapse(20 * time.Minute)
	s.silence(time.Hour, storeconfig.Silence{RuleID: checkFails})
	id := s.checks[1].id
	s.checks = append(s.checks[:1:1], s.checks[2])
	s.metrics("UPDATE check_state SET state = 'unknown', consecutive_failures = 0, consecutive_successes = 0, last_error = 'icmp_not_permitted' WHERE check_id = ?", id)
	s.boot()
	s.elapse(90 * time.Minute)
	want(t, "messages", s.titles(), []string{"c1 is failing", "Still firing: c1 is failing (mute ended)"})
}

func TestFR_ALERT_08_S2_S6_AHostNotSeenSinceTheMetricsWereResetIsStillSaidWhenTheMuteEnds(t *testing.T) {
	t.Parallel()
	s := newMutedWorld(t)
	s.hosts[2].up = false
	s.elapse(20 * time.Minute)
	s.silence(time.Hour, storeconfig.Silence{RuleID: hostOffline})
	s.metrics("DELETE FROM host_presence WHERE host_id = ?", s.hosts[2].id)
	s.boot()
	s.elapse(90 * time.Minute)
	want(t, "messages", s.titles(), []string{"h2 stopped reporting", "Still firing: h2 stopped reporting (mute ended)"})
}

func TestFR_ALERT_08_S2_S6_AnAlertOfARuleThatCannotBeReadIsStillSaidWhenTheMuteEnds(t *testing.T) {
	t.Parallel()
	s := newMutedWorld(t)
	s.hosts[1].disk = 99
	s.elapse(20 * time.Minute)
	s.silence(time.Hour, storeconfig.Silence{RuleID: diskFull})
	s.config("UPDATE alert_rules SET params_json = '{\"metric\":\"nope\"}' WHERE id = ?", diskFull)
	s.boot()
	s.elapse(90 * time.Minute)
	want(t, "messages", s.titles(), []string{"h1 disk / at 99%", "Still firing: h1 disk / at 99% (mute ended)"})
}

func TestFR_ALERT_06_L10_1_DisksOfOneServerThatFillTogetherAreOneMessage(t *testing.T) {
	t.Parallel()
	s := newMutedWorld(t)
	s.hosts[1].disk, s.hosts[1].data = 99, 97
	s.elapse(20 * time.Minute)
	want(t, "incidents", []string{s.scalar(s.db.Hostwatch, "SELECT count(*) FROM incidents")}, []string{"2"})
	got := s.net.received()
	if len(got) != 1 || !strings.Contains(got[0].body, "h1 disk / at 99%") || !strings.Contains(got[0].body, "h1 disk /data at 97%") {
		t.Fatal(got)
	}
	s.hosts[1].disk, s.hosts[1].data = 20, 20
	s.elapse(30 * time.Minute)
	got = s.net.received()
	if len(got) != 2 || !strings.Contains(got[1].body, "h1 disk /\n") && !strings.Contains(got[1].title+got[1].body, "h1 disk /data") {
		t.Fatal(got)
	}
}
