package notify_test

import (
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
	s := newMutedWorld(t)
	s.hosts[1].disk = 99
	s.elapse(20 * time.Minute)
	s.silence(10*time.Minute, storeconfig.Silence{RuleID: diskFull})
	s.elapse(8 * time.Minute)
	s.hosts[1].disk = 20
	s.elapse(30 * time.Minute)
	want(t, "messages", s.titles(), []string{"h1 disk at 99%", "Recovered: h1 disk"})
}

func TestFR_ALERT_08_S3_AHubThatWasOffSaysNothingIsStillWrongThatIsNot(t *testing.T) {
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
			if len(got) != 2 || got[1][:12] != "Mute ended: " {
				t.Fatal(got)
			}
		})
	}
}

func TestFR_ALERT_08_S2_AHubThatSleptDoesNotSpeakFromWhatItJudgedBefore(t *testing.T) {
	s := newMutedWorld(t)
	s.hosts[1].disk = 99
	s.elapse(20 * time.Minute)
	s.silence(time.Hour, storeconfig.Silence{RuleID: diskFull})
	s.elapse(time.Minute)
	s.clock.jump(2 * time.Hour)
	s.d.Dispatch(s.ctx)
	want(t, "nothing queued before the hub looked again", []string{s.scalar(s.db.Metrics, "SELECT count(*) FROM notification_outbox WHERE kind = 'mute_expired'")}, []string{"0"})
	s.elapse(10 * time.Minute)
	want(t, "messages", s.titles(), []string{"h1 disk at 99%", "Mute ended: h1 disk at 99%"})
}
