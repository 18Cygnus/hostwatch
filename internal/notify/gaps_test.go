package notify_test

import (
	"encoding/json/v2"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/ids"
	"github.com/18cygnus/hostwatch/internal/notify"
	"github.com/18cygnus/hostwatch/internal/secrets"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
)

func TestFR_ALERT_08_S1_S2_AReminderDoesNotNameAnAlertWhoseMuteEndedInTheSamePass(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	s.config("UPDATE alert_rules SET remind_every_seconds = 3600 WHERE id = ?", hostOffline)
	muted := s.fire(hostOffline, "web", "muted one")
	s.elapse(time.Minute, time.Second)
	reminding := s.fire(hostOffline, "web", "reminding one")
	s.minutes(5)
	due := s.scalar(s.db.Hostwatch, "SELECT next_repeat_at - ? FROM incidents WHERE id = ?", s.clock.Now().Unix(), reminding)
	left, err := time.ParseDuration(due + "s")
	if err != nil {
		t.Fatal(err)
	}
	s.silence(left, storeconfig.Silence{IncidentID: muted})
	before := len(s.net.received())
	s.minutes(63)
	for _, p := range s.net.received()[before:] {
		if strings.Contains(p.body, muted) && !strings.HasSuffix(p.title, " ended)") {
			t.Fatal("named twice: ", titlesOf(s.sent()))
		}
	}
	if n := len(slices.DeleteFunc(titlesOf(s.sent()), func(title string) bool { return !strings.HasSuffix(title, " ended)") })); n != 1 {
		t.Fatal(titlesOf(s.sent()))
	}
	for _, line := range s.timeline(muted) {
		if strings.HasPrefix(line, "note: Reminder") {
			t.Fatal("a reminder was queued for an alert whose mute message is on its way", line)
		}
	}
}

func TestFR_ALERT_08_ATimelineSaysThereIsNoChannelWhenAToldAlertsMuteEndsWithoutOne(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.minutes(5)
	s.silence(time.Hour, storeconfig.Silence{IncidentID: incident})
	s.config("DELETE FROM alert_rule_channels")
	s.minutes(65)
	want(t, "messages", titlesOf(s.sent()), []string{"web stopped reporting"})
	if got := s.timeline(incident); got[len(got)-1] != "note: No channel to notify" {
		t.Fatal(got)
	}
}

func TestFR_ALERT_08_S1_AReleaseThatWasNotWrittenIsNotSentIntoTheNextMute(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.minutes(1)
	s.net.status(500)
	s.silence(time.Minute, storeconfig.Silence{IncidentID: incident})
	s.config(refuseWrite("UPDATE OF held_since ON incidents WHEN new.held_since IS NULL"))
	s.elapse(2*time.Minute, 15*time.Second)
	s.silence(time.Hour, storeconfig.Silence{IncidentID: incident})
	s.config("DROP TRIGGER refused")
	s.d.Dispatch(s.ctx)
	s.net.status(200)
	s.minutes(45)
	want(t, "messages during the second mute", titlesOf(s.sent())[1:], nil)
	s.minutes(30)
	want(t, "messages", titlesOf(s.sent())[1:], []string{"Still firing: web stopped reporting (mute ended)"})
}

func TestFR_ALERT_08_S3_ACheckThatHasNotRunSinceTheStartConfirmsNothing(t *testing.T) {
	t.Parallel()
	s := newMutedWorld(t)
	s.checks[1].failing = true
	s.elapse(20 * time.Minute)
	s.silence(time.Hour, storeconfig.Silence{RuleID: checkFails})
	stopped := s.checks
	s.down(2*time.Hour, func() { s.checks = []*lawCheck{stopped[0], stopped[2]} })
	s.elapse(10 * time.Minute)
	for _, title := range s.titles() {
		if strings.HasSuffix(title, " ended)") {
			t.Fatal("confirmed from a result of before the stop: ", s.titles())
		}
	}
	s.checks = stopped
	s.elapse(10 * time.Minute)
	if got := s.titles(); got[len(got)-1] != "Still firing: c1 is failing (mute ended)" {
		t.Fatal(got)
	}
}

func TestFR_ALERT_10_D5_TheDigestDoesNotWaitForTheHostsIntervalNorStartOne(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	s.config("UPDATE alert_rules SET remind_every_seconds = 0")
	s.fire(diskFull, "web", "held")
	s.until(7*time.Hour + 58*time.Minute)
	s.fire(hostOffline, "web", "wakes")
	s.elapse(3*time.Minute, time.Second)
	got := s.sent()
	want(t, "the digest is on time", got[len(got)-1:], []string{"8h0m0s phone p3 1 still needs attention"})

	alone := newQuietSender(t)
	alone.config("UPDATE alert_rules SET remind_every_seconds = 0")
	alone.fire(diskFull, "web", "held")
	alone.until(8*time.Hour + time.Minute)
	alone.fire(certEnds, "web", "after the digest")
	alone.elapse(3*time.Minute, time.Second)
	got = alone.sent()
	want(t, "no interval after the digest", got[len(got)-1:], []string{"8h1m30s phone p3 after the digest"})
}

func TestFR_ALERT_10_S4_AnAcknowledgedAlertIsStillInTheDigestOfOthersAndMarked(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	seen := s.fire(diskFull, "web", "web disk at 91%")
	s.fire(diskFull, "db", "db disk at 95%")
	gone := s.fire(diskFull, "api", "api disk at 99%")
	s.minutes(30)
	s.ack(seen)
	s.ack(gone)
	s.recover(gone)
	s.until(8*time.Hour + 2*time.Minute)
	want(t, "messages", titlesOf(s.sent()), []string{"1 still needs attention, 1 acknowledged, 1 recovered"})
	body := "\n" + s.net.received()[0].body
	from := 0
	for _, part := range []string{"\nSince 1 Jan 00:00 UTC: db disk at 95%", "\nAcknowledged. Since 1 Jan 00:00 UTC: web disk at 91%",
		"\nAcknowledged. Recovered 1 Jan 00:30 UTC: api disk at 99%"} {
		at := strings.Index(body[from:], part)
		if at < 0 {
			t.Fatalf("no %q after byte %d in\n%s", part, from, body)
		}
		from += at + len(part)
	}
	s.recover(seen)
	s.until(9 * time.Hour)
	want(t, "who was told in a digest is told of the recovery", titlesOf(s.sent())[1:], []string{"Recovered: web disk at 91%"})
}

func TestFR_ALERT_10_S4_ADigestOfOnlyAcknowledgedAlertsIsNotSent(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	seen := s.fire(diskFull, "web", "web disk at 91%")
	gone := s.fire(diskFull, "api", "api disk at 99%")
	s.minutes(30)
	s.ack(seen)
	s.ack(gone)
	s.recover(gone)
	s.until(9 * time.Hour)
	s.recover(seen)
	s.until(10 * time.Hour)
	want(t, "messages", s.sent(), nil)
	for _, incident := range []string{seen, gone} {
		want(t, "timeline", s.timeline(incident), []string{unsentPhone})
	}
}

func TestFR_ALERT_10_S4_TheRecoveryOfAnAcknowledgedAlertThatArrivedStillComesInTheMorning(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	s.config("UPDATE hub_settings SET quiet_start = '00:10'")
	seen := s.fire(diskFull, "web", "web disk at 91%")
	s.minutes(5)
	s.ack(seen)
	s.minutes(20)
	s.recover(seen)
	s.until(9 * time.Hour)
	want(t, "messages", titlesOf(s.sent()), []string{"web disk at 91%", "The overnight alert recovered"})
}

func TestFR_ALERT_10_S4_AReopenedAlertIsNewsAgainInTheDigest(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	incident := s.fire(diskFull, "web", "web disk at 91%")
	s.minutes(30)
	s.config("INSERT INTO incident_events (id, incident_id, ts, type, text) VALUES (?, ?, ?, 'acknowledged', 'Acknowledged')",
		ids.New(ids.IncidentEvent, s.clock.Now()), incident, s.clock.Now().Unix())
	s.ack(incident)
	s.recover(incident)
	s.reopenIncident(incident)
	s.until(9 * time.Hour)
	want(t, "messages", titlesOf(s.sent()), []string{"1 still needs attention"})
	if body := s.net.received()[0].body; strings.Contains(body, "Acknowledged") {
		t.Fatal(body)
	}
}

func TestFR_ALERT_10_S4_WhatNobodyAcknowledgedStillSendsTheDigest(t *testing.T) {
	t.Parallel()
	for title, other := range map[string]func(s *sender){
		"1 acknowledged, 1 recovered": func(s *sender) { s.recover(s.fire(diskFull, "db", "db disk at 95%")) },
		"1 acknowledged, 1 closed": func(s *sender) {
			s.config("UPDATE incidents SET status = 'resolved', resolved_at = ?, resolve_reason = 'manual' WHERE id = ?",
				s.clock.Now().Unix(), s.fire(diskFull, "db", "db disk at 95%"))
		},
		"1 acknowledged": func(s *sender) {
			s.wentOut(10*time.Minute, 20*time.Minute, 1, 10*time.Minute)
		},
	} {
		t.Run(title, func(t *testing.T) {
			s := newQuietSender(t)
			seen := s.fire(diskFull, "web", "web disk at 91%")
			s.ack(seen)
			other(s)
			s.until(9 * time.Hour)
			if got := s.net.received(); len(got) != 1 || !strings.Contains(got[0].body, "Acknowledged. Since 1 Jan 00:00 UTC: web disk at 91%") {
				t.Fatal(titlesOf(s.sent()))
			}
			want(t, "title", titlesOf(s.sent()), []string{title})
		})
	}
}

func TestFR_ALERT_10_S4_WhatNobodyAcknowledgedIsNamedBeforeALongListOfWhatSomeoneDid(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	for i := range 34 {
		host := fmt.Sprintf("host-number-%d", i)
		s.ack(s.fire(diskFull, host, host+" disk at 91%"))
	}
	open := s.fire(diskFull, "db", "db disk at 99%")
	s.until(9 * time.Hour)
	got := s.net.received()
	want(t, "messages", titlesOf(s.sent()), []string{"1 still needs attention, 34 acknowledged"})
	if !strings.Contains(got[0].body, open) || !strings.Contains(got[0].body, "more not shown") {
		t.Fatal(got[0].body)
	}
}

func TestFR_NOTIF_07_ARY142_AWebhookIsToldOfAnAcknowledgementInItsOwnField(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	channel := s.scalar(s.db.Hostwatch, "SELECT id FROM notification_channels")
	s.config("UPDATE notification_channels SET type = 'webhook', config_enc = ?",
		s.key.Seal(secrets.ChannelConfig(channel), []byte(`{"url":"https://hooks.example/hw","format":"json"}`)))
	s.ack(s.fire(diskFull, "web", "web disk at 91%"))
	s.fire(diskFull, "db", "db disk at 95%")
	s.until(9 * time.Hour)
	got := s.net.received()
	if len(got) != 1 {
		t.Fatal(got)
	}
	var m notify.Message
	if err := json.Unmarshal([]byte(got[0].body), &m); err != nil || len(m.Alerts) != 2 {
		t.Fatal(err, got[0].body)
	}
	for i, acknowledged := range []bool{false, true} {
		if a := m.Alerts[i]; a.Acknowledged != acknowledged || a.When != "Since 1 Jan 00:00 UTC" {
			t.Fatal(i, got[0].body)
		}
	}
}

func TestFR_ALERT_08_S2_AClockSetBackToTheSecondOfAnEarlierMuteStillSpeaksForTheNewOne(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.minutes(5)
	first := s.clock.Now()
	s.unmute(s.silence(time.Hour, storeconfig.Silence{IncidentID: incident}))
	s.minutes(10)
	s.clock.jump(first.Sub(s.clock.Now()))
	s.unmute(s.silence(time.Hour, storeconfig.Silence{IncidentID: incident}))
	s.minutes(10)
	want(t, "messages", titlesOf(s.sent())[1:], []string{"Still firing: web stopped reporting (mute ended)", "Still firing: web stopped reporting (mute ended)"})
}
