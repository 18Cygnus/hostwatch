package notify_test

import (
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/ids"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
)

const (
	unsent      = "note: Alert not sent: the incident was acknowledged"
	unsentPhone = "note: Alert not sent to phone: the incident was acknowledged"
)

func TestFR_INC_02_ARY142_1_AFirstMessageStillWaitingIsNotSentAfterAcknowledge(t *testing.T) {
	t.Parallel()
	for name, waiting := range map[string]func(s *sender) (incident string){
		"in the group wait": func(s *sender) string {
			return s.fire(hostOffline, "web", "web stopped reporting")
		},
		"for a retry": func(s *sender) string {
			s.net.status(500)
			incident := s.fire(hostOffline, "web", "web stopped reporting")
			s.elapse(45*time.Second, time.Second)
			s.net.status(200)
			return incident
		},
		"for a quiet morning": func(s *sender) string {
			s.config("UPDATE hub_settings SET quiet_enabled = 1, quiet_start = '00:00', quiet_end = '07:00', digest_time = '08:00'")
			incident := s.fire(diskFull, "web", "web disk at 91%")
			s.minutes(30)
			return incident
		},
		"in a digest that did not arrive": func(s *sender) string {
			s.config("UPDATE hub_settings SET quiet_enabled = 1, quiet_start = '00:00', quiet_end = '07:00', digest_time = '08:00'")
			incident := s.fire(diskFull, "web", "web disk at 91%")
			s.until(7*time.Hour + 59*time.Minute)
			s.net.status(500)
			s.until(8*time.Hour + 5*time.Second)
			s.net.status(200)
			return incident
		},
		"behind a mute that ended in the night": func(s *sender) string {
			s.config("UPDATE hub_settings SET quiet_enabled = 1, quiet_start = '00:00', quiet_end = '07:00', digest_time = '08:00'")
			s.silence(time.Hour, storeconfig.Silence{RuleID: diskFull})
			incident := s.fire(diskFull, "web", "web disk at 91%")
			s.minutes(70)
			return incident
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newMuteSender(t)
			incident := waiting(s)
			tried := len(s.net.received())
			s.ack(incident)
			s.elapse(26*time.Hour, 15*time.Second)
			want(t, "messages", s.sent(), nil)
			want(t, "nothing tried again", []string{s.scalar(s.db.Metrics, "SELECT count(*) FROM notification_outbox WHERE state <> 'dropped'")}, []string{"0"})
			if got := len(s.net.received()); got != tried {
				t.Fatal("tried", got-tried, "more times")
			}
			s.metrics("DELETE FROM notification_outbox")
			s.minutes(1)
			lines := s.timeline(incident)
			if got := lines[len(lines)-1]; !strings.HasSuffix(got, " not sent to phone: the incident was acknowledged") {
				t.Fatal(lines)
			}
			if got := strings.Count(strings.Join(lines, "\n"), "acknowledged"); got != 1 {
				t.Fatal("said", got, "times", lines)
			}
		})
	}
}

func TestFR_INC_05_ARY142_5_AnAcknowledgementBeforeAnythingWasQueuedIsSaidOnce(t *testing.T) {
	t.Parallel()
	for name, waiting := range map[string]func(s *sender) (incident string){
		"while the hub settles after a restore": func(s *sender) string {
			s.config("UPDATE hub_settings SET restored_at = ?, restore_grace_seconds = 600", s.clock.Now().Unix())
			incident := s.fire(hostOffline, "web", "web stopped reporting")
			s.minutes(1)
			return incident
		},
		"behind a mute": func(s *sender) string {
			s.silence(time.Hour, storeconfig.Silence{RuleID: hostOffline})
			incident := s.fire(hostOffline, "web", "web stopped reporting")
			s.minutes(5)
			return incident
		},
		"behind a mute set during the group wait": func(s *sender) string {
			incident := s.fire(hostOffline, "web", "web stopped reporting")
			s.silence(time.Hour, storeconfig.Silence{IncidentID: incident})
			s.elapse(time.Minute, time.Second)
			return incident
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newMuteSender(t)
			incident := waiting(s)
			s.ack(incident)
			s.events = nil
			s.minutes(1)
			if got := strings.Join(s.events, "\n"); !strings.Contains(got, `"incident_id":"`+incident+`","change":"updated"`) {
				t.Fatal("the screen was not told", got)
			}
			s.minutes(120)
			s.restart()
			s.wire()
			s.minutes(8 * 24 * 60)
			want(t, "messages", s.sent(), nil)
			if got := strings.Count(strings.Join(s.timeline(incident), "\n"), unsent); got != 1 {
				t.Fatal(s.timeline(incident))
			}
		})
	}
}

func TestFR_INC_05_ARY142_5_ANoteOfAPersonIsNotTakenForTheHubsOwn(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	s.silence(time.Hour, storeconfig.Silence{RuleID: hostOffline})
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.minutes(5)
	s.ack(incident)
	s.config("INSERT INTO incident_events (id, incident_id, ts, type, text) VALUES (?, ?, 0, 'acknowledged', 'Acknowledged by a: the incident was acknowledged')",
		ids.New(ids.IncidentEvent, s.clock.Now()), incident)
	s.minutes(5)
	if got := strings.Join(s.timeline(incident), "\n"); !strings.Contains(got, unsent) {
		t.Fatal(got)
	}
}

func TestFR_INC_05_ARY142_5_WithNoChannelThereIsNothingThatWasNotSent(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.config("UPDATE hub_settings SET restored_at = ?, restore_grace_seconds = 600", s.clock.Now().Unix())
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.ack(incident)
	s.minutes(20)
	want(t, "timeline", s.timeline(incident), nil)
}

func TestFR_ALERT_06_ARY142_3_OnlyAChannelThatHeardTheAlertHearsThatItRecovered(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	s.channel("watch")
	s.net.answers(func(to string) (int, string) {
		if to == "watch" {
			return 500, ""
		}
		return 200, ""
	})
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.elapse(45*time.Second, time.Second)
	s.ack(incident)
	s.net.answers(nil)
	s.minutes(90)
	s.recover(incident)
	s.minutes(5)
	want(t, "messages", s.sent(), []string{"30s phone p5 web stopped reporting", "1h31m15s phone p3 Recovered: web stopped reporting"})
	lines := strings.Join(s.timeline(incident), "\n")
	if !strings.Contains(lines, "Alert not sent to watch: the incident was acknowledged") || strings.Contains(lines, unsent) ||
		strings.Contains(lines, unsentPhone) || strings.Contains(lines, "Recovery not sent") {
		t.Fatal(lines)
	}
}

func TestFR_ALERT_06_ARY142_3_NothingThatNeverArrivedRecovers(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.ack(incident)
	s.recover(incident)
	s.minutes(30)
	want(t, "messages", s.sent(), nil)
	want(t, "timeline", s.timeline(incident), []string{unsentPhone})
}

func TestFR_ALERT_06_ARY142_4_OnlyTheAcknowledgedAlertLeavesAGroupedMessage(t *testing.T) {
	t.Parallel()
	for _, acked := range []int{0, 1, 2} {
		s := newMuteSender(t)
		titles := []string{"first", "second", "third"}
		incidents := []string{s.fire(hostOffline, "web", titles[0]), s.fire(diskFull, "web", titles[1]), s.fire(certEnds, "web", titles[2])}
		s.ack(incidents[acked])
		s.minutes(2)
		got := s.net.received()
		if len(got) != 1 {
			t.Fatal(acked, s.sent())
		}
		for i, incident := range incidents {
			if strings.Contains(got[0].body, incident) != (i != acked) {
				t.Fatal(acked, i, got[0].title, got[0].body)
			}
		}
		if !strings.HasPrefix(got[0].title, "2 alerts on web: ") {
			t.Fatal(got[0].title)
		}
	}
}

func TestFR_INC_02_ARY142_2_AMessageOnItsWayArrivesOnce(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.net.during = func(string, string) { s.ack(incident) }
	s.minutes(1)
	s.net.during = nil
	s.minutes(60)
	s.recover(incident)
	s.minutes(5)
	want(t, "messages", titlesOf(s.sent()), []string{"web stopped reporting", "Recovered: web stopped reporting"})
	want(t, "timeline", s.timeline(incident), []string{"notified: Alert sent to phone", "notified: Recovery sent to phone"})
}

func TestFR_INC_02_ARY142_ReopenedBeforeTheMessageWasCancelledItIsSentAsBefore(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	s.net.status(500)
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.elapse(45*time.Second, time.Second)
	s.net.status(200)
	s.config("INSERT INTO incident_events (id, incident_id, ts, type, text) VALUES (?, ?, 0, 'acknowledged', 'Acknowledged')",
		ids.New(ids.IncidentEvent, s.clock.Now()), incident)
	s.ack(incident)
	s.recover(incident)
	s.reopenIncident(incident)
	s.minutes(5)
	want(t, "messages", titlesOf(s.sent()), []string{"web stopped reporting"})
}

func TestFR_INC_02_ARY142_AnOldAcknowledgementDoesNotCancelAReopenedAlertThatNowWakes(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	s.config("UPDATE alert_rules SET remind_every_seconds = 0")
	incident := s.fire(diskFull, "web", "web disk at 91%")
	s.minutes(10)
	s.config("INSERT INTO incident_events (id, incident_id, ts, type, text) VALUES (?, ?, ?, 'acknowledged', 'Acknowledged')",
		ids.New(ids.IncidentEvent, s.clock.Now()), incident, s.clock.Now().Unix())
	s.ack(incident)
	s.minutes(1)
	s.config("UPDATE incidents SET status = 'resolved', resolved_at = ?, resolve_reason = 'manual' WHERE id = ?", s.clock.Now().Unix(), incident)
	s.minutes(1)
	s.reopenIncident(incident)
	s.minutes(5)
	s.config("UPDATE alert_rules SET urgency = 'wake' WHERE id = ?", diskFull)
	s.minutes(5)
	want(t, "messages", titlesOf(s.sent()), []string{"web disk at 91%"})
}
