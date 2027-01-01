package notify_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/alert"
	"github.com/18cygnus/hostwatch/internal/ids"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func newMuteSender(t testing.TB) *sender {
	t.Helper()
	s := newSender(t)
	s.cover = alert.Silencer{}
	s.wire()
	s.channel("phone")
	return s
}

func (w *queueWorld) silence(length time.Duration, match storeconfig.Silence) string {
	w.t.Helper()
	now := w.clock.Now()
	match.ID, match.StartsAt, match.EndsAt = w.newID(ids.Silence), now.Unix(), now.Add(length).Unix()
	if err := w.db.Hostwatch.Writer.Do(w.ctx, func(tx *sqlitex.Tx) error {
		if err := storeconfig.InsertSilence(w.ctx, tx, match); err != nil {
			return err
		}
		open, err := storeconfig.OpenIncidentIDs(w.ctx, tx)
		if err != nil {
			return err
		}
		return alert.Hold(w.ctx, tx, now, open...)
	}); err != nil {
		w.t.Fatal(err)
	}
	return match.ID
}

func (w *queueWorld) unmute(silence string) {
	w.t.Helper()
	if err := w.db.Hostwatch.Writer.Do(w.ctx, func(tx *sqlitex.Tx) error {
		_, err := storeconfig.EndSilence(w.ctx, tx, silence, w.clock.Now().Unix())
		return err
	}); err != nil {
		w.t.Fatal(err)
	}
}

func (s *sender) minutes(n int) { s.elapse(time.Duration(n)*time.Minute, 15*time.Second) }

func titlesOf(sent []string) (out []string) {
	for _, line := range sent {
		out = append(out, strings.SplitN(line, " ", 4)[3])
	}
	return out
}

func TestFR_ALERT_08_1_6_AnAlertFiringDuringAMuteSendsNothingAlsoWhenItWakes(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	s.silence(time.Hour, storeconfig.Silence{RuleID: hostOffline})
	s.minutes(10)
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.minutes(49)
	want(t, "messages during the mute", s.sent(), nil)
	want(t, "rows", s.queue(), nil)
	want(t, "the incident is still open", []string{s.scalar(s.db.Hostwatch, "SELECT status FROM incidents WHERE id = ?", incident)}, []string{"open"})
	want(t, "timeline", s.timeline(incident), []string{"muted: Notifications muted"})
	s.minutes(2)
	want(t, "messages", s.sent(), []string{"1h0m30s phone p5 Still firing: web stopped reporting (mute ended)"})
	s.minutes(30)
	want(t, "messages", titlesOf(s.sent()), []string{"Still firing: web stopped reporting (mute ended)"})
	want(t, "timeline", s.timeline(incident),
		[]string{"muted: Notifications muted", "unmuted: Mute ended", "notified: Mute ended message sent to phone"})
}

func TestFR_ALERT_08_2_3_S2_OverlappingMutesSpeakOnceWhenTheLastOneEnds(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.minutes(1)
	s.silence(time.Hour, storeconfig.Silence{IncidentID: incident})
	s.silence(2*time.Hour, storeconfig.Silence{RuleID: hostOffline})
	s.silence(30*time.Minute, storeconfig.Silence{HostID: s.host("web")})
	s.minutes(119)
	want(t, "messages", titlesOf(s.sent()), []string{"web stopped reporting"})
	s.minutes(2)
	want(t, "messages", titlesOf(s.sent()), []string{"web stopped reporting", "Still firing: web stopped reporting (mute ended)"})
}

func TestFR_ALERT_08_7_AMuteOfAToldIncidentSpeaksOnceAtItsEndAndRemindersGoOnFromThere(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.minutes(5)
	s.silence(time.Hour, storeconfig.Silence{IncidentID: incident})
	s.minutes(61)
	want(t, "messages", titlesOf(s.sent()), []string{"web stopped reporting", "Still firing: web stopped reporting (mute ended)"})
	s.minutes(235)
	want(t, "no reminder within four hours of the mute ending", titlesOf(s.sent())[2:], nil)
	s.minutes(10)
	want(t, "a reminder", titlesOf(s.sent())[2:], []string{"Still firing: web stopped reporting"})
}

func TestFR_ALERT_08_8_UnmuteNowWaitsForTheLastCover(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	one := s.silence(time.Hour, storeconfig.Silence{IncidentID: incident})
	two := s.silence(4*time.Hour, storeconfig.Silence{RuleID: hostOffline})
	s.minutes(5)
	s.unmute(one)
	s.minutes(5)
	want(t, "messages", s.sent(), nil)
	s.unmute(two)
	s.minutes(1)
	want(t, "messages", s.sent(), []string{"10m30s phone p5 Still firing: web stopped reporting (mute ended)"})
}

func TestFR_ALERT_08_4_5_S2_S6_AHubThatWasOffKeepsTheMuteAndSpeaksOnceAfterIt(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.silence(time.Hour, storeconfig.Silence{IncidentID: incident})
	s.minutes(10)
	s.restart()
	s.wire()
	s.minutes(10)
	want(t, "messages during the mute after a restart", s.sent(), nil)
	s.clock.Advance(8 * time.Hour)
	s.restart()
	s.wire()
	s.minutes(5)
	want(t, "messages", titlesOf(s.sent()), []string{"Still firing: web stopped reporting (mute ended)"})
}

func TestFR_ALERT_08_9_D1_AHubThatDiesBetweenTheTwoWritesOfAReleaseSpeaksOnce(t *testing.T) {
	t.Parallel()
	for name, broken := range map[string]struct{ make, heal func(s *sender) }{
		"after the queue, before the incident": {
			func(s *sender) {
				s.config(refuseWrite("UPDATE OF held_since ON incidents WHEN new.held_since IS NULL"))
			},
			func(s *sender) { s.config("DROP TRIGGER refused") },
		},
		"before the queue": {
			func(s *sender) { s.metrics(refuseWrite("INSERT ON notification_outbox")) },
			func(s *sender) { s.metrics("DROP TRIGGER refused") },
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newMuteSender(t)
			s.channel("watch")
			incident := s.fire(hostOffline, "web", "web stopped reporting")
			s.silence(time.Minute, storeconfig.Silence{IncidentID: incident})
			broken.make(s)
			s.minutes(3)
			s.restart()
			s.wire()
			broken.heal(s)
			s.minutes(30)
			got := titlesOf(s.sent())
			want(t, "one message per channel", got, []string{"Still firing: web stopped reporting (mute ended)", "Still firing: web stopped reporting (mute ended)"})
			want(t, "released", []string{s.scalar(s.db.Hostwatch, "SELECT coalesce(held_since, '-') FROM incidents WHERE id = ?", incident)}, []string{"-"})
		})
	}
}

func TestFR_ALERT_08_10_ANewIncidentAfterAnIncidentMuteSpeaks(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	first := s.fire(hostOffline, "web", "first")
	s.minutes(5)
	s.silence(time.Hour, storeconfig.Silence{IncidentID: first})
	s.recover(first)
	s.fire(hostOffline, "web", "second")
	s.minutes(5)
	want(t, "messages", titlesOf(s.sent()), []string{"first", "second"})
}

func TestFR_ALERT_08_S1_WhatWaitsInTheQueueWhenAMuteBeginsIsDroppedWithATrace(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.silence(time.Hour, storeconfig.Silence{IncidentID: incident})
	s.minutes(2)
	want(t, "messages", s.sent(), nil)
	want(t, "rows", s.queue(), []string{"dropped 0 the alert is muted"})
	want(t, "timeline", s.timeline(incident), []string{"muted: Notifications muted", "note: Alert not sent to phone: the alert is muted"})
	s.minutes(61)
	want(t, "messages", titlesOf(s.sent()), []string{"Still firing: web stopped reporting (mute ended)"})
}

func TestFR_ALERT_08_S1_ARetryInTheQueueIsNotSentOnceMuted(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	s.net.status(500)
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.elapse(31*time.Second, time.Second)
	s.silence(time.Hour, storeconfig.Silence{IncidentID: incident})
	s.net.status(200)
	s.minutes(50)
	want(t, "messages", s.sent(), nil)
}

func TestFR_ALERT_08_D1_APresetSetAtTheSameSecondStillSpeaks(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	for range 3 {
		s.unmute(s.silence(time.Hour, storeconfig.Silence{IncidentID: incident}))
		s.d.Dispatch(s.ctx)
	}
	last := s.silence(time.Hour, storeconfig.Silence{IncidentID: incident})
	s.minutes(5)
	want(t, "messages while muted again", s.sent(), nil)
	s.unmute(last)
	s.minutes(5)
	want(t, "messages", titlesOf(s.sent()), []string{"Still firing: web stopped reporting (mute ended)"})
}

func TestFR_ALERT_08_S2_AClockSetBackCannotReuseTheKeyOfAnEarlierMute(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	for range 2 {
		s.minutes(2)
		s.unmute(s.silence(time.Hour, storeconfig.Silence{IncidentID: incident}))
		s.minutes(2)
		s.clock.jump(-2 * time.Minute)
	}
	s.minutes(10)
	want(t, "one message for each of the two mutes", titlesOf(s.sent())[1:],
		[]string{"Still firing: web stopped reporting (mute ended)", "Still firing: web stopped reporting (mute ended)"})
}

func TestFR_ALERT_08_L4_5_AnAcknowledgedOrClosedOrDeletedAlertLeavesNoMessageBehind(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(s *sender, incident string){
		"acknowledged": func(s *sender, incident string) { s.ack(incident) },
		"closed by hand": func(s *sender, incident string) {
			s.config("UPDATE incidents SET status = 'resolved', resolved_at = ?, resolve_reason = 'manual', held_since = NULL WHERE id = ?",
				s.clock.Now().Unix(), incident)
		},
		"its channel deleted": func(s *sender, _ string) { s.config("DELETE FROM notification_channels") },
		"its incident deleted": func(s *sender, incident string) {
			s.config("DELETE FROM incidents WHERE id = ?", incident)
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newMuteSender(t)
			incident := s.fire(hostOffline, "web", "web stopped reporting")
			s.silence(time.Hour, storeconfig.Silence{RuleID: hostOffline})
			s.minutes(5)
			end(s, incident)
			s.minutes(120)
			want(t, "messages", s.sent(), nil)
		})
	}
}

func TestFR_ALERT_08_S1_AMuteOfAnAcknowledgedAlertStopsWhatStillWaitsForIt(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.ack(incident)
	s.silence(time.Hour, storeconfig.Silence{IncidentID: incident})
	s.minutes(90)
	want(t, "messages", s.sent(), nil)
	want(t, "rows", s.queue(), []string{"dropped 0 the incident was acknowledged"})
}

func TestFR_ALERT_08_K4_AnAcknowledgedAlertHasOneMutedLineAndNoMuteEnded(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.minutes(5)
	s.silence(time.Hour, storeconfig.Silence{IncidentID: incident})
	s.ack(incident)
	s.minutes(90)
	lines := []string{"notified: Alert sent to phone", "muted: Notifications muted"}
	want(t, "timeline", s.timeline(incident), lines)
	want(t, "nothing is held any more", []string{s.scalar(s.db.Hostwatch, "SELECT coalesce(held_since, 0) FROM incidents WHERE id = ?", incident)}, []string{"0"})
	s.silence(time.Hour, storeconfig.Silence{IncidentID: incident})
	s.minutes(90)
	want(t, "a second mute is a second line", s.timeline(incident), append(lines, "muted: Notifications muted"))
}

func TestFR_ALERT_08_K4_ARecoveryUnderAMuteDoesNotSayMutedAgain(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.minutes(5)
	s.silence(time.Hour, storeconfig.Silence{IncidentID: incident})
	s.recover(incident)
	s.minutes(90)
	want(t, "timeline", s.timeline(incident), []string{"notified: Alert sent to phone", "muted: Notifications muted",
		"unmuted: Mute ended", "notified: Recovery sent to phone"})
}

func TestFR_ALERT_08_K4_AReopenedAlertUnderTheSameMuteSaysSoAgain(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.minutes(5)
	s.silence(time.Hour, storeconfig.Silence{IncidentID: incident})
	s.recover(incident)
	s.minutes(5)
	s.reopenIncident(incident)
	want(t, "timeline", s.timeline(incident), []string{"notified: Alert sent to phone", "muted: Notifications muted",
		"reopened: Reopened", "muted: Notifications muted"})
}

func TestFR_ALERT_09_K4_AMaintenanceWindowAfterAMuteThatEndedIsItsOwnLine(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.minutes(5)
	s.silence(10*time.Minute, storeconfig.Silence{IncidentID: incident})
	s.minutes(15)
	s.ack(incident)
	s.plan(once(30*time.Minute, time.Hour))
	s.minutes(60)
	want(t, "timeline", s.timeline(incident), []string{"notified: Alert sent to phone", "muted: Notifications muted", "unmuted: Mute ended",
		"notified: Mute ended message sent to phone", "muted: Notifications muted"})
}

func TestFR_ALERT_08_S6_AnUnmutedAlertStaysUnmutedWhenTheClockGoesBack(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.minutes(5)
	silence := s.silence(time.Hour, storeconfig.Silence{IncidentID: incident})
	s.minutes(5)
	s.unmute(silence)
	s.clock.jump(-2 * time.Minute)
	s.minutes(10)
	want(t, "messages", titlesOf(s.sent()), []string{"web stopped reporting", "Still firing: web stopped reporting (mute ended)"})
}

func TestFR_ALERT_08_S1_AnAcknowledgementDuringAMuteLeavesItMuted(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	s.net.status(500)
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.elapse(31*time.Second, time.Second)
	s.silence(time.Hour, storeconfig.Silence{IncidentID: incident})
	s.ack(incident)
	s.d.Dispatch(s.ctx)
	s.net.status(200)
	s.minutes(90)
	want(t, "messages", s.sent(), nil)
}

func TestFR_ALERT_08_S3_ARecoveryUnderAMuteIsToldAtItsEndToThoseWhoHeardTheAlert(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	s.config("UPDATE hub_settings SET timezone = 'Asia/Jakarta'")
	offline := s.fire(hostOffline, "web", "web stopped reporting")
	disk := s.fire(diskFull, "web", "web disk at 91%")
	s.minutes(5)
	silence := s.silence(time.Hour, storeconfig.Silence{HostID: s.host("web")})
	unheard := s.fire(diskFull, "db", "db disk at 91%")
	s.silence(time.Hour, storeconfig.Silence{HostID: s.host("db")})
	s.minutes(5)
	s.recover(offline)
	s.minutes(1)
	s.recover(disk)
	s.recover(unheard)
	s.minutes(40)
	want(t, "messages during the mute", titlesOf(s.sent()), []string{"2 alerts on web: web stopped reporting"})
	s.unmute(silence)
	s.minutes(20)
	got := titlesOf(s.sent())[1:]
	if len(got) != 1 || !strings.HasPrefix(got[0], "Recovered: 2 alerts on web: ") {
		t.Fatal("one message for the host", got)
	}
	body := s.net.received()[len(s.net.received())-1].body
	for _, part := range []string{"Recovered at 1 Jan 07:10 WIB, while muted.", "Recovered at 1 Jan 07:11 WIB, while muted."} {
		if !strings.Contains(body, part) {
			t.Fatalf("no %q in\n%s", part, body)
		}
	}
	s.minutes(120)
	want(t, "nothing more", titlesOf(s.sent())[2:], nil)
}

func TestFR_ALERT_08_S3_D4_ARecoveryWhileMutedIsKeptUntilTheMuteEndsDaysLater(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.minutes(5)
	s.silence(3*24*time.Hour, storeconfig.Silence{IncidentID: incident})
	s.recover(incident)
	s.clock.Advance(2 * 24 * time.Hour)
	s.restart()
	s.wire()
	s.minutes(5)
	want(t, "messages during the mute", titlesOf(s.sent()), []string{"web stopped reporting"})
	s.clock.Advance(24 * time.Hour)
	s.restart()
	s.wire()
	s.minutes(5)
	want(t, "messages", titlesOf(s.sent()), []string{"web stopped reporting", "Recovered: web stopped reporting"})
}

func TestFR_ALERT_08_S3_AMuteThatBeginsAfterTheRecoveryDoesNotHoldIt(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.minutes(5)
	s.config(`UPDATE incidents SET status = 'resolved', resolved_at = ?, resolve_reason = 'recovered' WHERE id = ?`,
		s.clock.Now().Unix(), incident)
	s.clock.Advance(time.Second)
	s.silence(time.Hour, storeconfig.Silence{RuleID: hostOffline})
	s.minutes(5)
	want(t, "messages", titlesOf(s.sent()), []string{"web stopped reporting", "Recovered: web stopped reporting"})
}

func TestFR_ALERT_08_L4_4_MutingAHostWithFiveIncidentsAndUnmutingSaysThemInOneMessage(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	var incidents []string
	for _, rule := range []string{hostOffline, diskFull, diskFull, diskFull, certEnds} {
		incidents = append(incidents, s.fire(rule, "web", "alert"))
	}
	s.minutes(10)
	silence := s.silence(time.Hour, storeconfig.Silence{HostID: s.host("web")})
	s.minutes(10)
	s.unmute(silence)
	s.minutes(10)
	want(t, "messages", titlesOf(s.sent()), []string{"5 alerts on web: alert", "Still firing: 5 alerts on web: alert (mute ended)"})
	body := s.net.received()[1].body
	for _, incident := range incidents {
		if !strings.Contains(body, incident) {
			t.Fatal("missing", incident, body)
		}
	}
}

func TestFR_ALERT_08_L4_7_AForgottenOneHourMuteOfAWakeAlertWakesOnce(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.minutes(2)
	s.silence(time.Hour, storeconfig.Silence{IncidentID: incident})
	s.minutes(3 * 60)
	got := s.sent()[1:]
	if len(got) != 1 || got[0] != "1h2m30s phone p5 Still firing: web stopped reporting (mute ended)" {
		t.Fatal(got)
	}
}

func TestFR_ALERT_08_D1_AnIncidentWithNoChannelIsNotSentAsNewWhenTheMuteEnds(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	s.config("DELETE FROM alert_rule_channels")
	s.silence(time.Minute, storeconfig.Silence{RuleID: hostOffline})
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.minutes(3)
	s.config("INSERT INTO alert_rule_channels (rule_id, channel_id) SELECT ?, id FROM notification_channels", hostOffline)
	s.minutes(10)
	want(t, "messages", s.sent(), nil)
	want(t, "timeline", s.timeline(incident), []string{"muted: Notifications muted", "unmuted: Mute ended", "note: No channel to notify"})
}

func TestFR_ALERT_08_S1_ACheckNobodyHasNamedInAReminderWhileItIsMuted(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	first := s.fire(hostOffline, "web", "first")
	s.elapse(time.Minute, time.Second)
	second := s.fire(hostOffline, "web", "second")
	s.minutes(10)
	s.silence(10*time.Hour, storeconfig.Silence{IncidentID: second})
	s.minutes(5 * 60)
	for _, p := range s.net.received()[2:] {
		if strings.Contains(p.body, second) {
			t.Fatal("a muted incident was named", p.body)
		}
	}
	if n := len(slices.DeleteFunc(titlesOf(s.sent()), func(title string) bool { return title != "Still firing: first" })); n != 1 {
		t.Fatal(titlesOf(s.sent()), first)
	}
}

func TestFR_ALERT_08_TheStreamHearsAMuteBeginAndEnd(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.minutes(1)
	heard := func() (out []string) {
		for _, event := range s.events {
			if strings.Contains(event, "incident.changed") && strings.Contains(event, incident) {
				for _, change := range []string{"muted", "updated"} {
					if strings.Contains(event, change) {
						out = append(out, change)
					}
				}
			}
		}
		s.events = nil
		return out
	}
	heard()
	s.silence(10*time.Minute, storeconfig.Silence{IncidentID: incident})
	s.dispatch()
	want(t, "at the start", heard(), []string{"muted"})
	s.minutes(5)
	want(t, "during", heard(), nil)
	s.minutes(6)
	if got := heard(); len(got) == 0 || got[0] != "updated" {
		t.Fatal(got)
	}
}

func TestFR_ALERT_08_AMuteCoversOnlyWhatItNames(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		match func(s *sender, incident string) storeconfig.Silence
		want  []string
	}{
		"a rule":    {func(*sender, string) storeconfig.Silence { return storeconfig.Silence{RuleID: hostOffline} }, []string{"disk of web"}},
		"a host":    {func(s *sender, _ string) storeconfig.Silence { return storeconfig.Silence{HostID: s.host("web")} }, []string{"db is offline"}},
		"one alert": {func(_ *sender, i string) storeconfig.Silence { return storeconfig.Silence{IncidentID: i} }, []string{"db is offline", "disk of web"}},
		"a rule on one host": {func(s *sender, _ string) storeconfig.Silence {
			return storeconfig.Silence{RuleID: hostOffline, HostID: s.host("web")}
		}, []string{"db is offline", "disk of web"}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newMuteSender(t)
			offline := s.fire(hostOffline, "web", "web is offline")
			s.silence(time.Hour, c.match(s, offline))
			s.fire(diskFull, "web", "disk of web")
			s.fire(hostOffline, "db", "db is offline")
			s.minutes(10)
			got := titlesOf(s.sent())
			slices.Sort(got)
			want(t, "messages", got, c.want)
		})
	}
}

func TestFR_ALERT_12_ALogAlertIsNeverMarkedAsMuted(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	s.config("UPDATE alert_rules SET urgency = 'log' WHERE id = ?", diskFull)
	s.silence(time.Hour, storeconfig.Silence{HostID: s.host("web")})
	incident := s.fire(diskFull, "web", "quiet")
	s.minutes(5)
	want(t, "timeline", s.timeline(incident), nil)
}

func TestFR_ALERT_08_S1_AReleaseOfAnEarlierHoldLeavesALaterOne(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.silence(time.Hour, storeconfig.Silence{IncidentID: incident})
	held := s.scalar(s.db.Hostwatch, "SELECT held_since FROM incidents WHERE id = ?", incident)
	if err := s.db.Hostwatch.Writer.Do(s.ctx, func(tx *sqlitex.Tx) error {
		released, err := storeconfig.ReleaseIncident(s.ctx, tx, incident, s.clock.Now().Unix()-60, s.clock.Now())
		if released {
			t.Error("released a hold it did not queue for")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	want(t, "held", []string{s.scalar(s.db.Hostwatch, "SELECT held_since FROM incidents WHERE id = ?", incident)}, []string{held})
}

func TestFR_ALERT_08_D3_AMuteMessageThatNeverArrivesIsRepeatedFromTheEndOfTheMute(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.minutes(1)
	s.silence(5*time.Hour, storeconfig.Silence{IncidentID: incident})
	s.minutes(299)
	s.net.status(404)
	s.minutes(2)
	s.net.status(200)
	s.minutes(230)
	want(t, "no reminder sooner", titlesOf(s.sent()), []string{"web stopped reporting"})
	s.minutes(15)
	want(t, "messages", titlesOf(s.sent()), []string{"web stopped reporting", "Still firing: web stopped reporting"})
}

func TestFR_ALERT_08_S3_ARecoveryUnderAMuteOfARuleTurnedToLogIsNotSaidWeeksLater(t *testing.T) {
	t.Parallel()
	for name, order := range map[string]func(s *sender, incident string){
		"turned to log before it recovers": func(s *sender, incident string) {
			s.config("UPDATE alert_rules SET urgency = 'log' WHERE id = ?", hostOffline)
			s.recover(incident)
		},
		"turned to log after it recovers": func(s *sender, incident string) {
			s.recover(incident)
			s.config("UPDATE alert_rules SET urgency = 'log' WHERE id = ?", hostOffline)
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newMuteSender(t)
			incident := s.fire(hostOffline, "web", "down")
			s.minutes(5)
			s.silence(time.Hour, storeconfig.Silence{IncidentID: incident})
			order(s, incident)
			s.minutes(120)
			s.clock.Advance(20 * 24 * time.Hour)
			s.restart()
			s.wire()
			s.config("UPDATE alert_rules SET urgency = 'wake' WHERE id = ?", hostOffline)
			s.minutes(5)
			want(t, "messages", titlesOf(s.sent()), []string{"down"})
		})
	}
}

func TestFR_ALERT_08_S6_WhatNobodyHeardOfIsNotHeldAfterItRecoveredUnderAMute(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	s.silence(time.Hour, storeconfig.Silence{RuleID: diskFull})
	incident := s.fire(diskFull, "web", "disk")
	if err := s.db.Hostwatch.Writer.Do(s.ctx, func(tx *sqlitex.Tx) error {
		_, err := storeconfig.CloseIncident(s.ctx, tx, incident, storeconfig.Closing{Reason: "recovered", Event: "recovered", Text: "Recovered",
			ActorLabel: "system", At: s.clock.Now()})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	s.minutes(5)
	want(t, "held", []string{s.scalar(s.db.Hostwatch, "SELECT count(*) FROM incidents WHERE held_since IS NOT NULL")}, []string{"0"})
}

func TestFR_ALERT_08_S1_AMuteStaysInEffectWhenTheClockGoesBackPastItsStart(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.minutes(5)
	s.silence(4*time.Hour, storeconfig.Silence{IncidentID: incident})
	s.clock.jump(-3 * time.Hour)
	s.minutes(30)
	want(t, "messages", titlesOf(s.sent()), []string{"web stopped reporting"})
	s.clock.jump(3 * time.Hour)
	s.minutes(4 * 60)
	want(t, "messages", titlesOf(s.sent()), []string{"web stopped reporting", "Still firing: web stopped reporting (mute ended)"})
}

func TestFR_ALERT_08_S2_AMuteTakenBackAtOnceNamesTheAlertOnce(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.dispatch()
	for range 2 {
		id := s.silence(time.Hour, storeconfig.Silence{IncidentID: incident})
		s.unmute(id)
		s.d.Dispatch(s.ctx)
	}
	s.minutes(10)
	want(t, "messages", titlesOf(s.sent()), []string{"Still firing: web stopped reporting (mute ended)"})
}

func restoredNow(s *sender) {
	s.config("UPDATE hub_settings SET restored_at = ?, restore_grace_seconds = 600", s.clock.Now().Unix())
}

func TestFR_BACKUP_11_FR_ALERT_08_AMutedAlertOfARestoredHubSpeaksOnceAfterTheGrace(t *testing.T) {
	for name, c := range map[string]struct {
		rule       string
		left       time.Duration
		newMachine bool
		recovered  bool
		says       string
		queued     bool
	}{
		"the mute ends inside the grace":            {hostOffline, 5 * time.Minute, true, false, "Still firing: web stopped reporting (mute ended)", false},
		"the mute ends after the grace":             {hostOffline, 30 * time.Minute, true, false, "Still firing: web stopped reporting (mute ended)", false},
		"the mute ended before the restore":         {hostOffline, -time.Minute, true, false, "Still firing: web stopped reporting (mute ended)", false},
		"a disk, ended before the restore":          {diskFull, -time.Minute, true, false, "Still firing: web stopped reporting (mute ended)", false},
		"the same machine, the mute ends inside":    {hostOffline, 5 * time.Minute, false, false, "Still firing: web stopped reporting (mute ended)", false},
		"a disk message that waits in the queue":    {diskFull, -time.Minute, false, false, "Still firing: web stopped reporting (mute ended)", true},
		"recovered under a mute that ends inside":   {diskFull, 5 * time.Minute, true, true, "Recovered: web stopped reporting", false},
		"recovered under a mute that ends after":    {diskFull, 30 * time.Minute, true, true, "Recovered: web stopped reporting", false},
		"recovered under a mute that ended earlier": {diskFull, -time.Minute, true, true, "Recovered: web stopped reporting", false},
	} {
		t.Run(name, func(t *testing.T) {
			s := newMuteSender(t)
			incident := s.fire(c.rule, "web", "web stopped reporting")
			s.minutes(2)
			told := len(s.sent())
			length := 2 * time.Minute
			if c.left > 0 {
				length += c.left
			}
			s.silence(length, storeconfig.Silence{RuleID: c.rule})
			s.minutes(1)
			if c.recovered {
				s.config("UPDATE incidents SET status = 'resolved', resolved_at = ?, resolve_reason = 'recovered', next_repeat_at = NULL WHERE id = ?",
					s.clock.Now().Add(-30*time.Second).Unix(), incident)
				s.d.Dispatch(s.ctx)
			}
			if c.left < 0 {
				s.clock.Advance(2 * time.Minute)
			} else {
				s.clock.Advance(time.Minute)
			}
			s.clock.Advance(20 * time.Minute * time.Duration(map[bool]int{true: 1}[c.recovered]))
			if c.queued {
				held := s.scalar(s.db.Hostwatch, "SELECT held_since FROM incidents WHERE id = ?", incident)
				s.d.Dispatch(s.ctx)
				want(t, "queued", []string{s.scalar(s.db.Metrics, "SELECT kind || ' ' || state FROM notification_outbox ORDER BY id DESC LIMIT 1")}, []string{"mute_expired pending"})
				s.config("UPDATE incidents SET held_since = ? WHERE id = ?", held, incident)
			}
			if c.newMachine {
				s.metrics("DELETE FROM notification_outbox")
			}
			restoredNow(s)
			s.minutes(9)
			if got := s.sent()[told:]; len(got) != 0 {
				t.Fatal("inside the grace the phone got", got)
			}
			s.minutes(40)
			want(t, "messages after the restore", titlesOf(s.sent()[told:]), []string{c.says})
			if held := s.scalar(s.db.Hostwatch, "SELECT coalesce(held_since, '') FROM incidents WHERE id = ?", incident); held != "" {
				t.Fatal("still held", held)
			}
		})
	}
}

func TestFR_BACKUP_11_FR_ALERT_08_S1_AMessageLeftInTheQueueIsNotSentIntoAMuteTheRestoreBroughtBack(t *testing.T) {
	s := newMuteSender(t)
	s.net.status(500)
	incident := s.fire(diskFull, "web", "disk")
	mute := s.silence(time.Hour, storeconfig.Silence{IncidentID: incident})
	held := s.scalar(s.db.Hostwatch, "SELECT held_since FROM incidents WHERE id = ?", incident)
	s.minutes(5)
	s.unmute(mute)
	s.minutes(5)
	s.config("UPDATE silences SET ended_at = NULL")
	s.config("UPDATE incidents SET held_since = ? WHERE id = ?", held, incident)
	restoredNow(s)
	s.net.status(200)
	s.minutes(9)
	s.clock.Advance(time.Minute)
	s.step()
	s.minutes(39)
	want(t, "messages during the mute", s.sent(), nil)
	s.minutes(10)
	want(t, "messages after it", titlesOf(s.sent()), []string{"Still firing: disk (mute ended)"})
}
