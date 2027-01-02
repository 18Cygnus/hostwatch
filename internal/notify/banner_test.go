package notify_test

import (
	"encoding/json/jsontext"
	"strings"
	"testing"
	"time"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/readmodel"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func (s *sender) banner() bool {
	s.t.Helper()
	var list jsontext.Value
	if err := s.db.Hostwatch.Reader.Do(s.ctx, func(tx *sqlitex.Tx) (err error) {
		list, err = readmodel.Warnings(s.ctx, tx, readmodel.StatusInput{Now: s.clock.Now().Unix()})
		return err
	}); err != nil {
		s.t.Fatal(err)
	}
	return strings.Contains(string(list), "wake_channels_failing")
}

func (s *sender) failedOnce(rule, host string) string {
	s.t.Helper()
	s.net.status(500)
	incident := s.fire(rule, host, host+" broke")
	s.elapse(45*time.Second, time.Second)
	s.net.status(200)
	return incident
}

func (s *sender) disableRule(rule, incident string) {
	s.config("UPDATE alert_rules SET enabled = 0 WHERE id = ?", rule)
	s.config("UPDATE incidents SET status = 'resolved', resolved_at = ?, resolve_reason = 'rule_disabled', next_repeat_at = NULL WHERE id = ?",
		s.clock.Now().Unix(), incident)
}

func (s *sender) failTest() {
	s.t.Helper()
	if err := s.db.Hostwatch.Writer.Do(s.ctx, func(tx *sqlitex.Tx) error {
		channels, err := storeconfig.Channels(s.ctx, tx, "")
		if err != nil {
			return err
		}
		return storeconfig.RecordChannelTest(s.ctx, tx, channels[0], "http_5xx", s.clock.Now().Unix())
	}); err != nil {
		s.t.Fatal(err)
	}
}

func TestFR_ALERT_11_ARY153_ACancelledMessageTakesTheBannerWithIt(t *testing.T) {
	t.Parallel()
	for name, cancel := range map[string]func(s *sender) (cancel func()){
		"acknowledged": func(s *sender) func() {
			incident := s.failedOnce(hostOffline, "web")
			return func() { s.ack(incident) }
		},
		"disk switched off": func(s *sender) func() {
			s.net.status(500)
			s.fireOnData("web")
			s.elapse(45*time.Second, time.Second)
			s.net.status(200)
			return func() { s.switchDisk("web", false) }
		},
		"rule switched off": func(s *sender) func() {
			incident := s.failedOnce(diskFull, "web")
			return func() { s.disableRule(diskFull, incident) }
		},
		"acknowledged, long after another was lost": func(s *sender) func() {
			s.net.status(404)
			s.fire(hostOffline, "db", "db broke")
			s.minutes(1)
			s.net.status(200)
			s.fire(hostOffline, "app", "app broke")
			s.minutes(10)
			incident := s.failedOnce(hostOffline, "web")
			return func() { s.ack(incident) }
		},
		"acknowledged while another waits, which recovers untried": func(s *sender) func() {
			incident := s.failedOnce(hostOffline, "web")
			other := s.fire(hostOffline, "db", "db broke")
			return func() {
				s.ack(incident)
				s.step()
				s.recover(other)
			}
		},
		"acknowledged, after a success that came before the next try of a lost one": func(s *sender) func() {
			s.net.status(500)
			lost := s.fire(hostOffline, "db", "db broke")
			s.minutes(5)
			s.recover(lost)
			s.minutes(1)
			s.net.status(200)
			s.fire(hostOffline, "app", "app broke")
			s.minutes(1)
			incident := s.failedOnce(hostOffline, "web")
			return func() { s.ack(incident) }
		},
		"acknowledged one by one": func(s *sender) func() {
			first := s.failedOnce(hostOffline, "web")
			second := s.failedOnce(hostOffline, "db")
			return func() {
				s.net.status(500)
				s.ack(first)
				s.step()
				if !s.banner() {
					s.t.Fatal("gone while a message still waits")
				}
				s.ack(second)
				s.net.status(200)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newMuteSender(t)
			cancelled := cancel(s)
			if !s.banner() {
				t.Fatal("no banner while the message waits")
			}
			cancelled()
			s.minutes(1)
			if s.banner() {
				t.Fatal("the banner stays", s.queue())
			}
			if got := s.scalar(s.db.Hostwatch, "SELECT last_error FROM notification_channels"); got != "http_5xx (500)" {
				t.Fatal("the channel forgot its last attempt", got)
			}
			s.failedOnce(hostOffline, "nas")
			if !s.banner() {
				t.Fatal("a later failure is not shown")
			}
		})
	}
}

func TestFR_ALERT_11_ARY153_ALostMessageKeepsTheBanner(t *testing.T) {
	t.Parallel()
	for name, lose := range map[string]func(s *sender){
		"another message was refused for good": func(s *sender) {
			s.net.status(404)
			s.fire(hostOffline, "db", "db broke")
			s.minutes(1)
			s.net.status(200)
			incident := s.failedOnce(hostOffline, "web")
			s.ack(incident)
		},
		"another message still waits untried": func(s *sender) {
			incident := s.failedOnce(hostOffline, "web")
			s.fire(hostOffline, "db", "db broke")
			s.out.Reach = func(string) (bool, time.Duration) { return true, 0 }
			s.ack(incident)
		},
		"the alert recovered before it arrived": func(s *sender) {
			s.recover(s.failedOnce(hostOffline, "web"))
		},
		"a recovered alert before an acknowledged one": func(s *sender) {
			s.recover(s.failedOnce(hostOffline, "db"))
			s.minutes(1)
			s.net.status(200)
			s.config("UPDATE notification_channels SET last_error = 'http_5xx', last_success_at = 1")
			s.ack(s.failedOnce(hostOffline, "web"))
		},
		"the lost message was cleared from the queue": func(s *sender) {
			s.net.status(404)
			s.fire(hostOffline, "db", "db broke")
			s.minutes(1)
			s.net.status(200)
			s.metrics("DELETE FROM notification_outbox")
			s.ack(s.fire(hostOffline, "web", "web broke"))
		},
		"a failed send test": func(s *sender) {
			incident := s.failedOnce(hostOffline, "web")
			s.failTest()
			s.ack(incident)
		},
		"a failed send test before the message": func(s *sender) {
			s.failTest()
			s.minutes(1)
			s.ack(s.failedOnce(hostOffline, "web"))
		},
		"a message refused long after it was queued, behind one that arrived": func(s *sender) {
			s.reach(true, 0)
			s.fire(hostOffline, "db", "db broke")
			s.fire(hostOffline, "app", "app broke")
			s.minutes(60)
			arrived := false
			s.net.answers(func(string) (int, string) {
				if arrived {
					return 404, ""
				}
				arrived = true
				return 200, ""
			})
			s.reach(false, 0)
			s.minutes(1)
			if got := s.scalar(s.db.Metrics, "SELECT group_concat(state) FROM notification_outbox"); got != "sent,failed" {
				s.t.Fatal(got)
			}
			s.ack(s.failedOnce(hostOffline, "web"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newMuteSender(t)
			lose(s)
			s.step()
			if !s.banner() {
				t.Fatal("the banner is gone", s.queue())
			}
		})
	}
}
