package notify_test

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const (
	alone    = "The hub had no internet from 14:02 to 14:31 (29m). Servers and checks outside your network were not judged in that time."
	outTitle = "The hub had no internet"
)

func (s *sender) wentOut(from, to time.Duration, times int, lasted time.Duration) {
	s.t.Helper()
	day := s.clock.Now().UTC().Truncate(24 * time.Hour)
	o := storemetrics.Outage{Since: day.Add(from).Unix(), Back: day.Add(to).Unix(), Times: times, Seconds: int64(lasted / time.Second)}
	if err := s.db.Metrics.Writer.Do(s.ctx, func(tx *sqlitex.Tx) error {
		before, err := storemetrics.ReadOutage(s.ctx, tx, storemetrics.LineOutage)
		o.Told = before.Told
		return errors.Join(err, storemetrics.SaveOutage(s.ctx, tx, storemetrics.LineOutage, o, o.Back))
	}); err != nil {
		s.t.Fatal(err)
	}
}

func (s *sender) bodies() (out []string) {
	for _, p := range s.net.received() {
		if p.status == 200 {
			out = append(out, p.body)
		}
	}
	return out
}

func (s *sender) open() string {
	return s.scalar(s.db.Metrics, "SELECT count(*) FROM metrics_meta WHERE key = 'hub.outage' AND value ->> 'times' > 0")
}

func TestFR_NOTIF_04_ARY110_OneMessageOnceTheInternetHasStayedForTwoMinutes(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	s.channel("watch")
	s.config("DELETE FROM alert_rule_channels WHERE channel_id = (SELECT id FROM notification_channels WHERE name = 'watch') AND rule_id IN (SELECT id FROM alert_rules WHERE urgency <> 'log')")
	s.until(14*time.Hour + 31*time.Minute)
	s.wentOut(14*time.Hour+2*time.Minute, 14*time.Hour+31*time.Minute, 1, 29*time.Minute)
	s.until(14*time.Hour + 32*time.Minute + 45*time.Second)
	want(t, "before the internet settled", titlesOf(s.sent()), nil)
	s.until(14*time.Hour + 34*time.Minute)
	got := s.net.received()
	if len(got) != 1 || got[0].to != "phone" || got[0].priority != "3" || got[0].title != outTitle {
		t.Fatalf("got %+v", got)
	}
	if !strings.HasPrefix(got[0].body, alone+"\n\n") || !strings.HasSuffix(got[0].body, "https://hub.example/#/overview") {
		t.Fatalf("body %q", got[0].body)
	}
	s.minutes(120)
	if len(s.sent()) != 1 || s.open() != "0" {
		t.Errorf("sent %q, record %s", s.sent(), s.open())
	}
}

func TestFR_NOTIF_04_ARY110_NothingIsSaidOrForgottenWhileTheHubIsStillCutOff(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	s.until(time.Hour)
	o := storemetrics.Outage{Since: s.clock.Now().Unix(), Cut: s.clock.Now().Unix(), Times: 2, Seconds: 600, Back: 0}
	if err := s.db.Metrics.Writer.Do(s.ctx, func(tx *sqlitex.Tx) error {
		return storemetrics.SaveOutage(s.ctx, tx, storemetrics.LineOutage, o, o.Cut)
	}); err != nil {
		t.Fatal(err)
	}
	s.minutes(60)
	want(t, "messages", titlesOf(s.sent()), nil)
	if s.open() != "1" {
		t.Error("the outage that goes on was forgotten")
	}
}

func TestFR_NOTIF_04_ARY110_AShortDropIsForgotten(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	s.until(time.Hour)
	s.wentOut(time.Hour-3*time.Minute, time.Hour, 2, 2*time.Minute+59*time.Second)
	s.until(time.Hour + 9*time.Minute)
	if s.open() != "1" {
		t.Fatal("forgotten while it can still grow")
	}
	s.until(time.Hour + 11*time.Minute)
	want(t, "messages", titlesOf(s.sent()), nil)
	if s.open() != "0" {
		t.Error("kept")
	}
	s.wentOut(2*time.Hour-3*time.Minute, 2*time.Hour, 1, 3*time.Minute)
	s.until(2*time.Hour + 3*time.Minute)
	want(t, "three minutes is told", titlesOf(s.sent()), []string{outTitle})
}

func TestFR_NOTIF_04_ARY110_AtMostOneMessageInHalfAnHourAndItCountsTheTimes(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	s.until(time.Hour)
	s.wentOut(50*time.Minute, time.Hour, 1, 10*time.Minute)
	s.until(time.Hour + 3*time.Minute)
	s.wentOut(time.Hour+4*time.Minute, time.Hour+9*time.Minute, 3, 4*time.Minute)
	s.until(time.Hour + 31*time.Minute)
	want(t, "the second waits", titlesOf(s.sent()), []string{outTitle})
	s.until(time.Hour + 33*time.Minute)
	want(t, "and then goes", titlesOf(s.sent()), []string{outTitle, outTitle})
	const said = "The hub had no internet 3 times between 01:04 and 01:09, 4m in all. Servers and checks outside your network were not judged in those times."
	if got := s.bodies()[1]; !strings.HasPrefix(got, said) {
		t.Errorf("body %q", got)
	}
}

func TestFR_NOTIF_04_ARY110_AClockThatStepsBackDoesNotHoldTheMessage(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	s.until(3 * time.Hour)
	s.wentOut(8*time.Hour, 9*time.Hour, 1, time.Hour)
	s.until(3*time.Hour + time.Minute)
	want(t, "messages", titlesOf(s.sent()), []string{outTitle})
}

func TestFR_NOTIF_07_ARY110_InQuietHoursItWaitsForTheMorning(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	s.until(2 * time.Hour)
	s.wentOut(time.Hour, 2*time.Hour, 1, time.Hour)
	s.until(7*time.Hour + 59*time.Minute)
	want(t, "nothing in the night", titlesOf(s.sent()), nil)
	s.until(8*time.Hour + 2*time.Minute)
	want(t, "alone in the morning", titlesOf(s.sent()), []string{outTitle})
	if got := s.bodies()[0]; !strings.HasPrefix(got, "The hub had no internet from 01:00 to 02:00 (1h).") || !strings.HasSuffix(got, "https://hub.example/#/overview") {
		t.Errorf("body %q", got)
	}
}

func TestFR_NOTIF_07_ARY110_ItJoinsTheMorningDigestOfWhatCouldWait(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	s.until(2 * time.Hour)
	s.wentOut(time.Hour, 2*time.Hour, 1, time.Hour)
	s.minutes(10)
	disk := s.fire(diskFull, "db", "db disk at 95%")
	s.until(8*time.Hour + 2*time.Minute)
	want(t, "one digest", titlesOf(s.sent()), []string{"1 still needs attention"})
	body := s.bodies()[0]
	for _, part := range []string{"The hub had no internet from 01:00 to 02:00", "db disk at 95%", "/#/incidents/" + disk, "https://hub.example/#/incidents"} {
		if !strings.Contains(body, part) {
			t.Errorf("no %q in\n%s", part, body)
		}
	}
}

func TestFR_NOTIF_04_ARY110_ItIsNeverMergedWithAlertsAndSurvivesARestart(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	s.until(time.Hour)
	s.net.status(500)
	s.wentOut(50*time.Minute, 55*time.Minute, 1, 5*time.Minute)
	s.dispatch()
	s.fire(hostOffline, "api", "api stopped reporting")
	s.minutes(1)
	s.restart()
	s.wire()
	s.net.status(200)
	s.minutes(60)
	var titles []string
	for _, p := range s.net.received() {
		if p.status == 200 {
			titles = append(titles, p.title)
		}
	}
	want(t, "both, apart", titles, []string{"api stopped reporting", outTitle})
}

func TestFR_NOTIF_04_ARY110_ADisabledChannelGetsNothing(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	s.config("UPDATE notification_channels SET enabled = 0")
	s.until(time.Hour)
	s.wentOut(50*time.Minute, 55*time.Minute, 1, 5*time.Minute)
	s.until(time.Hour + time.Minute)
	if got := s.scalar(s.db.Metrics, "SELECT count(*) FROM notification_outbox"); got != "0" || s.open() != "0" {
		t.Errorf("%s rows, record %s", got, s.open())
	}
}

func (s *sender) waiting(t *testing.T) *sender {
	t.Helper()
	s.net.status(500)
	s.fire(hostOffline, "api", "api stopped reporting")
	s.minutes(5)
	s.net.status(200)
	if len(s.sent()) != 0 || s.scalar(s.db.Metrics, "SELECT count(*) FROM notification_outbox WHERE state = 'pending' AND next_attempt_at > "+strconv.FormatInt(s.clock.Now().Unix()+60, 10)) != "1" {
		t.Fatalf("not waiting: %q", s.sent())
	}
	return s
}

func (s *sender) reach(held bool, again time.Duration) {
	s.out.Reach = func(to string) (bool, time.Duration) {
		if to != "https://ntfy.example" {
			return false, 0
		}
		return held, again
	}
}

func TestFR_NOTIF_04_ARY110_V2_WhatWaitsGoesAsSoonAsTheServiceAnswersAgain(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t).waiting(t)
	s.step()
	if len(s.sent()) != 0 {
		t.Fatalf("sent %q", s.sent())
	}
	s.reach(false, s.clock.Elapsed())
	s.step()
	if len(s.sent()) != 1 {
		t.Errorf("sent %q", s.sent())
	}
}

func TestFR_NOTIF_04_ARY110_AMessageWaitsForTheInternetWithoutUsingUpRetries(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	s.reach(true, 0)
	s.fire(hostOffline, "api", "api stopped reporting")
	s.fire(hostOffline, "db", "db stopped reporting")
	s.minutes(180)
	if got := s.scalar(s.db.Metrics, "SELECT group_concat(attempts || ' ' || state) FROM notification_outbox"); got != "0 pending,0 pending" || len(s.sent()) > 0 {
		t.Errorf("after three hours: %s, sent %q", got, s.sent())
	}
	s.reach(false, s.clock.Elapsed())
	s.step()
	s.step()
	if len(s.sent()) != 2 {
		t.Errorf("the internet is back, and the hub sent %q", s.sent())
	}
	s.minutes(60)
	if len(s.sent()) != 2 {
		t.Errorf("sent twice: %q", s.sent())
	}
}

func TestFR_NOTIF_04_ARY110_V2_AServiceThatComesAndGoesUsesUpNoRetry(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	s.net.status(500)
	s.fire(hostOffline, "api", "api stopped reporting")
	s.minutes(5)
	attempts := func() string {
		return s.scalar(s.db.Metrics, "SELECT attempts || ' ' || state FROM notification_outbox")
	}
	before := attempts()
	for range 10 {
		s.reach(false, s.clock.Elapsed())
		s.step()
		s.clock.Advance(5 * time.Second)
		s.step()
	}
	if got := attempts(); got != before {
		t.Errorf("after ten returns %q, before %q", got, before)
	}
	s.net.status(200)
	s.reach(false, s.clock.Elapsed())
	s.step()
	if len(s.sent()) != 1 {
		t.Errorf("sent %q", s.sent())
	}
}
