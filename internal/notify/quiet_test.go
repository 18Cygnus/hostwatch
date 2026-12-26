package notify_test

import (
	"strings"
	"testing"
	"time"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
)

func newQuietSender(t *testing.T) *sender {
	t.Helper()
	s := newMuteSender(t)
	s.config("UPDATE hub_settings SET quiet_enabled = 1, quiet_start = '00:00', quiet_end = '07:00', digest_time = '08:00'")
	return s
}

func (s *sender) until(clockTime time.Duration) {
	s.elapse(clockTime-s.clock.Elapsed(), 15*time.Second)
}

func TestFR_ALERT_10_1_FR_NOTIF_07_S4_WhatCanWaitIsOneDigestInTheMorningAndWakeRings(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	disk := s.fire(diskFull, "web", "web disk at 91%")
	s.minutes(30)
	s.fire(diskFull, "db", "db disk at 95%")
	s.fire(hostOffline, "api", "api stopped reporting")
	s.minutes(30)
	s.recover(disk)
	s.until(7*time.Hour + 59*time.Minute)
	want(t, "only what wakes", titlesOf(s.sent())[:1], []string{"api stopped reporting"})
	for _, title := range titlesOf(s.sent()) {
		if !strings.Contains(title, "api stopped reporting") {
			t.Fatal("held", titlesOf(s.sent()))
		}
	}
	before := len(s.sent())
	s.until(8*time.Hour + 2*time.Minute)
	got := s.sent()[before:]
	want(t, "one digest", titlesOf(got), []string{"2 alerts during quiet hours"})
	body := s.net.received()[len(s.net.received())-1].body
	for _, part := range []string{"web disk at 91%\nHost: web\nRecovered\n", "db disk at 95%\nHost: db", "/#/incidents/" + disk} {
		if !strings.Contains(body, part) {
			t.Fatalf("no %q in\n%s", part, body)
		}
	}
	want(t, "timeline", s.timeline(disk), []string{"notified: Alert included in the quiet hours digest sent to phone"})
	s.until(12 * time.Hour)
	for _, title := range titlesOf(s.sent()) {
		if title == "Recovered: web disk" {
			t.Fatal("the digest already said it recovered", titlesOf(s.sent()))
		}
	}
}

func TestFR_ALERT_10_D3_ARemindOfSomethingThatCanWaitIsSkippedInQuietHours(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	s.config("UPDATE alert_rules SET remind_every_seconds = 3600 WHERE id = ?", diskFull)
	s.config("UPDATE hub_settings SET quiet_start = '00:30'")
	s.fire(diskFull, "web", "disk")
	s.until(6 * time.Hour)
	want(t, "messages", titlesOf(s.sent()), []string{"disk"})
	s.until(7*time.Hour + 30*time.Minute)
	want(t, "reminded again after the quiet hours", titlesOf(s.sent()), []string{"disk", "Still firing: disk"})
}

func TestFR_ALERT_10_S5_OneDigestForEachChannelEachDay(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	s.channel("watch")
	s.config("UPDATE alert_rules SET remind_every_seconds = 0")
	s.fire(diskFull, "web", "one")
	s.until(8*time.Hour + 5*time.Minute)
	s.config("UPDATE hub_settings SET quiet_start = '08:00', quiet_end = '23:00', digest_time = '09:00'")
	s.fire(diskFull, "web", "two")
	s.until(23 * time.Hour)
	want(t, "messages", titlesOf(s.sent()), []string{"1 alert during quiet hours", "1 alert during quiet hours"})
	s.until(33*time.Hour + 5*time.Minute)
	want(t, "the next day", titlesOf(s.sent())[2:], []string{"1 alert during quiet hours", "1 alert during quiet hours"})
}

func TestFR_NOTIF_07_D7_AHubThatWasOffAtTheDigestTimeSendsItOnce(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	s.fire(diskFull, "web", "disk")
	s.minutes(5)
	s.clock.Advance(3 * 24 * time.Hour)
	s.restart()
	s.wire()
	s.until(3*24*time.Hour + 7*time.Hour - time.Minute)
	want(t, "messages in quiet hours", s.sent(), nil)
	s.minutes(30)
	want(t, "messages", titlesOf(s.sent()), []string{"1 alert during quiet hours"})
}

func TestFR_NOTIF_07_ADigestThatFailsIsRetriedWhole(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	s.fire(diskFull, "web", "one")
	s.fire(diskFull, "db", "two")
	s.net.status(500)
	s.until(8*time.Hour + 5*time.Minute)
	s.net.status(200)
	s.minutes(60)
	want(t, "messages", titlesOf(s.sent()), []string{"2 alerts during quiet hours"})
}

func TestFR_ALERT_10_2_QuietHoursThatCrossMidnightHoldOnBothSides(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		at   time.Duration
		held bool
	}{
		"before they start": {20*time.Hour + 59*time.Minute, false},
		"as they start":     {21 * time.Hour, true},
		"past midnight":     {24*time.Hour + time.Hour, true},
		"last minute":       {28*time.Hour + 59*time.Minute, true},
		"as they end":       {29 * time.Hour, false},
	} {
		t.Run(name, func(t *testing.T) {
			s := newMuteSender(t)
			s.config("UPDATE hub_settings SET quiet_enabled = 1, quiet_start = '21:00', quiet_end = '05:00', digest_time = '05:00'")
			s.clock.Advance(c.at)
			s.fire(diskFull, "web", "disk")
			s.minutes(1)
			if held := s.scalar(s.db.Metrics, "SELECT count(*) FROM notification_outbox WHERE hold_until IS NOT NULL") == "1"; held != c.held {
				t.Fatal(titlesOf(s.sent()), s.queue())
			}
		})
	}
}

func TestFR_ALERT_10_L4_8_QuietHoursFollowTheHubsTimeZoneAtTheNextPass(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	s.config("UPDATE hub_settings SET quiet_start = '06:00', quiet_end = '09:00', digest_time = '09:00'")
	s.config("UPDATE alert_rules SET remind_every_seconds = 0")
	s.fire(diskFull, "web", "outside")
	s.minutes(2)
	s.config("UPDATE hub_settings SET timezone = 'Asia/Jakarta'")
	s.fire(diskFull, "db", "inside")
	s.minutes(2)
	want(t, "messages", titlesOf(s.sent()), []string{"outside"})
	s.config("UPDATE hub_settings SET timezone = 'UTC'")
	s.until(9*time.Hour + 2*time.Minute)
	want(t, "messages", titlesOf(s.sent())[1:], []string{"1 alert during quiet hours"})
}

func TestFR_ALERT_10_S4_AHeldAlertThatIsRaisedToWakeLeavesAtOnce(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	s.fire(diskFull, "web", "disk")
	s.minutes(5)
	s.config("UPDATE alert_rules SET urgency = 'wake' WHERE id = ?", diskFull)
	s.minutes(2)
	want(t, "messages", titlesOf(s.sent()), []string{"disk"})
	s.until(9 * time.Hour)
	for _, title := range titlesOf(s.sent()) {
		if strings.Contains(title, "quiet hours") {
			t.Fatal(titlesOf(s.sent()))
		}
	}
}

func TestFR_ALERT_10_S3_S4_AMuteThatEndsInQuietHoursGoesIntoTheDigest(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	incident := s.fire(diskFull, "web", "disk")
	s.silence(time.Hour, storeconfig.Silence{IncidentID: incident})
	s.until(3 * time.Hour)
	want(t, "messages in quiet hours", s.sent(), nil)
	s.until(8*time.Hour + 2*time.Minute)
	want(t, "messages", titlesOf(s.sent()), []string{"1 alert during quiet hours"})
}

func TestFR_ALERT_10_S1_AnAlertMutedUntilTheDigestIsNotInIt(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	muted := s.fire(diskFull, "web", "muted")
	s.fire(diskFull, "db", "said")
	s.silence(10*time.Hour, storeconfig.Silence{IncidentID: muted})
	s.until(8*time.Hour + 2*time.Minute)
	want(t, "messages", titlesOf(s.sent()), []string{"1 alert during quiet hours"})
	if body := s.net.received()[0].body; strings.Contains(body, muted) {
		t.Fatal(body)
	}
	s.until(11 * time.Hour)
	want(t, "when the mute ends", titlesOf(s.sent())[1:], []string{"Mute ended: muted"})
}

func TestFR_ALERT_10_A3_ARecoveryOfAnAlertToldBeforeTheNightIsInTheDigest(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	s.config("UPDATE hub_settings SET quiet_start = '00:10'")
	incident := s.fire(diskFull, "web", "web disk at 91%")
	s.minutes(30)
	s.recover(incident)
	s.until(7 * time.Hour)
	want(t, "messages", titlesOf(s.sent()), []string{"web disk at 91%"})
	s.until(8*time.Hour + 2*time.Minute)
	want(t, "messages", titlesOf(s.sent())[1:], []string{"1 alert during quiet hours"})
	s.until(10 * time.Hour)
	want(t, "nothing more", titlesOf(s.sent())[2:], nil)
}

func TestFR_ALERT_10_QuietHoursThatStartAndEndAtTheSameTimeAreNone(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	s.config("UPDATE hub_settings SET quiet_start = '00:00', quiet_end = '00:00'")
	s.fire(diskFull, "web", "disk")
	s.minutes(1)
	want(t, "messages", titlesOf(s.sent()), []string{"disk"})
}

func TestFR_ALERT_10_D3_AReminderOnceADayDueInQuietHoursIsSaidWhenTheyEnd(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	s.config("UPDATE hub_settings SET quiet_enabled = 1, quiet_start = '23:00', quiet_end = '07:00', digest_time = '08:00'")
	s.config("UPDATE alert_rules SET remind_every_seconds = 86400 WHERE id = ?", diskFull)
	s.until(22*time.Hour + 59*time.Minute + 15*time.Second)
	s.fire(diskFull, "web", "disk")
	s.until(104 * time.Hour)
	want(t, "messages", s.sent(), []string{"22h59m45s phone p3 disk", "47h0m15s phone p3 Still firing: disk", "79h0m30s phone p3 Still firing: disk", "103h1m0s phone p3 Still firing: disk"})
}

func TestFR_NOTIF_07_S5_ADigestMissedByAHubThatWasOffWaitsForTheMorningAndTakesTheNightAlong(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	s.config("UPDATE alert_rules SET remind_every_seconds = 0")
	s.fire(diskFull, "web", "one")
	s.until(2 * time.Hour)
	s.clock.Advance(22*time.Hour + 20*time.Minute)
	s.restart()
	s.wire()
	s.until(25 * time.Hour)
	s.fire(diskFull, "db", "two")
	s.until(31*time.Hour - time.Minute)
	want(t, "messages in quiet hours", s.sent(), nil)
	s.until(48*time.Hour + 9*time.Hour)
	want(t, "messages", s.sent(), []string{"31h0m0s phone p3 2 alerts during quiet hours"})
}

func TestFR_NOTIF_07_AHubBackLateInTheEveningKeepsTheMissedDigestUntilTheQuietHoursEnd(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	s.config("UPDATE hub_settings SET quiet_enabled = 1, quiet_start = '23:00', quiet_end = '07:00', digest_time = '08:00'")
	s.config("UPDATE alert_rules SET remind_every_seconds = 0")
	s.until(23*time.Hour + 5*time.Minute)
	s.fire(diskFull, "web", "disk")
	s.minutes(5)
	s.clock.Advance(47*time.Hour + 30*time.Minute - s.clock.Elapsed())
	s.restart()
	s.wire()
	s.until(55*time.Hour - time.Minute)
	want(t, "messages in quiet hours", s.sent(), nil)
	s.until(57 * time.Hour)
	want(t, "messages", s.sent(), []string{"55h0m0s phone p3 1 alert during quiet hours"})
}

func TestFR_NOTIF_07_ADigestTimeInsideTheQuietHoursStillSendsThen(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	s.config("UPDATE hub_settings SET quiet_enabled = 1, quiet_start = '00:00', quiet_end = '07:00', digest_time = '06:00'")
	s.fire(diskFull, "web", "disk")
	s.until(6*time.Hour - time.Minute)
	want(t, "messages", s.sent(), nil)
	s.until(6*time.Hour + 2*time.Minute)
	want(t, "messages", s.sent(), []string{"6h0m0s phone p3 1 alert during quiet hours"})
}

func (s *sender) naming(incident string) (out []string) {
	for _, p := range s.net.received() {
		if p.status == 200 && strings.Contains(p.body, incident) {
			out = append(out, p.at.String()+" "+p.title)
		}
	}
	return out
}

func TestFR_ALERT_10_S2_AnAlertHeldThenMutedIsSaidOnceWhenTheMuteEnds(t *testing.T) {
	t.Parallel()
	for _, end := range []time.Duration{7*time.Hour + 30*time.Minute, 8 * time.Hour} {
		s := newQuietSender(t)
		s.config("UPDATE alert_rules SET remind_every_seconds = 0")
		s.until(10 * time.Minute)
		i := s.fire(diskFull, "web", "disk")
		s.until(15 * time.Minute)
		s.silence(end-s.clock.Elapsed(), storeconfig.Silence{IncidentID: i})
		s.until(9 * time.Hour)
		if got := s.naming(i); len(got) != 1 {
			t.Error(end, "named", got)
		}
	}
}

func TestFR_ALERT_10_S4_AClockThatWasAheadDoesNotKeepTheDigest(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	s.clock.jump(30 * 24 * time.Hour)
	s.fire(diskFull, "web", "disk")
	s.minutes(2)
	s.clock.jump(-30 * 24 * time.Hour)
	s.until(8*time.Hour + time.Minute)
	want(t, "messages", titlesOf(s.sent()), []string{"1 alert during quiet hours"})
}

func TestFR_ALERT_10_S4_AnAlertRaisedToWakeWhileTheDigestIsRetriedRings(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	s.fire(diskFull, "web", "disk")
	s.until(7*time.Hour + 59*time.Minute)
	s.net.status(500)
	s.until(8*time.Hour + 1*time.Minute)
	s.config("UPDATE alert_rules SET urgency = 'wake' WHERE id = ?", diskFull)
	s.net.status(200)
	s.until(8*time.Hour + 50*time.Minute)
	if got := s.sent(); len(got) == 0 || !strings.HasSuffix(got[0], " phone p5 disk") {
		t.Error(got)
	}
}

func TestFR_ALERT_10_S3_ARecoveryWhileTheDigestIsOnItsWayIsStillSaid(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	incident := s.fire(diskFull, "web", "disk")
	s.until(7*time.Hour + 59*time.Minute)
	s.net.during = func(string, string) {
		s.net.during = nil
		s.clock.jump(2 * time.Second)
		s.config("UPDATE incidents SET status = 'resolved', resolved_at = ?, resolve_reason = 'recovered', next_repeat_at = NULL WHERE id = ?",
			s.clock.Now().Unix(), incident)
		s.clock.jump(time.Second)
	}
	s.until(8*time.Hour + 15*time.Second)
	s.elapse(3*time.Minute, time.Second)
	want(t, "messages", titlesOf(s.sent()), []string{"1 alert during quiet hours", "Recovered: disk"})
}

func TestFR_ALERT_10_S4_ADigestSentWhileTheClockWasAheadDoesNotStopTheNextOnes(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	s.config("UPDATE alert_rules SET remind_every_seconds = 0")
	s.clock.jump(30 * 24 * time.Hour)
	one := s.fire(diskFull, "web", "web disk")
	s.until(9 * time.Hour)
	s.clock.jump(-30 * 24 * time.Hour)
	s.recover(one)
	s.until(25 * time.Hour)
	s.fire(diskFull, "db", "db disk")
	s.until(33 * time.Hour)
	want(t, "messages", titlesOf(s.sent()), []string{"1 alert during quiet hours", "Recovered: web disk", "1 alert during quiet hours"})
}

func TestFR_ALERT_10_S4_AWindowOverTheDigestTimeEveryNightStillLetsTheAlertBeSaid(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	s.config("UPDATE hub_settings SET quiet_enabled = 1, quiet_start = '00:00', quiet_end = '07:00', digest_time = '06:00'")
	s.config("UPDATE alert_rules SET remind_every_seconds = 0")
	s.plan(storeconfig.Window{Kind: "weekly", Weekdays: 127, StartTime: "05:30", Minutes: 60})
	s.until(time.Hour)
	s.fire(diskFull, "web", "disk")
	s.until(7*time.Hour - time.Minute)
	want(t, "messages in quiet hours", s.sent(), nil)
	s.until(7*time.Hour + 2*time.Minute)
	want(t, "messages", s.sent(), []string{"7h0m0s phone p3 1 alert during quiet hours"})
}

func TestFR_ALERT_10_FR_NOTIF_07_AMuteInAnEarlierNightDoesNotBringTheDigestForward(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	s.config("UPDATE alert_rules SET remind_every_seconds = 0")
	incident := s.fire(diskFull, "web", "disk")
	for night := range 2 {
		s.until(time.Duration(24*night)*time.Hour + 30*time.Minute)
		s.silence(30*time.Minute, storeconfig.Silence{IncidentID: incident})
	}
	s.until(33 * time.Hour)
	want(t, "messages", s.sent(), []string{"8h0m0s phone p3 1 alert during quiet hours", "32h0m0s phone p3 1 alert during quiet hours"})
}

func TestFR_ALERT_10_S2_AMuteTakenBackAtOnceBeforeTheDigestIsNotSaidAgainByIt(t *testing.T) {
	s := newQuietSender(t)
	s.config("UPDATE alert_rules SET remind_every_seconds = 0")
	incident := s.fire(diskFull, "web", "disk")
	s.until(7*time.Hour + 30*time.Minute)
	s.unmute(s.silence(time.Hour, storeconfig.Silence{IncidentID: incident}))
	s.until(9 * time.Hour)
	want(t, "messages", s.sent(), []string{"7h30m30s phone p3 Mute ended: disk"})
}

func restoredSameMachine(s *sender) (from int) {
	restoredNow(s)
	return len(s.sent())
}

func (s *sender) today(rule string) {
	s.config("UPDATE alert_rules SET urgency = 'today' WHERE id = ?", rule)
}

func TestFR_BACKUP_11_FR_ALERT_10_S5_ADigestDueInsideTheRestoreGraceLeavesOnceAfterItWithEverything(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	s.today(hostOffline)
	s.fire(diskFull, "web", "web disk at 91%")
	s.fire(hostOffline, "api", "api stopped reporting")
	s.fire(diskFull, "db", "db disk at 95%")
	s.silence(time.Hour, storeconfig.Silence{HostID: s.host("db")})
	s.until(7*time.Hour + 55*time.Minute)
	want(t, "messages in the night", s.sent(), nil)
	from := restoredSameMachine(s)
	s.until(8*time.Hour + 4*time.Minute)
	want(t, "inside the grace", s.sent()[from:], nil)
	s.until(9 * time.Hour)
	want(t, "messages", titlesOf(s.sent()[from:]), []string{"3 alerts during quiet hours"})
	body := s.net.received()[len(s.net.received())-1].body
	for _, part := range []string{"web disk at 91%", "api stopped reporting", "db disk at 95%"} {
		if !strings.Contains(body, part) {
			t.Fatalf("no %q in\n%s", part, body)
		}
	}
}

func TestFR_BACKUP_11_FR_ALERT_10_S5_ADigestBeingRetriedAtTheRestoreWaitsAndLeavesOnce(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	s.fire(diskFull, "web", "one")
	s.fire(diskFull, "db", "two")
	s.net.status(500)
	s.until(8*time.Hour + time.Minute)
	from := restoredSameMachine(s)
	s.net.status(200)
	tried := len(s.net.received())
	s.until(8*time.Hour + 10*time.Minute)
	want(t, "inside the grace", s.sent()[from:], nil)
	if got := len(s.net.received()); got != tried {
		t.Fatal("tried", got-tried, "times inside the grace")
	}
	s.until(9 * time.Hour)
	want(t, "messages", titlesOf(s.sent()[from:]), []string{"2 alerts during quiet hours"})
}

func TestFR_BACKUP_11_FR_ALERT_10_S4_OnANewMachineWhatWasHeldOvernightIsInTheNextDigest(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	incident := s.fire(diskFull, "web", "web disk at 91%")
	s.until(6 * time.Hour)
	s.metrics("DELETE FROM notification_outbox")
	from := restoredSameMachine(s)
	s.until(7*time.Hour + 59*time.Minute)
	want(t, "before the digest", s.sent()[from:], nil)
	s.until(9 * time.Hour)
	want(t, "messages", titlesOf(s.sent()[from:]), []string{"1 alert during quiet hours"})
	if body := s.net.received()[len(s.net.received())-1].body; !strings.Contains(body, "/#/incidents/"+incident) {
		t.Fatal(body)
	}
}

func TestFR_BACKUP_11_FR_ALERT_10_S4_AGraceThatEndsInQuietHoursRingsOnlyWhatWakes(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	s.config("UPDATE alert_rules SET remind_every_seconds = 0")
	s.until(time.Hour)
	s.fire(diskFull, "db", "db disk at 95%")
	s.fire(certEnds, "cert", "cert ends soon")
	s.silence(30*time.Minute, storeconfig.Silence{HostID: s.host("db")})
	s.silence(30*time.Minute, storeconfig.Silence{HostID: s.host("cert")})
	s.until(2 * time.Hour)
	s.metrics("DELETE FROM notification_outbox")
	from := restoredSameMachine(s)
	s.fire(hostOffline, "api", "api stopped reporting")
	s.until(2*time.Hour + 9*time.Minute)
	want(t, "inside the grace", s.sent()[from:], nil)
	s.until(3 * time.Hour)
	want(t, "what wakes", titlesOf(s.sent()[from:]), []string{"api stopped reporting"})
	s.until(8*time.Hour + 10*time.Minute)
	got := titlesOf(s.sent()[from:])
	if len(got) != 2 || !strings.Contains(got[1], "during quiet hours") {
		t.Fatal(got)
	}
}

func TestFR_BACKUP_11_FR_ALERT_10_S3_TheDigestAfterARestoreDropsWhatTheArchiveDoesNotHoldAndMarksWhatRecovered(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	kept := s.fire(diskFull, "web", "web disk at 91%")
	lost := s.fire(diskFull, "db", "db disk at 95%")
	s.until(6 * time.Hour)
	s.config("DELETE FROM incident_events WHERE incident_id = ?", lost)
	s.config("DELETE FROM incidents WHERE id = ?", lost)
	from := restoredSameMachine(s)
	s.recover(kept)
	s.until(8*time.Hour + 5*time.Minute)
	want(t, "messages", titlesOf(s.sent()[from:]), []string{"1 alert during quiet hours"})
	body := s.net.received()[len(s.net.received())-1].body
	if !strings.Contains(body, "web disk at 91%\nRecovered\n") || strings.Contains(body, "db disk") {
		t.Fatal(body)
	}
}

func TestFR_NOTIF_07_ADigestThatFailsIsCalledTheDigestInTheTimeline(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	disk := s.fire(diskFull, "web", "web disk at 91%")
	s.net.status(500)
	s.until(8*time.Hour + 5*time.Second)
	want(t, "timeline", s.timeline(disk), []string{"note: Quiet hours digest to phone failed: the service had an error (HTTP 500). Trying again in 10s."})
}
