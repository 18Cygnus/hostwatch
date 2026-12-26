package notify_test

import (
	"strings"
	"testing"
	"time"
)

func TestFR_NOTIF_05_EveryMessageOfACertificateCarriesTheTitleTheIncidentShows(t *testing.T) {
	s := newMutedWorld(t)
	s.config("UPDATE alert_rules SET enabled = id = ?, remind_every_seconds = 3600", certEnds)
	s.config("UPDATE checks SET type = 'http', target = 'https://example.test' WHERE id = ?", s.checks[1].id)
	s.elapse(time.Minute)
	present := func(days int) string {
		ends := s.clock.Now().Add(time.Duration(days)*24*time.Hour + time.Hour)
		s.metrics("UPDATE check_state SET tls_days_left = ?, tls_not_after = ? WHERE check_id = ?", days, ends.Unix(), s.checks[1].id)
		return "c1 certificate expires " + ends.UTC().Format("2 Jan")
	}
	latest := func() pushed {
		t.Helper()
		got := s.net.received()
		if len(got) == 0 {
			t.Fatal("no message")
		}
		return got[len(got)-1]
	}
	shown := func() string { return s.scalar(s.db.Hostwatch, "SELECT title FROM incidents") }

	first := present(9)
	s.elapse(10 * time.Minute)
	if got := latest(); got.title != first || shown() != first || !strings.Contains(got.body, "Value: 9 days left (threshold 14 days)") {
		t.Fatalf("incident %q, first message %q\n%s", shown(), got.title, got.body)
	}
	s.elapse(time.Hour)
	if got := latest(); got.title != "Still firing: "+first || strings.Contains(got.body, "Value") || strings.Contains(got.body, "threshold") {
		t.Fatalf("reminder %q\n%s", got.title, got.body)
	}
	second := present(5)
	s.elapse(70 * time.Minute)
	if got := latest(); first == second || got.title != "Still firing: "+second || shown() != second {
		t.Fatalf("after the certificate was replaced: incident %q, reminder %q", shown(), got.title)
	}
	for _, m := range s.net.received() {
		if !strings.Contains(m.title, "c1 certificate expires ") {
			t.Errorf("%q", m.title)
		}
	}
}

func TestFR_NOTIF_05_TheMessageAtTheEndOfAMuteDoesNotCountTheDaysFromWhenItOpened(t *testing.T) {
	for metric, said := range map[string]bool{"tls_days_left": false, "disk": false} {
		s := newSender(t)
		s.channel("phone")
		incident := s.fire(certEnds, "", "shop certificate expires 5 Jan")
		s.config("UPDATE incidents SET metric_key = ?, observed_value = 9, threshold = 14 WHERE id = ?", metric, incident)
		s.elapse(time.Minute, time.Second)
		s.muted.only = incident
		s.elapse(time.Minute, time.Second)
		s.muted.only = ""
		s.elapse(time.Minute, time.Second)
		got := s.net.received()
		if last := got[len(got)-1]; !strings.HasPrefix(last.title, "Still firing, maintenance ended: ") || strings.Contains(last.body, "Value") != said {
			t.Fatalf("%q\n%s", last.title, last.body)
		}
	}
}

func TestFR_NOTIF_07_TheMorningDigestNamesACertificateByItsDate(t *testing.T) {
	s := newMutedWorld(t)
	s.config("UPDATE alert_rules SET enabled = id = ?", certEnds)
	s.config("UPDATE checks SET type = 'http', target = 'https://example.test' WHERE id = ?", s.checks[1].id)
	s.config("UPDATE hub_settings SET quiet_enabled = 1, quiet_start = '00:00', quiet_end = '07:00', digest_time = '08:00'")
	s.elapse(time.Minute)
	ends := s.clock.Now().Add(9*24*time.Hour + time.Hour)
	s.metrics("UPDATE check_state SET tls_days_left = 9, tls_not_after = ? WHERE check_id = ?", ends.Unix(), s.checks[1].id)
	s.elapse(9 * time.Hour)
	title := "c1 certificate expires " + ends.UTC().Format("2 Jan")
	got := s.net.received()
	if len(got) != 1 || got[0].title != "1 still needs attention" || !strings.Contains(got[0].body, title+"\n") {
		t.Fatalf("%+v", got)
	}
	incident := s.scalar(s.db.Hostwatch, "SELECT id FROM incidents WHERE title = ?", title)
	want(t, "timeline", s.timeline(incident)[1:], []string{"notified: Alert included in the quiet hours digest sent to " + s.scalar(s.db.Hostwatch, "SELECT name FROM notification_channels")})
}
