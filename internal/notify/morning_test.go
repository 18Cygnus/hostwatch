package notify_test

import (
	"strings"
	"testing"
	"time"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
)

func (s *sender) watches(metric string, incidents ...string) {
	for _, id := range incidents {
		s.config("UPDATE incidents SET metric_key = ?, observed_value = 91, threshold = 90 WHERE id = ?", metric, id)
	}
}

func (s *sender) reads(host string, disk, cpu float64) {
	now := s.clock.Now().Unix()
	s.metrics("INSERT OR REPLACE INTO host_samples (host_id, ts, agent_ts, disk_used_pct, cpu_pct, mem_total_bytes, mem_available_bytes) VALUES (?, ?, ?, ?, ?, 1000, 40)",
		s.host(host), now, now, disk, cpu)
}

func (s *sender) troubleSince(incident string, at time.Time) {
	s.config("INSERT INTO incident_events (id, incident_id, ts, type, text, meta_json) VALUES (?, ?, ?, 'opened', 'Opened', json_object('since', ?))",
		"iev_"+strings.TrimPrefix(incident, "inc_"), incident, s.clock.Now().Unix(), at.Unix())
}

func (s *sender) last(t *testing.T) pushed {
	t.Helper()
	got := s.net.received()
	return got[len(got)-1]
}

func TestFR_ALERT_10_1_FR_NOTIF_07_TheDigestSaysFirstWhatIsStillWrongAndSinceWhen(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	web := s.fire(diskFull, "web", "web disk at 91%")
	db := s.fire(diskFull, "db", "db disk at 91%")
	s.watches("disk", web, db)
	api := s.fire(certEnds, "", "api certificate expired 1 Jan")
	s.minutes(30)
	s.recover(web)
	s.until(7*time.Hour + 59*time.Minute)
	s.reads("db", 97.04, 1)
	s.until(8*time.Hour + 2*time.Minute)
	got := s.last(t)
	link := "https://hub.example/#/incidents"
	want(t, "title", []string{got.title}, []string{"2 still need attention, 1 recovered"})
	want(t, "body", []string{got.body}, []string{"Since 1 Jan 00:00 UTC: db disk at 97%\n" + link + "/" + db +
		"\n\nSince 1 Jan 00:00 UTC: api certificate expired 1 Jan\n" + link + "/" + api +
		"\n\nRecovered 1 Jan 00:30 UTC: web disk\nRecovered, the alert was open for 30m\n" + link + "/" + web +
		"\n\n" + link})
}

func TestFR_NOTIF_07_TheDigestTitleClaimsNothingAboutAlertsItDoesNotHold(t *testing.T) {
	t.Parallel()
	for title, ends := range map[string][]string{
		"All 2 overnight alerts recovered":  {"recovered", "recovered"},
		"Closed: 2 alerts":                  {"manual", "manual"},
		"The overnight alert recovered":     {"recovered"},
		"Closed: 1 alert":                   {"manual"},
		"1 still needs attention, 1 closed": {"", "manual"},
		"1 recovered, 1 closed":             {"recovered", "manual"},
	} {
		s := newQuietSender(t)
		var fired []string
		for i := range ends {
			fired = append(fired, s.fire(diskFull, []string{"web", "db"}[i], "disk"))
		}
		s.minutes(10)
		for i, reason := range ends {
			if reason != "" {
				s.config("UPDATE incidents SET status = 'resolved', resolved_at = ?, resolve_reason = ? WHERE id = ?",
					s.clock.Now().Unix(), reason, fired[i])
			}
		}
		s.until(8*time.Hour + 2*time.Minute)
		want(t, "title", []string{s.last(t).title}, []string{title})
	}
}

func TestFR_NOTIF_07_TheDigestTitlesAnIncidentAsItIsWhenItIsSent(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	incident := s.fire(certEnds, "", "shop certificate expires 1 Jan")
	s.minutes(10)
	s.config("UPDATE incidents SET title = 'shop certificate expired 1 Jan' WHERE id = ?", incident)
	s.until(8*time.Hour + 2*time.Minute)
	if body := s.last(t).body; !strings.HasPrefix(body, "Since 1 Jan 00:00 UTC: shop certificate expired 1 Jan\n") {
		t.Fatal(body)
	}
}

func TestFR_NOTIF_07_TheDigestCountsASilentServerFromWhenItWasLastHeardAndNamesItsHost(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	s.config("UPDATE alert_rules SET urgency = 'today' WHERE id = ?", hostOffline)
	s.config("UPDATE hub_settings SET timezone = 'Asia/Jakarta', quiet_start = '00:00', quiet_end = '12:00', digest_time = '12:00'")
	incident := s.fire(hostOffline, "web", "nothing from the server")
	s.troubleSince(incident, s.clock.Now().Add(-3*time.Minute))
	s.until(6 * time.Hour)
	if body := s.last(t).body; !strings.HasPrefix(body, "Since 1 Jan 06:57 WIB: nothing from the server on web\n") {
		t.Fatal(body)
	}
}

func TestFR_ALERT_08_TheMessageAtTheEndOfACoverSaysTheTroubleIsStillThereAndWhatEnded(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		cover       func(*sender) func()
		title, line string
	}{
		"mute": {func(s *sender) func() {
			id := s.silence(time.Hour, storeconfig.Silence{RuleID: hostOffline})
			return func() { s.unmute(id) }
		}, "Still firing: web stopped reporting (mute ended)", "while muted."},
		"maintenance": {func(s *sender) func() {
			now := s.clock.Now()
			id := s.plan(storeconfig.Window{Kind: "once", StartsAt: now.Unix(), EndsAt: now.Add(time.Hour).Unix()})
			return func() { s.config("DELETE FROM maintenance_windows WHERE id = ?", id) }
		}, "Still firing: web stopped reporting (maintenance ended)", "during maintenance."},
	} {
		t.Run(name, func(t *testing.T) {
			s := newMuteSender(t)
			s.fire(hostOffline, "web", "web stopped reporting")
			s.minutes(1)
			end := c.cover(s)
			s.minutes(2)
			end()
			s.minutes(10)
			want(t, "title", []string{s.last(t).title}, []string{c.title})
			recovered := s.fire(hostOffline, "db", "db stopped reporting")
			s.minutes(6)
			end = c.cover(s)
			s.minutes(2)
			s.recover(recovered)
			s.minutes(1)
			end()
			s.minutes(6)
			if body := s.last(t).body; !strings.Contains(body, c.line) {
				t.Fatalf("no %q in\n%s", c.line, body)
			}
		})
	}
}

func TestFR_ALERT_06_AReminderShowsTheValueNowOrNoneAtAll(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		metric      string
		sample      bool
		title, line string
	}{
		"disk now":    {"disk", true, "Still firing: web disk at 97.5%", "Value: 97.5% (threshold 90%)"},
		"cpu now":     {"cpu", true, "Still firing: web CPU at 93%", "Value: 93% (threshold 90%)"},
		"disk silent": {"disk", false, "Still firing: web disk", ""},
		"cpu silent":  {"cpu", false, "Still firing: web CPU", ""},
		"memory now":  {"mem_available", true, "Still firing: web has 4% memory available", "Value: 4% (threshold 90%)"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSender(t)
			s.channel("phone")
			s.config("UPDATE alert_rules SET remind_every_seconds = 3600 WHERE id = ?", diskFull)
			s.reads("web", 97.5, 93)
			if !c.sample {
				s.metrics("UPDATE host_samples SET ts = ts - 3600, agent_ts = agent_ts - 3600")
			}
			incident := s.fire(diskFull, "web", "web disk at 91%")
			s.watches(c.metric, incident)
			for range 6 {
				s.elapse(10*time.Minute, 15*time.Second)
				if c.sample {
					s.reads("web", 97.5, 93)
				}
			}
			s.elapse(time.Minute, 15*time.Second)
			got := s.last(t)
			want(t, "title", []string{got.title}, []string{c.title})
			if strings.Contains(got.body, "91%") || (c.line == "") == strings.Contains(got.body, "Value") || !strings.Contains(got.body, c.line) {
				t.Fatal(got.body)
			}
		})
	}
}

func TestFR_NOTIF_05_ARecoveryCountsFromWhenTheTroubleStartedOrSaysItCountsTheAlert(t *testing.T) {
	t.Parallel()
	for line, known := range map[string]bool{"Recovered after 13m": true, "Recovered, the alert was open for 10m": false} {
		s := newSender(t)
		s.channel("phone")
		incident := s.fire(hostOffline, "web", "web stopped reporting")
		if known {
			s.troubleSince(incident, s.clock.Now().Add(-3*time.Minute))
		}
		s.elapse(10*time.Minute, time.Second)
		s.recover(incident)
		s.elapse(time.Minute, time.Second)
		if body := s.last(t).body; !strings.HasSuffix(body, "\n\n"+line) {
			t.Fatal(body)
		}
	}
}

func TestFR_ALERT_10_D7_ADigestThatWasBeingRetriedWaitsForTheEndOfTheQuietHoursAfterALongOutage(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	s.fire(diskFull, "web", "one")
	s.net.status(500)
	s.until(8*time.Hour + time.Minute)
	s.clock.Advance(20 * time.Hour)
	s.restart()
	s.wire()
	s.net.status(200)
	s.until(28*time.Hour + 30*time.Minute)
	s.fire(diskFull, "api", "three")
	s.until(31*time.Hour - time.Minute)
	want(t, "messages in quiet hours", s.sent(), nil)
	s.until(33 * time.Hour)
	want(t, "one digest", titlesOf(s.sent()), []string{"2 still need attention"})
}

func TestFR_ALERT_14_ADroppedNoteIsNotNewsThatReachedAnyone(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	s.config("UPDATE alert_rules SET remind_every_seconds = 0")
	s.net.status(500)
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.silence(time.Hour, storeconfig.Silence{IncidentID: incident})
	s.minutes(5)
	s.config("UPDATE incidents SET held_since = NULL WHERE id = ?", incident)
	s.config("DELETE FROM silences")
	s.metrics("DELETE FROM notification_outbox")
	s.net.status(200)
	s.minutes(2)
	want(t, "messages", titlesOf(s.sent()), []string{"web stopped reporting"})
}

func TestFR_ALERT_10_L4_8_AHeldAlertDoesNotWaitADayMoreBecauseTheHubsZoneChanged(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	s.clock.Advance(2 * time.Hour)
	s.fire(diskFull, "web", "disk")
	s.minutes(1)
	s.config("UPDATE hub_settings SET timezone = 'Asia/Jakarta'")
	s.until(8*time.Hour + 5*time.Minute)
	want(t, "messages", titlesOf(s.sent()), []string{"1 still needs attention"})
}

func TestFR_ALERT_09_AGroupSaysMaintenanceOnlyWhenEveryAlertInItWaitedForOne(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	one := s.fire(hostOffline, "web", "web stopped reporting")
	s.minutes(6)
	s.silence(time.Hour, storeconfig.Silence{IncidentID: one})
	s.plan(storeconfig.Window{Kind: "once", StartsAt: s.clock.Now().Unix(), EndsAt: s.clock.Now().Add(time.Hour).Unix()})
	s.fire(diskFull, "web", "web disk full")
	s.minutes(70)
	got := s.last(t).title
	if !strings.HasSuffix(got, " ended)") || !strings.Contains(got, "2 alerts on web") || strings.Contains(got, "maintenance") {
		t.Fatal(titlesOf(s.sent()))
	}
}

func TestFR_ALERT_09_AMuteThatEndedInsideAWindowIsNotWhatEnded(t *testing.T) {
	t.Parallel()
	for recovers, line := range map[bool]string{false: "Still firing: web stopped reporting (maintenance ended)", true: "during maintenance."} {
		s := newMuteSender(t)
		incident := s.fire(hostOffline, "web", "web stopped reporting")
		s.minutes(6)
		s.silence(20*time.Minute, storeconfig.Silence{RuleID: hostOffline})
		s.plan(storeconfig.Window{Kind: "once", StartsAt: s.clock.Now().Unix(), EndsAt: s.clock.Now().Add(3 * time.Hour).Unix()})
		s.minutes(60)
		if recovers {
			s.recover(incident)
		}
		s.minutes(130)
		if got := s.last(t); !strings.Contains(got.title+got.body, line) {
			t.Error(got.title, got.body)
		}
	}
}

func TestFR_ALERT_09_AReminderBesideAnAlertWhoseWindowEndedSaysMaintenanceEnded(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	s.config("UPDATE alert_rules SET remind_every_seconds = 3600")
	now := s.clock.Now()
	s.plan(storeconfig.Window{Kind: "once", StartsAt: now.Unix(), EndsAt: now.Add(61 * time.Minute).Unix(), Affects: `{"rules":["` + hostOffline + `"],"hosts":"*"}`})
	s.fire(hostOffline, "web", "web stopped reporting")
	s.minutes(1)
	s.fire(diskFull, "web", "web disk full")
	s.minutes(70)
	want(t, "messages", titlesOf(s.sent()), []string{"web disk full", "Still firing: 2 alerts on web: web stopped reporting (maintenance ended)"})
}

func TestFR_NOTIF_07_TheDigestNamesTheHostOfAnAlertThatOnlyLooksLikeIt(t *testing.T) {
	t.Parallel()
	for title, line := range map[string]string{"web-10 is failing": "web-10 is failing on web-1\n", "nginx on web-1 is failing": "nginx on web-1 is failing\n"} {
		s := newQuietSender(t)
		s.fire(diskFull, "web-1", title)
		s.until(8*time.Hour + 2*time.Minute)
		if body := s.last(t).body; !strings.HasPrefix(body, "Since 1 Jan 00:00 UTC: "+line) {
			t.Error(body)
		}
	}
}

func TestFR_ALERT_09_AWindowIsNotSaidToHaveEndedForAnAlertThatIsNewOrWasMuted(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		join  func(*sender)
		title string
	}{
		"muted": {func(s *sender) {
			s.silence(time.Hour, storeconfig.Silence{IncidentID: s.fire(diskFull, "web", "web disk full")})
			s.minutes(61)
		}, "Still firing: 2 alerts on web: web stopped reporting (mute ended)"},
		"new": {func(s *sender) {
			s.minutes(60)
			s.fire(diskFull, "web", "web disk full")
			s.minutes(1)
		}, "2 alerts on web: web stopped reporting"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newMuteSender(t)
			now := s.clock.Now()
			s.plan(storeconfig.Window{Kind: "once", StartsAt: now.Unix(), EndsAt: now.Add(time.Hour).Unix(), Affects: `{"rules":["` + hostOffline + `"],"hosts":"*"}`})
			s.fire(hostOffline, "web", "web stopped reporting")
			c.join(s)
			want(t, "messages", titlesOf(s.sent()), []string{c.title})
		})
	}
}

func TestFR_NOTIF_07_TheDigestLeavesOutTheValueAndTheCountOfWhenTheAlertWasQueued(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	disk := s.fire(diskFull, "web", "web disk at 91%")
	s.watches("disk", disk)
	check := s.fire(checkFails, "", "shop is failing")
	s.config("UPDATE incidents SET lede = 'shop.example: no answer in time, 2 checks in a row.' WHERE id = ?", check)
	s.config("UPDATE alert_rules SET urgency = 'today' WHERE id = ?", checkFails)
	s.metrics("DELETE FROM notification_outbox")
	s.config("DELETE FROM incident_events")
	s.config("UPDATE incidents SET next_repeat_at = NULL")
	s.minutes(1)
	want(t, "queued", s.rows(s.db.Metrics, "SELECT payload_json ->> '$.alerts[0].value' IS NOT NULL OR instr(payload_json, 'in a row') > 0 FROM notification_outbox"), []string{"1", "1"})
	s.until(8*time.Hour + 2*time.Minute)
	body := s.last(t).body
	if strings.Contains(body, "Value") || strings.Contains(body, "in a row") || !strings.Contains(body, "shop.example: no answer in time.\n") {
		t.Fatal(body)
	}
}

func TestFR_ALERT_08_AMuteTakenBackAfterTheClockWentBackIsStillAMute(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	s.fire(hostOffline, "web", "web stopped reporting")
	s.minutes(6)
	id := s.silence(4*time.Hour, storeconfig.Silence{RuleID: hostOffline})
	s.minutes(1)
	s.clock.jump(-time.Hour)
	s.unmute(id)
	s.minutes(6)
	want(t, "messages", titlesOf(s.sent()), []string{"web stopped reporting", "Still firing: web stopped reporting (mute ended)"})
}

func TestFR_ALERT_14_AMessageThatGaveUpIsNotSentAgainAsNew(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	s.config("UPDATE alert_rules SET remind_every_seconds = 0")
	s.net.status(404)
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.minutes(2)
	if got := s.timeline(incident); len(got) != 1 || !strings.HasPrefix(got[0], "notification_failed: ") {
		t.Fatal(got)
	}
	s.metrics("DELETE FROM notification_outbox")
	s.net.status(200)
	s.minutes(2)
	want(t, "messages", titlesOf(s.sent()), nil)
}

func TestFR_ALERT_10_AReopenedAlertIsInTheDigestSinceItWasReopened(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	s.config("UPDATE alert_rules SET urgency = 'today' WHERE id = ?", hostOffline)
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.troubleSince(incident, s.clock.Now().Add(-3*time.Minute))
	s.minutes(20)
	s.recover(incident)
	s.minutes(20)
	s.reopenIncident(incident)
	s.until(8*time.Hour + 2*time.Minute)
	if body := s.last(t).body; !strings.HasPrefix(body, "Since 1 Jan 00:40 UTC: web stopped reporting\n") {
		t.Fatal(body)
	}
}

func TestFR_NOTIF_07_ADigestOfRecoveriesSpeaksOnlyOfItsOwnAlertsWhileAnOlderOneIsStillOpen(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	s.config("UPDATE alert_rules SET remind_every_seconds = 0")
	s.fire(hostOffline, "db", "db stopped reporting")
	var held []string
	for _, host := range []string{"web", "api", "mail"} {
		held = append(held, s.fire(diskFull, host, host+" disk at 91%"))
	}
	s.minutes(30)
	for _, incident := range held {
		s.recover(incident)
	}
	s.until(8*time.Hour + 2*time.Minute)
	want(t, "messages", titlesOf(s.sent()), []string{"db stopped reporting", "All 3 overnight alerts recovered"})
	if title := s.last(t).title; len(title) >= 40 {
		t.Fatal(title, len(title))
	}
}
