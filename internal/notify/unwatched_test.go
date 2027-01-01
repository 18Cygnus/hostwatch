package notify_test

import (
	"strings"
	"testing"
	"time"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func (s *sender) fireOnData(host string) string {
	s.t.Helper()
	id := s.fire(diskFull, host, host+" disk /data at 91%")
	s.config("UPDATE incidents SET dedup_key = rule_id || '|host:' || host_id || '|mount:/data', metric_key = 'disk' WHERE id = ?", id)
	return id
}

func (s *sender) switchDisk(host string, on bool) {
	s.t.Helper()
	id := s.host(host)
	if err := s.db.Hostwatch.Writer.Do(s.ctx, func(tx *sqlitex.Tx) error {
		if _, err := storeconfig.SetDiskAlerts(s.ctx, tx, id, "/data", on, "", s.clock.Now().Unix()); err != nil || on {
			return err
		}
		_, err := storeconfig.CloseUnwatchedDisk(s.ctx, tx, id, "/data", storeconfig.Closing{ActorLabel: "Ada", At: s.clock.Now()})
		return err
	}); err != nil {
		s.t.Fatal(err)
	}
	s.d.Dispatch(s.ctx)
}

const quietNight = "UPDATE hub_settings SET quiet_enabled = 1, quiet_start = '00:00', quiet_end = '07:00', digest_time = '08:00'"

func TestFR_ALERT_16_ARY125_NothingStillWaitingIsSentForADiskSwitchedOff(t *testing.T) {
	t.Parallel()
	for name, waiting := range map[string]func(s *sender){
		"in the group wait": func(s *sender) { s.fireOnData("web") },
		"for a retry": func(s *sender) {
			s.net.status(500)
			s.fireOnData("web")
			s.elapse(45*time.Second, time.Second)
			s.net.status(200)
		},
		"for a quiet morning": func(s *sender) {
			s.config(quietNight)
			s.fireOnData("web")
			s.minutes(30)
		},
	} {
		for again, switched := range map[string]bool{"and left off": false, "and switched on again": true} {
			t.Run(name+" "+again, func(t *testing.T) {
				s := newMuteSender(t)
				waiting(s)
				s.switchDisk("web", false)
				if switched {
					s.minutes(60)
					s.switchDisk("web", true)
				}
				s.elapse(26*time.Hour, 15*time.Second)
				want(t, "messages", s.sent(), nil)
			})
		}
	}
}

func TestFR_ALERT_16_ARY125_ARecoveryStillWaitingIsNotSentForADiskSwitchedOffSince(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	incident := s.fireOnData("web")
	s.minutes(2)
	s.net.status(500)
	s.recover(incident)
	s.elapse(45*time.Second, time.Second)
	s.switchDisk("web", false)
	s.net.status(200)
	s.elapse(26*time.Hour, 15*time.Second)
	for _, sent := range s.sent() {
		if strings.Contains(sent, "Recovered") {
			t.Fatal("told about a disk that is off:", s.sent())
		}
	}
}

func TestFR_ALERT_16_ARY125_ARuleSwitchedOffAndOnSendsNoMorningSummaryOfWhatItClosed(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	s.config(quietNight)
	incident := s.fire(diskFull, "web", "web disk at 91%")
	s.minutes(30)
	s.config("UPDATE incidents SET status = 'resolved', resolve_reason = 'rule_disabled', resolved_at = ? WHERE id = ?", s.clock.Now().Unix(), incident)
	s.d.Dispatch(s.ctx)
	s.minutes(60)
	s.elapse(26*time.Hour, 15*time.Second)
	want(t, "messages", s.sent(), nil)
}
