package notify_test

import (
	"strings"
	"testing"
	"time"
)

func TestFR_NOTIF_05_TheMessageAtTheEndOfAMuteDoesNotCountTheDaysFromWhenItOpened(t *testing.T) {
	s := newSender(t)
	s.channel("phone")
	incident := s.fire(certEnds, "", "shop certificate expires 5 Jan")
	s.config("UPDATE incidents SET metric_key = 'tls_days_left', observed_value = 9, threshold = 14 WHERE id = ?", incident)
	s.elapse(time.Minute, time.Second)
	s.muted.only = incident
	s.elapse(time.Minute, time.Second)
	s.muted.only = ""
	s.elapse(time.Minute, time.Second)
	got := s.net.received()
	if last := got[len(got)-1]; !strings.HasPrefix(last.title, "Mute ended: ") || strings.Contains(last.body, "Value") {
		t.Fatalf("%q\n%s", last.title, last.body)
	}
}
