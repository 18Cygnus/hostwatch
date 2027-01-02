package notify_test

import (
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/ids"
	"github.com/18cygnus/hostwatch/internal/secrets"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const waits = "note: Alert to phone waits for the DNS of ntfy.example"

func (s *sender) names(lost bool) {
	s.out.Reach = func(string) (bool, time.Duration) { return lost, 0 }
	s.out.Unnamed = func(string) bool { return lost }
}

func (s *sender) said(incident string) (n int) {
	return strings.Count(strings.Join(s.timeline(incident), "\n"), "waits for the DNS of")
}

func TestFR_NOTIF_04_ARY155_AMessageThatWaitsForTheDNSIsSaidOnce(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	s.names(true)
	web, db := s.fire(hostOffline, "web", "web broke"), s.fire(hostOffline, "db", "db broke")
	s.events = nil
	s.minutes(1)
	want(t, "web", s.timeline(web), []string{waits})
	want(t, "db", s.timeline(db), []string{waits})
	if got := strings.Join(s.events, "\n"); !strings.Contains(got, `"incident_id":"`+web+`","change":"updated"`) {
		t.Fatal("the screen was not told", got)
	}
	s.minutes(180)
	s.restart()
	s.wire()
	s.names(true)
	s.minutes(60)
	want(t, "web after a restart", s.timeline(web), []string{waits})
	s.names(false)
	s.minutes(1)
	want(t, "web sent", s.timeline(web), []string{waits, "notified: Alert sent to phone"})
	s.names(true)
	s.minutes(5 * 60)
	if got := s.said(web); got != 1 {
		t.Fatal("the reminder said it again", s.timeline(web))
	}
}

func TestFR_NOTIF_04_ARY155_EachChannelIsNamedAndAWebhookKeepsItsHost(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	id := s.newID(ids.Channel)
	hook := storeconfig.Channel{ID: id, Name: "ops", Type: "webhook", Enabled: true, KeyID: s.key.ID(),
		ConfigEnc: s.key.Seal(secrets.ChannelConfig(id), []byte(`{"url":"https://hooks.private.example/TESTTESTTEST","format":"json"}`))}
	if err := s.db.Hostwatch.Writer.Do(s.ctx, func(tx *sqlitex.Tx) error {
		if err := storeconfig.SaveChannel(s.ctx, tx, hook); err != nil {
			return err
		}
		_, err := storeconfig.BindUrgencies(s.ctx, tx, id, []string{"wake"}, 0)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	s.names(true)
	web := s.fire(hostOffline, "web", "web broke")
	s.minutes(5)
	want(t, "one line a channel", s.rows(s.db.Hostwatch, "SELECT text FROM incident_events WHERE incident_id = ? AND channel_id IS NOT NULL ORDER BY text", web),
		[]string{"Alert to ops waits for the DNS of its address", "Alert to phone waits for the DNS of ntfy.example"})
}

func TestFR_NOTIF_04_ARY155_NothingIsSaidForAnotherWaitOrBeforeTheMessageIsDue(t *testing.T) {
	t.Parallel()
	t.Run("the hub has no internet", func(t *testing.T) {
		s := newMuteSender(t)
		s.reach(true, 0)
		web := s.fire(hostOffline, "web", "web broke")
		s.minutes(5)
		want(t, "timeline", s.timeline(web), nil)
	})
	t.Run("the name is back within the group wait", func(t *testing.T) {
		s := newMuteSender(t)
		s.names(true)
		web := s.fire(hostOffline, "web", "web broke")
		s.elapse(5*time.Second, time.Second)
		s.names(false)
		s.minutes(5)
		want(t, "timeline", s.timeline(web), []string{"notified: Alert sent to phone"})
	})
}
