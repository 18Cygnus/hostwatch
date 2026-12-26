package notify_test

import (
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/notify"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const goneSaid = "/data has not been reported for 24 hours, so this alert is closed. If it comes back full, you get a new one."

func (s *sender) fireDisk() string {
	s.t.Helper()
	id := s.fire(diskFull, "web", "web disk /data at 96%")
	s.config("UPDATE incidents SET metric_key = 'disk', dedup_key = dedup_key || '|mount:/data', lede = '/data on web is above 90% used.' WHERE id = ?", id)
	return id
}

func (s *sender) letGo(incident string) {
	s.t.Helper()
	if err := s.db.Hostwatch.Writer.Do(s.ctx, func(tx *sqlitex.Tx) error {
		_, err := storeconfig.CloseGoneDisk(s.ctx, tx, incident, goneSaid, s.clock.Now())
		return err
	}); err != nil {
		s.t.Fatal(err)
	}
	s.d.Dispatch(s.ctx)
}

func (s *sender) closedOnce(t *testing.T, title string) {
	t.Helper()
	s.minutes(90)
	got := s.net.received()
	last := got[len(got)-1]
	if last.title != title || !strings.Contains(last.body, goneSaid) || strings.Contains(last.body, "Recovered") {
		t.Errorf("%q\n%s", last.title, last.body)
	}
	said := 0
	for _, p := range got {
		said += strings.Count(p.body, goneSaid)
	}
	if said != 1 {
		t.Error("said", said, "times", titlesOf(s.sent()))
	}
}

func TestFR_ALERT_06_L10_6_AnAlertClosedForAGoneDiskIsSaidOnceAndNotAsARecovery(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	disk := s.fireDisk()
	s.minutes(5)
	s.letGo(disk)
	s.closedOnce(t, "Closed: web disk /data")
	if n := len(s.net.received()); n != 2 {
		t.Error(n, titlesOf(s.sent()))
	}
}

func TestFR_ALERT_08_L10_6_AMutedAlertOfAGoneDiskIsSaidAsClosedWhenTheMuteEnds(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	disk := s.fireDisk()
	s.minutes(5)
	s.silence(30*time.Minute, storeconfig.Silence{RuleID: diskFull})
	s.letGo(disk)
	s.minutes(5)
	if n := len(s.net.received()); n != 1 {
		t.Fatal("sent under the mute", titlesOf(s.sent()))
	}
	s.closedOnce(t, "Closed: web disk /data")
}

func TestFR_NOTIF_07_L10_6_TheMorningDigestDoesNotCallAGoneDiskRecovered(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	disk := s.fireDisk()
	s.minutes(30)
	s.letGo(disk)
	s.until(9 * time.Hour)
	s.closedOnce(t, "Closed: 1 alert")
}

func TestFR_ALERT_06_L10_6_NothingIsSaidAboutAGoneDiskToAChannelThatWasNeverTold(t *testing.T) {
	t.Parallel()
	for name, prepare := range map[string]string{
		"recovery messages are off": "UPDATE alert_rules SET notify_on_clear = 0",
		"nobody was told":           "UPDATE notification_channels SET enabled = 0",
	} {
		s := newMuteSender(t)
		s.config(prepare)
		disk := s.fireDisk()
		s.minutes(5)
		told := len(s.net.received())
		s.letGo(disk)
		s.minutes(5)
		if len(s.net.received()) != told {
			t.Error(name, titlesOf(s.sent()))
		}
	}
}

func TestFR_NOTIF_06_L10_6_AWebhookIsToldThatAGoneDiskClosedAndDidNotRecover(t *testing.T) {
	t.Parallel()
	for closed, want := range map[bool]string{
		true:  `{"event":"resolved","urgency":"today","title":"web disk /data","alerts":[{"title":"web disk /data","closed":true}]}`,
		false: `{"event":"resolved","urgency":"today","title":"web disk /data","alerts":[{"title":"web disk /data","recovered":true}]}`,
	} {
		r := receive(t, nil)
		m := notify.Message{Event: notify.Resolved, Urgency: "today", Title: "web disk /data", Alerts: []notify.Alert{{Title: "web disk /data", Closed: closed}}}
		if _, err := send(&notify.Webhook{URL: r.URL, Format: "json"}, m); err != nil {
			t.Fatal(err)
		}
		if got := r.only(t).body; got != want {
			t.Errorf("%s, want %s", got, want)
		}
	}
}

const forecastRule = "rul_01JFSEED000000000000000003"

func (s *sender) fireForecast(mount string) string {
	s.t.Helper()
	id := s.fire(forecastRule, "web", "web disk "+mount+" is filling up")
	s.config("UPDATE incidents SET metric_key = 'disk', dedup_key = dedup_key || '|mount:' || ? WHERE id = ?", mount, id)
	return id
}

const easedSaid = "It is 93% used and no longer filling up. Disk almost full is still open for it."

func (s *sender) ease(incidents ...string) {
	s.t.Helper()
	for _, id := range incidents {
		s.config("INSERT INTO incident_events (id, incident_id, ts, type, text) VALUES (?, ?, ?, 'recovered', ?)",
			"iev_"+id[4:], id, s.clock.Now().Unix(), easedSaid)
		s.config(`UPDATE incidents SET status = 'resolved', resolved_at = ?, resolve_reason = 'recovered', next_repeat_at = NULL, held_since = NULL
			WHERE id = ?`, s.clock.Now().Unix(), id)
	}
	s.d.Dispatch(s.ctx)
}

func TestFR_ALERT_13_L10_7_ADiskThatStoppedFillingIsNotSaidToHaveRecovered(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	disk := s.fireForecast("/data")
	s.minutes(5)
	s.ease(disk)
	s.minutes(5)
	got := s.net.received()
	if len(got) != 2 || got[1].title != "web disk /data is no longer filling up" || !strings.Contains(got[1].body, easedSaid) || strings.Contains(got[1].body, "Recovered") {
		t.Error(got)
	}
}

func TestFR_ALERT_06_L10_7_DisksThatStoppedFillingTogetherDoNotHeadOneMessageWithRecovered(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	first, second := s.fireForecast("/data"), s.fireForecast("/logs")
	s.minutes(5)
	s.ease(first, second)
	s.minutes(5)
	got := s.net.received()
	last := got[len(got)-1]
	if strings.Contains(last.title+last.body, "Recovered") || !strings.Contains(last.body, "web disk /data is no longer filling up") ||
		!strings.Contains(last.body, "web disk /logs is no longer filling up") {
		t.Error(last.title, last.body)
	}
}

func TestFR_NOTIF_07_L10_7_TheMorningDigestDoesNotCallADiskThatStoppedFillingRecovered(t *testing.T) {
	t.Parallel()
	s := newQuietSender(t)
	s.config("UPDATE alert_rules SET urgency = 'today' WHERE id = ?", forecastRule)
	disk := s.fireForecast("/data")
	s.minutes(30)
	s.ease(disk)
	s.until(9 * time.Hour)
	got := s.net.received()
	last := got[len(got)-1]
	if last.title != "Closed: 1 alert" || !strings.Contains(last.body, ": web disk /data is no longer filling up") ||
		!strings.Contains(last.body, easedSaid) || strings.Contains(last.body, "ecovered") {
		t.Error(last.title, last.body)
	}
}
