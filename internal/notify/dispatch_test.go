package notify_test

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/alert/dispatch"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/ids"
	"github.com/18cygnus/hostwatch/internal/notify"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

const (
	hostOffline = "rul_01JFSEED000000000000000001"
	checkFails  = "rul_01JFSEED000000000000000002"
	diskFull    = "rul_01JFSEED000000000000000004"
	certEnds    = "rul_01JFSEED000000000000000005"
)

type quiet struct {
	all  bool
	only string
}

func (q *quiet) Load(context.Context, *sqlitex.Tx, time.Time, []string) (func(string, time.Time) bool, error) {
	return func(incident string, _ time.Time) bool { return q.all || q.only == incident }, nil
}

type sender struct {
	*queueWorld
	d     *dispatch.Dispatcher
	muted *quiet
	cover dispatch.Suppressor
	hosts map[string]string
}

func newSender(t testing.TB) *sender {
	t.Helper()
	s := &sender{queueWorld: newQueueWorld(t), muted: &quiet{}, hosts: map[string]string{}}
	s.config("UPDATE hub_settings SET public_url = 'https://hub.example'")
	s.cover = s.muted
	s.wire()
	return s
}

func (s *sender) wire() {
	s.d = dispatch.New(s.db, s.clock, s.cover, func() { s.out.Wake() }, s.publish, discard)
}

func (s *sender) dispatch() {
	s.d.Dispatch(s.ctx)
	s.step()
}

func (s *sender) elapse(span, every time.Duration) {
	s.dispatch()
	for end := s.clock.Elapsed() + span; s.clock.Elapsed() < end; {
		s.clock.Advance(min(max(every, s.idle(every)), end-s.clock.Elapsed()))
		if s.clock.Elapsed()%(15*time.Second) == 0 {
			s.d.Dispatch(s.ctx)
		}
		s.step()
	}
}

func (s *sender) idle(every time.Duration) time.Duration {
	if every < 15*time.Second || s.scalar(s.db.Metrics, "SELECT count(*) FROM notification_outbox WHERE state = 'pending'") != "0" ||
		s.scalar(s.db.Hostwatch, "SELECT (SELECT count(*) FROM incidents WHERE held_since IS NOT NULL) + (SELECT count(*) FROM maintenance_windows) + (SELECT count(*) FROM hub_settings WHERE quiet_enabled AND timezone <> 'UTC')") != "0" {
		return 0
	}
	soon, _ := strconv.Atoi(s.scalar(s.db.Hostwatch, `SELECT min(coalesce((SELECT min(next_repeat_at) - ?1 FROM incidents WHERE status = 'open'), 3600),
		coalesce((SELECT min((unixepoch('1970-01-01 ' || value) - ?1 % 86400 + 86400) % 86400) FROM hub_settings, json_each(json_array(quiet_start, quiet_end, digest_time)) WHERE quiet_enabled), 3600))`, s.clock.Now().Unix()))
	return min(time.Duration(soon)*time.Second-2*every, 30*time.Minute).Truncate(every)
}

func (s *sender) host(name string) string {
	s.t.Helper()
	if s.hosts[name] == "" {
		s.hosts[name] = testkit.HostID(len(s.hosts) + 1)
		s.config("INSERT INTO hosts (id, name, agent_secret_hash) VALUES (?, ?, ?)", s.hosts[name], name, fmt.Sprintf("%064d", len(s.hosts)))
	}
	return s.hosts[name]
}

func (s *sender) fire(rule, host, title string) string {
	s.t.Helper()
	id := s.newID(ids.Incident)
	var hostID, hostName any
	subject := "hub"
	if host != "" {
		hostID, hostName, subject = s.host(host), host, "host"
	}
	s.config(`INSERT INTO incidents (id, rule_id, rule_name, rule_kind, urgency, severity, dedup_key, subject_type, host_id, host_name,
			title, runbook_snapshot, opened_at)
		SELECT ?1, r.id, r.name, r.kind, r.urgency, iif(r.urgency = 'wake', 'crit', 'warn'), ?1, ?2, ?3, ?4, ?5, r.runbook, ?6
		FROM alert_rules r WHERE r.id = ?7`, id, subject, hostID, hostName, title, s.clock.Now().Unix(), rule)
	s.d.Dispatch(s.ctx)
	return id
}

func (s *sender) recover(incident string) {
	s.config(`UPDATE incidents SET status = 'resolved', resolved_at = ?, resolve_reason = 'recovered', next_repeat_at = NULL, held_since = NULL
		WHERE id = ?`, s.clock.Now().Unix(), incident)
	s.d.Dispatch(s.ctx)
}

func (s *sender) reopenIncident(incident string) {
	s.config(`UPDATE incidents SET status = 'open', resolved_at = NULL, resolve_reason = NULL, held_since = NULL,
		reopened_count = reopened_count + 1 WHERE id = ?`, incident)
	s.config(`INSERT INTO incident_events (id, incident_id, ts, type, text) VALUES (?, ?, ?, 'reopened', 'Reopened')`,
		ids.New(ids.IncidentEvent, s.clock.Now()), incident, s.clock.Now().Unix())
	s.d.Dispatch(s.ctx)
}

func (s *sender) sent() (out []string) {
	for _, p := range s.net.received() {
		if p.status == 200 {
			out = append(out, fmt.Sprintf("%s %s p%s %s", p.at, p.to, p.priority, p.title))
		}
	}
	return out
}

func (s *sender) next(incident string) string {
	return s.scalar(s.db.Hostwatch, "SELECT coalesce(next_repeat_at - ?, '-') FROM incidents WHERE id = ?", testkit.Epoch.Unix(), incident)
}

func TestFR_ALERT_06_1_D5_AlertsOfOneHostWithinGroupWaitAreOneMessage(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	offline := s.fire(hostOffline, "web", "web stopped reporting")
	want(t, "the reminder is set when the alert is queued", []string{s.next(offline)}, []string{"14400"})
	s.elapse(20*time.Second, time.Second)
	disk := s.fire(diskFull, "web", "web disk at 91%")
	other := s.fire(hostOffline, "db", "db stopped reporting")
	s.elapse(10*time.Minute, time.Second)
	want(t, "messages", s.sent(), []string{"30s phone p5 2 alerts on web: web stopped reporting", "50s phone p5 db stopped reporting"})
	body := s.net.received()[0].body
	for _, part := range []string{"Host: web\nSeverity: critical\nhttps://hub.example/#/incidents\n\n",
		"web stopped reporting\nhttps://hub.example/#/incidents/" + offline, "web disk at 91%", "https://hub.example/#/incidents/" + disk,
		"- Open the provider console"} {
		if !strings.Contains(body, part) {
			t.Fatalf("no %q in\n%s", part, body)
		}
	}
	for _, id := range []string{offline, disk, other} {
		want(t, "timeline", s.timeline(id), []string{"notified: Alert sent to phone"})
	}
}

func TestFR_ALERT_06_D5_AWakeAlertThatJoinsAWaitingTodayOneRings(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	s.fire(diskFull, "web", "today")
	s.elapse(20*time.Second, time.Second)
	s.fire(hostOffline, "web", "wake")
	s.elapse(time.Minute, time.Second)
	want(t, "messages", s.sent(), []string{"30s phone p5 2 alerts on web: wake"})
}

func TestFR_ALERT_06_D4_ARecoveryAndANewAlertOfOneHostStayTwoMessages(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	over := s.fire(diskFull, "web", "over")
	s.elapse(10*time.Minute, time.Second)
	s.recover(over)
	s.fire(diskFull, "web", "new")
	s.elapse(time.Minute, time.Second)
	got := s.sent()[1:]
	slices.Sort(got)
	want(t, "messages", got, []string{"10m30s phone p3 Recovered: over", "10m30s phone p3 new"})
}

func TestFR_ALERT_06_D5_ARetryDoesNotWaitForTheGroupInterval(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	s.net.status(500)
	s.fire(diskFull, "web", "today")
	s.elapse(31*time.Second, time.Second)
	s.fire(hostOffline, "web", "wake")
	s.elapse(10*time.Second, time.Second)
	s.net.status(200)
	s.elapse(2*time.Minute, time.Second)
	want(t, "messages", s.sent(), []string{"1m1s phone p5 wake", "1m10s phone p3 today"})
}

func TestFR_ALERT_06_D5_AMessageThatDidNotArriveStartsNoInterval(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	s.net.status(404)
	s.fire(hostOffline, "web", "refused")
	s.elapse(time.Minute, time.Second)
	s.net.status(200)
	s.fire(hostOffline, "web", "next")
	s.elapse(time.Minute, time.Second)
	want(t, "messages", s.sent(), []string{"1m30s phone p5 next"})
}

func TestFR_ALERT_06_D3_AnAcknowledgedAlertNeverSentStaysUnsent(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	s.muted.all = true
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.ack(incident)
	s.muted.all = false
	s.elapse(5*time.Hour, 15*time.Second)
	want(t, "messages", s.sent(), nil)
	want(t, "rows", s.queue(), nil)
}

func TestFR_ALERT_06_D3_ARuleThatNeverRemindsSaysItOnce(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	s.config("UPDATE alert_rules SET remind_every_seconds = 0 WHERE id = ?", hostOffline)
	s.fire(hostOffline, "web", "web stopped reporting")
	s.elapse(9*time.Hour, 15*time.Second)
	want(t, "messages", s.sent(), []string{"30s phone p5 web stopped reporting"})
}

func TestFR_ALERT_06_D3_ASuppressedReminderIsSkippedNotPutOff(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	s.fire(hostOffline, "web", "web stopped reporting")
	s.elapse(time.Hour, 15*time.Second)
	s.muted.all = true
	s.elapse(4*time.Hour, 15*time.Second)
	s.muted.all = false
	s.elapse(2*time.Hour, 15*time.Second)
	ended := []string{"30s phone p5 web stopped reporting", "5h0m30s phone p5 Still firing: web stopped reporting (maintenance ended)"}
	want(t, "messages", s.sent(), ended)
	s.elapse(2*time.Hour+time.Minute, 15*time.Second)
	want(t, "messages", s.sent(), append(ended, "9h1m0s phone p5 Still firing: web stopped reporting"))
}

func TestFR_ALERT_06_D3_TheIntervalRunsFromTheLastMessageThatArrived(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	s.config("UPDATE alert_rules SET remind_every_seconds = 3600 WHERE id = ?", hostOffline)
	s.net.status(500)
	s.fire(hostOffline, "web", "web stopped reporting")
	s.elapse(5*time.Minute, time.Second)
	s.net.status(200)
	s.elapse(9*time.Minute, time.Second)
	want(t, "arrived late", s.sent(), []string{"13m10s phone p5 web stopped reporting"})
	s.clock.jump(-48 * time.Hour)
	s.elapse(time.Minute, 15*time.Second)
	s.clock.jump(48 * time.Hour)
	s.elapse(56*time.Minute, 15*time.Second)
	want(t, "no reminder within the hour of the arrival", s.sent()[1:], nil)
}

func TestFR_NOTIF_04_Q3_ADelayOfNinetySecondsIsNotWrittenAsOneMinute(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	s.net.answers(func(string) (int, string) { return 429, "90" })
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.elapse(time.Minute, time.Second)
	want(t, "timeline", s.timeline(incident), []string{"note: Alert to phone failed: the service is getting too many messages (HTTP 429). Trying again in 1m 30s."})
}

func TestFR_ALERT_06_2_D5_ALaterAlertOfTheHostWaitsForTheGroupInterval(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	s.fire(hostOffline, "web", "first")
	s.elapse(2*time.Minute, time.Second)
	s.fire(diskFull, "web", "second")
	s.fire(certEnds, "web", "third")
	s.fire(diskFull, "db", "elsewhere")
	s.elapse(10*time.Minute, time.Second)
	want(t, "messages", s.sent(), []string{"30s phone p5 first", "2m30s phone p3 elsewhere", "5m30s phone p3 2 alerts on web: second"})
}

func TestFR_ALERT_06_D5_TheGroupIntervalSurvivesARestart(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	s.fire(hostOffline, "web", "first")
	s.elapse(2*time.Minute, time.Second)
	s.restart()
	s.wire()
	s.fire(hostOffline, "web", "second")
	s.elapse(10*time.Minute, time.Second)
	want(t, "messages", s.sent(), []string{"30s phone p5 first", "5m31s phone p5 second"})
}

func TestFR_ALERT_06_D5_TheGroupIntervalIsNotStartedAgainByARestart(t *testing.T) {
	t.Parallel()
	for ago, leaves := range map[time.Duration]time.Duration{100 * time.Second: 201 * time.Second, 20 * time.Hour: 30 * time.Second} {
		s := newSender(t)
		s.channel("phone")
		s.fire(hostOffline, "web", "web stopped reporting")
		s.elapse(30*time.Second, time.Second)
		s.clock.Advance(ago)
		boot := s.clock.Elapsed()
		s.out = notify.NewOutbox(s.db, s.key, s.net, s.publish, s.clock, discard)
		s.out.Recall(s.ctx, 0)
		s.fire(diskFull, "web", "web disk at 99%")
		for len(s.net.received()) < 2 && s.clock.Elapsed()-boot < 10*time.Minute {
			s.clock.Advance(time.Second)
			s.out.Step(s.ctx, s.clock.Elapsed()-boot)
		}
		want(t, ago.String()+" after the message", seconds(int((s.clock.Elapsed()-boot)/time.Second)), []time.Duration{leaves})
	}
}

func TestFR_ALERT_06_D6_AWakeAlertDoesNotWaitForAnIntervalATodayMessageStarted(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	s.fire(diskFull, "web", "today one")
	s.elapse(time.Minute, time.Second)
	s.fire(hostOffline, "web", "wake one")
	s.elapse(time.Minute, time.Second)
	s.fire(diskFull, "web", "today two")
	s.fire(hostOffline, "web", "wake two")
	s.elapse(10*time.Minute, time.Second)
	want(t, "messages", s.sent(), []string{"30s phone p3 today one", "1m30s phone p5 wake one", "6m30s phone p5 2 alerts on web: wake two"})
}

func TestFR_ALERT_06_3_D3_OneReminderAfterFourHours(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.elapse(4*time.Hour+time.Minute, 15*time.Second)
	want(t, "messages", s.sent(), []string{"30s phone p5 web stopped reporting", "4h1m0s phone p5 Still firing: web stopped reporting"})
	if body := s.net.received()[1].body; !strings.Contains(body, "Duration: 4h 1m") {
		t.Fatal(body)
	}
	want(t, "timeline", s.timeline(incident), []string{"notified: Alert sent to phone", "repeated: Reminder sent to phone"})
}

func TestFR_BACKUP_11_R6_WhileARestoreSettlesNothingOldIsRepeatedAndNoServerIsCalledOffline(t *testing.T) {
	for name, c := range map[string]struct {
		restored    time.Duration
		grace, held int
	}{
		"just restored":                       {0, 600, 1},
		"a clock a little behind the restore": {time.Minute, 600, 1},
		"restored long ago":                   {-24 * time.Hour, 600, 4},
		"a clock far behind the restore":      {24 * time.Hour, 600, 4},
		"no grace":                            {0, 0, 4},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSender(t)
			s.channel("phone")
			s.fire(hostOffline, "web", "web stopped reporting")
			s.fire(diskFull, "db", "db disk nearly full")
			s.elapse(time.Minute, 15*time.Second)
			before := len(s.sent())
			now := s.clock.Now().Unix()
			s.config("UPDATE hub_settings SET restored_at = ?, restore_grace_seconds = ?", now+int64(c.restored/time.Second), c.grace)
			s.config("UPDATE incidents SET next_repeat_at = ?, last_notified_at = ?", now, now-86400)
			s.fire(hostOffline, "cache", "cache stopped reporting")
			s.fire(diskFull, "api", "api disk nearly full")
			s.elapse(8*time.Minute, 15*time.Second)
			if got := s.sent()[before:]; len(got) != c.held {
				t.Fatal(got)
			}
			s.elapse(10*time.Minute, 15*time.Second)
			if got := s.sent()[before:]; len(got) != 4 {
				t.Fatal("after the grace:", got)
			}
		})
	}
}

func TestFR_BACKUP_11_R6_ARecoveryFromBeforeTheRestoreIsNotToldAgain(t *testing.T) {
	s := newSender(t)
	s.channel("phone")
	old := s.fire(diskFull, "db", "db disk nearly full")
	s.elapse(20*time.Minute, 15*time.Second)
	s.recover(old)
	s.elapse(5*time.Minute, 15*time.Second)
	earlier := len(s.sent())
	s.metrics("DELETE FROM notification_outbox")
	s.config("UPDATE hub_settings SET restored_at = ?, restore_grace_seconds = 600", s.clock.Now().Unix())
	s.elapse(30*time.Minute, 15*time.Second)
	if got := s.sent()[earlier:]; len(got) != 0 {
		t.Fatal("told again:", got)
	}
}

func TestFR_BACKUP_11_R6_ARecoveryThePhoneKnowsFromTheOldHubIsNotToldAgain(t *testing.T) {
	const line = "note: Recovery not sent to phone: it recovered while the hub settled after a restore"
	for name, c := range map[string]struct {
		restored time.Duration
		sent     []string
		line     bool
	}{
		"just restored":                  {0, []string{"new disk nearly full", "Recovered: new", "Recovered: later"}, true},
		"a clock far behind the restore": {24 * time.Hour, []string{"new disk nearly full", "Recovered: before", "Recovered: within", "Recovered: new", "Recovered: later"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSender(t)
			s.channel("phone")
			old := map[string]string{}
			for _, host := range []string{"before", "within", "later"} {
				old[host] = s.fire(diskFull, host, host+" disk nearly full")
			}
			s.elapse(20*time.Minute, 15*time.Second)
			s.recover(old["before"])
			s.elapse(5*time.Minute, 15*time.Second)
			earlier := len(s.sent())
			s.metrics("DELETE FROM notification_outbox")
			s.config("UPDATE hub_settings SET restored_at = ?, restore_grace_seconds = 600", s.clock.Now().Add(c.restored).Unix())
			fresh := s.fire(diskFull, "new", "new disk nearly full")
			s.elapse(5*time.Minute, 15*time.Second)
			s.recover(old["within"])
			s.recover(fresh)
			s.elapse(6*time.Minute, 15*time.Second)
			s.recover(old["later"])
			s.elapse(2*time.Hour, 15*time.Second)
			got := s.sent()[earlier:]
			if len(got) != len(c.sent) {
				t.Fatalf("%q, want %q", got, c.sent)
			}
			for _, title := range c.sent {
				if !slices.ContainsFunc(got, func(m string) bool { return strings.Contains(m, title) }) {
					t.Errorf("no %q in %q", title, got)
				}
			}
			if lines := s.timeline(old["within"]); slices.Contains(lines, line) != c.line || len(lines) != 2 {
				t.Error(lines)
			}
			if lines := s.timeline(old["before"]); slices.Contains(lines, line) {
				t.Error(lines)
			}
		})
	}
}

func TestFR_BACKUP_11_AMessageLeftInTheQueueWaitsOutTheRestoreGrace(t *testing.T) {
	s := newSender(t)
	s.channel("phone")
	s.fire(hostOffline, "web", "web stopped reporting")
	s.fire(diskFull, "db", "db disk nearly full")
	s.config("UPDATE hub_settings SET restored_at = ?, restore_grace_seconds = 600", s.clock.Now().Unix())
	s.elapse(9*time.Minute, 15*time.Second)
	if got := s.sent(); len(got) != 1 || !strings.Contains(got[0], "db disk") {
		t.Fatal(got)
	}
	s.elapse(5*time.Minute, 15*time.Second)
	if got := s.sent(); len(got) != 2 || !strings.Contains(got[1], "web stopped") {
		t.Fatal(got)
	}
}

func TestFR_ALERT_06_4_D3_AckStopsRemindersButNotTheRecovery(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.elapse(time.Hour, 15*time.Second)
	s.ack(incident)
	s.elapse(9*time.Hour, 15*time.Second)
	s.recover(incident)
	s.elapse(time.Minute, time.Second)
	want(t, "messages", s.sent(), []string{"30s phone p5 web stopped reporting", "10h0m30s phone p3 Recovered: web stopped reporting"})
	want(t, "timeline", s.timeline(incident), []string{"notified: Alert sent to phone", "notified: Recovery sent to phone"})
	body := s.net.received()[1].body
	if !strings.Contains(body, "Recovered, the alert was open for 10h 0m") || strings.Contains(body, "Severity") || strings.Contains(body, "provider console") {
		t.Fatal(body)
	}
}

func TestFR_ALERT_06_5_L7_4_FiftyAlertsOfOneHostAreOneMessage(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	for i := range 50 {
		s.fire(diskFull, "web", fmt.Sprintf("alert %d", i))
	}
	s.elapse(10*time.Minute, time.Second)
	want(t, "messages", s.sent(), []string{"30s phone p3 50 alerts on web: alert 0"})
	if rows := s.scalar(s.db.Metrics, "SELECT count(*) FROM notification_outbox WHERE state = 'sent'"); rows != "50" {
		t.Fatal(rows)
	}
}

func TestFR_ALERT_06_L7_5_ChecksWithNoHostShareOneMessageAndSayNothingOnceRecovered(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	s.net.status(0)
	var incidents []string
	for i := range 20 {
		incidents = append(incidents, s.fire(checkFails, "", fmt.Sprintf("check %d is failing", i)))
	}
	s.elapse(10*time.Minute, time.Second)
	for _, p := range s.net.received() {
		if p.title != "20 alerts: check 0 is failing" {
			t.Fatal(p.title)
		}
	}
	for _, id := range incidents {
		s.recover(id)
	}
	s.net.status(200)
	s.elapse(time.Hour, 15*time.Second)
	want(t, "messages", s.sent(), nil)
}

func TestFR_NOTIF_05_D4_ARecoveryGoesOnlyWhereAnEarlierMessageArrived(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	dead := s.channel("dead")
	s.net.answers(func(to string) (int, string) {
		if to == "dead" {
			return 404, ""
		}
		return 200, ""
	})
	recovered, manual := s.fire(hostOffline, "web", "web stopped reporting"), s.fire(hostOffline, "db", "db stopped reporting")
	s.elapse(time.Minute, time.Second)
	s.recover(recovered)
	s.config("UPDATE incidents SET status = 'resolved', resolved_at = ?, resolve_reason = 'manual' WHERE id = ?", s.clock.Now().Unix(), manual)
	s.elapse(time.Hour, 15*time.Second)
	want(t, "messages", s.sent(), []string{"30s phone p5 web stopped reporting", "30s phone p5 db stopped reporting",
		"1m30s phone p3 Recovered: web stopped reporting"})
	want(t, "rows to the dead channel", s.rows(s.db.Metrics, "SELECT kind FROM notification_outbox WHERE channel_id = ?", dead),
		[]string{"firing", "firing"})
}

func TestFR_NOTIF_05_D4_NoRecoveryWhenTheRuleSaysNothingOnClear(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.elapse(time.Minute, time.Second)
	s.config("UPDATE alert_rules SET notify_on_clear = 0 WHERE id = ?", hostOffline)
	s.recover(incident)
	s.elapse(time.Hour, 15*time.Second)
	want(t, "messages", s.sent(), []string{"30s phone p5 web stopped reporting"})
	want(t, "timeline", s.timeline(incident), []string{"notified: Alert sent to phone"})
	want(t, "rows", s.queue(), []string{"sent 1 -"})
}

func TestFR_NOTIF_05_D4_ARecoveryLostBetweenTheDatabasesIsSentOnceAndAnOldOneNever(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	recent, old := s.fire(hostOffline, "web", "web stopped reporting"), s.fire(hostOffline, "db", "db stopped reporting")
	s.elapse(time.Minute, time.Second)
	s.config("UPDATE incidents SET status = 'resolved', resolved_at = ?, resolve_reason = 'recovered' WHERE id = ?", s.clock.Now().Unix(), recent)
	s.config("UPDATE incidents SET status = 'resolved', resolved_at = ?, resolve_reason = 'recovered' WHERE id = ?",
		s.clock.Now().Add(-25*time.Hour).Unix(), old)
	s.restart()
	s.wire()
	s.elapse(time.Hour, 15*time.Second)
	want(t, "messages", s.sent()[2:], []string{"1m30s phone p3 Recovered: web stopped reporting"})
}

func TestFR_ALERT_06_D2_AReopenedIncidentOnlyGoesOnBeingReminded(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.elapse(time.Minute, time.Second)
	s.recover(incident)
	s.elapse(time.Minute, time.Second)
	s.reopenIncident(incident)
	s.elapse(time.Hour, 15*time.Second)
	s.recover(incident)
	s.elapse(time.Minute, time.Second)
	s.reopenIncident(incident)
	s.elapse(5*time.Hour, 15*time.Second)
	s.recover(incident)
	s.elapse(time.Minute, time.Second)
	if got := s.net.received(); !strings.Contains(got[len(got)-1].body, "Recovered, the alert was open for 5h 0m") {
		t.Fatal(got)
	}
	want(t, "messages", s.sent(), []string{"30s phone p5 web stopped reporting", "1m30s phone p3 Recovered: web stopped reporting",
		"5h3m30s phone p5 Still firing: web stopped reporting", "6h3m30s phone p3 Recovered: web stopped reporting"})
}

func TestFR_ALERT_06_D4_ARecoveryDroppedByAReopenIsSentWhenTheIncidentRecoversAgain(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.elapse(time.Minute, time.Second)
	s.recover(incident)
	s.reopenIncident(incident)
	s.elapse(time.Minute, time.Second)
	s.recover(incident)
	s.elapse(time.Minute, time.Second)
	want(t, "messages", s.sent(), []string{"30s phone p5 web stopped reporting", "2m30s phone p3 Recovered: web stopped reporting"})
}

func TestFR_ALERT_11_4_L7_6_D8_AnAlertWithNoChannelIsNeverSentAsNewLater(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.events = nil
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	want(t, "stream", s.events, []string{`incident.changed {"incident_id":"` + incident + `","change":"updated","status":"open","severity":"crit","host_id":"` +
		s.host("web") + `","check_id":null}`})
	s.elapse(time.Hour, 15*time.Second)
	want(t, "timeline", s.timeline(incident), []string{"note: No channel to notify"})
	want(t, "reminder", []string{s.next(incident)}, []string{"14400"})
	s.channel("phone")
	s.elapse(2*time.Hour, 15*time.Second)
	want(t, "nothing old", s.sent(), nil)
	s.elapse(2*time.Hour, 15*time.Second)
	s.recover(incident)
	s.elapse(time.Minute, time.Second)
	want(t, "messages", s.sent(), []string{"4h0m30s phone p5 Still firing: web stopped reporting", "5h0m30s phone p3 Recovered: web stopped reporting"})
}

func TestFR_ALERT_06_D8_AChannelAddedLaterGetsRemindersAndRecoveryButNoOldAlert(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.elapse(time.Minute, time.Second)
	s.channel("mail")
	s.elapse(4*time.Hour, 15*time.Second)
	s.recover(incident)
	s.elapse(time.Minute, time.Second)
	got := s.sent()[1:]
	slices.Sort(got)
	want(t, "messages", got, []string{"4h1m0s mail p5 Still firing: web stopped reporting", "4h1m0s phone p5 Still firing: web stopped reporting",
		"4h1m30s mail p3 Recovered: web stopped reporting", "4h1m30s phone p3 Recovered: web stopped reporting"})
}

func TestFR_NOTIF_04_D3_AFirstAlertThatNeverArrivesIsRepeatedAndNeverQueuedTwice(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	s.config("UPDATE alert_rules SET remind_every_seconds = 60 WHERE id = ?", hostOffline)
	s.net.status(500)
	s.fire(hostOffline, "web", "web stopped reporting")
	for range 4 * 60 {
		s.elapse(15*time.Second, 15*time.Second)
		if queued := s.scalar(s.db.Metrics, "SELECT count(*) FROM notification_outbox WHERE state = 'pending'"); queued > "1" {
			t.Fatal(queued, s.queue())
		}
	}
	if rows := s.scalar(s.db.Metrics, "SELECT count(*) FROM notification_outbox WHERE kind = 'repeat'"); rows == "0" {
		t.Fatal("never repeated")
	}
	s.net.status(200)
	s.elapse(2*time.Hour, 15*time.Second)
	var at []time.Duration
	for _, p := range s.net.received() {
		if p.status == 200 {
			at = append(at, p.at)
		}
	}
	if len(at) < 10 {
		t.Fatal("no reminders", at)
	}
	for i := 1; i < len(at); i++ {
		if gap := at[i] - at[i-1]; gap < 5*time.Minute || gap > 6*time.Minute {
			t.Fatal("a floor of 300 seconds", at)
		}
	}
}

func TestFR_ALERT_06_D3_ADeliveryUnderARuleStoredBelowTheFloorSchedulesTheFloor(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.config("UPDATE alert_rules SET remind_every_seconds = 60 WHERE id = ?", hostOffline)
	incident := s.alert(s.channel("phone"))
	s.step()
	if got := s.scalar(s.db.Hostwatch, "SELECT next_repeat_at - last_notified_at FROM incidents WHERE id = ?", incident); got != "300" {
		t.Fatal(got)
	}
}

func TestFR_ALERT_06_L6_7_AClockSetBackDoesNotPutTheReminderOffByTheJump(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	s.config("UPDATE alert_rules SET remind_every_seconds = 600 WHERE id = ?", hostOffline)
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.elapse(time.Minute, time.Second)
	s.clock.jump(-48 * time.Hour)
	s.elapse(11*time.Minute, 15*time.Second)
	if got := s.sent(); len(got) != 2 {
		t.Fatal(got, s.next(incident))
	}
}

func TestFR_ALERT_06_D3_D7_AClockSetBackAndRightAgainRemindsNoSooner(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	s.fire(hostOffline, "web", "web stopped reporting")
	s.elapse(time.Minute, time.Second)
	s.clock.jump(-48 * time.Hour)
	s.elapse(time.Minute, 15*time.Second)
	s.clock.jump(48 * time.Hour)
	s.elapse(3*time.Hour, 15*time.Second)
	want(t, "no early reminder", s.sent()[1:], nil)
	s.elapse(2*time.Hour, 15*time.Second)
	want(t, "one reminder", []string{fmt.Sprint(len(s.sent()))}, []string{"2"})
}

func TestFR_ALERT_06_D7_AfterADayAsleepOneReminderPerIncidentAndOneMessagePerHost(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	s.fire(hostOffline, "web", "web stopped reporting")
	s.fire(diskFull, "web", "web disk at 91%")
	s.elapse(time.Minute, time.Second)
	s.clock.jump(24 * time.Hour)
	s.restart()
	s.wire()
	s.elapse(time.Hour, 15*time.Second)
	want(t, "messages", s.sent()[1:], []string{"6m30s phone p5 Still firing: 2 alerts on web: web stopped reporting"})
}

func TestFR_ALERT_12_1_D1_ALogAlertIsNeverSent(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	s.config("UPDATE alert_rules SET urgency = 'log' WHERE id = ?", diskFull)
	incident := s.fire(diskFull, "web", "web disk at 91%")
	s.elapse(5*time.Hour, 15*time.Second)
	want(t, "messages", s.sent(), nil)
	want(t, "rows", s.queue(), nil)
	want(t, "timeline", s.timeline(incident), nil)
}

func TestFR_NOTIF_05_L7_7_AWaitingMessageFollowsTheLatestSettings(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		change string
		sent   []string
		trace  string
	}{
		"the rule lets the channel go": {"DELETE FROM alert_rule_channels WHERE rule_id = '" + diskFull + "'", nil,
			"note: Alert not sent to phone: the rule no longer uses this channel"},
		"the rule only logs": {"UPDATE alert_rules SET urgency = 'log' WHERE id = '" + diskFull + "'", nil,
			"note: Alert not sent to phone: the rule no longer sends notifications"},
		"the rule now wakes": {"UPDATE alert_rules SET urgency = 'wake' WHERE id = '" + diskFull + "'",
			[]string{"30s phone p5 web disk at 91%"}, "notified: Alert sent to phone"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSender(t)
			s.channel("phone")
			incident := s.fire(diskFull, "web", "web disk at 91%")
			other := s.fire(certEnds, "db", "db certificate")
			s.config(c.change)
			s.elapse(time.Hour, 15*time.Second)
			got := s.sent()
			slices.Sort(got)
			want(t, "messages", got, append([]string{"30s phone p3 db certificate"}, c.sent...))
			want(t, "timeline", s.timeline(incident), []string{c.trace})
			want(t, "rows", []string{s.scalar(s.db.Metrics, "SELECT count(*) FROM notification_outbox WHERE incident_id <> ?", other)}, []string{"1"})
		})
	}
}

func TestFR_NOTIF_05_L7_7_ARecoveryWaitingWhenTheRuleTurnsItOffIsNotSent(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.elapse(time.Minute, time.Second)
	s.recover(incident)
	s.config("UPDATE alert_rules SET notify_on_clear = 0 WHERE id = ?", hostOffline)
	s.elapse(time.Minute, time.Second)
	want(t, "messages", s.sent(), []string{"30s phone p5 web stopped reporting"})
	want(t, "timeline", s.timeline(incident), []string{"notified: Alert sent to phone",
		"note: Recovery not sent to phone: recovery messages are turned off for the rule"})
}

func TestFR_ALERT_06_D1_AHubThatDiesBetweenTheDatabasesSendsEachAlertOnce(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	s.channel("mail")
	s.metrics("CREATE TRIGGER refused BEFORE INSERT ON notification_outbox BEGIN SELECT RAISE(ABORT, 'full'); END")
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.elapse(time.Minute, time.Second)
	want(t, "nothing queued", s.queue(), nil)
	s.metrics("DROP TRIGGER refused")
	s.config("CREATE TRIGGER refused BEFORE UPDATE OF next_repeat_at ON incidents BEGIN SELECT RAISE(ABORT, 'full'); END")
	s.elapse(time.Minute, time.Second)
	s.config("DROP TRIGGER refused")
	s.elapse(time.Minute, time.Second)
	if got := s.sent(); len(got) != 2 {
		t.Fatal(got)
	}
	want(t, "rows", s.queue(), []string{"sent 1 -", "sent 1 -"})
	if s.next(incident) == "-" {
		t.Fatal("no reminder scheduled")
	}
}

func TestFR_ALERT_06_AnIncidentThatCannotBeWrittenHoldsNoOther(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	s.metrics("CREATE TRIGGER refused BEFORE INSERT ON notification_outbox WHEN new.payload_json LIKE '%poison%' BEGIN SELECT RAISE(ABORT, 'poison'); END")
	s.fire(hostOffline, "web", "poison")
	s.fire(hostOffline, "db", "db stopped reporting")
	s.elapse(time.Minute, time.Second)
	want(t, "messages", s.sent(), []string{"30s phone p5 db stopped reporting"})
}

func TestFR_ALERT_06_ASuppressedAlertIsNotQueuedUntilItIsNoMore(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	s.muted.all = true
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.elapse(time.Hour, 15*time.Second)
	want(t, "nothing queued", s.queue(), nil)
	s.muted.all = false
	s.elapse(time.Minute, 15*time.Second)
	want(t, "messages", s.sent(), []string{"1h0m30s phone p5 Still firing: web stopped reporting (maintenance ended)"})
	if body := s.net.received()[0].body; !strings.Contains(body, "Duration: 1h 0m") {
		t.Fatal("how long it has been firing", body)
	}
	s.muted.all = true
	s.elapse(9*time.Hour, 15*time.Second)
	s.recover(incident)
	s.elapse(time.Minute, time.Second)
	want(t, "messages", s.sent()[1:], nil)
}

func TestFR_NOTIF_04_L7_9_AHastenedMessageLeavesAtOnce(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	phone := s.channel("phone")
	s.net.status(500)
	s.fire(hostOffline, "web", "web stopped reporting")
	s.elapse(10*time.Minute, time.Second)
	s.net.status(200)
	if err := s.db.Metrics.Writer.Do(s.ctx, func(tx *sqlitex.Tx) error {
		return storemetrics.Hasten(s.ctx, tx, phone, s.clock.Now().Unix())
	}); err != nil {
		t.Fatal(err)
	}
	s.step()
	want(t, "messages", s.sent(), []string{"10m0s phone p5 web stopped reporting"})
}

func TestFR_ALERT_06_D5_AGroupedMessageThatFailsIsRetriedAsOne(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	s.net.status(500)
	s.fire(hostOffline, "web", "first")
	s.fire(diskFull, "web", "second")
	s.elapse(35*time.Second, time.Second)
	s.net.status(200)
	s.elapse(time.Minute, time.Second)
	want(t, "messages", s.sent(), []string{"40s phone p5 2 alerts on web: first"})
	want(t, "rows", s.queue(), []string{"sent 2 -", "sent 0 -"})
}

func TestFR_NOTIF_08_L7_4_ThirtyMessagesAMinuteCountsMessagesNotRows(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	for i := range 40 {
		s.fire(diskFull, "web", fmt.Sprintf("alert %d", i))
	}
	s.elapse(31*time.Second, time.Second)
	s.restart()
	s.wire()
	for i := range 29 {
		s.fire(hostOffline, fmt.Sprintf("host%d", i), "stopped reporting")
	}
	s.elapse(30*time.Second, time.Second)
	want(t, "messages", []string{fmt.Sprint(len(s.sent()))}, []string{"30"})
}

func TestFR_NOTIF_08_L7_4_AStormOfHostsIsSummedUpPastTheLimit(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	var incidents []string
	for i := range 45 {
		incidents = append(incidents, s.fire(hostOffline, fmt.Sprintf("host%d", i), fmt.Sprintf("host%d stopped reporting", i)))
	}
	s.elapse(3*time.Minute, time.Second)
	got := s.sent()
	if len(got) != 31 || got[30] != "1m30s phone p5 15 more alerts, open the dashboard" {
		t.Fatal(got)
	}
	want(t, "timeline", s.timeline(incidents[44]), []string{"notified: Alert included in a summary sent to phone"})
	summary := s.net.received()[30].body
	for i, id := range incidents[30:] {
		if part := fmt.Sprintf("\n\nhost%d stopped reporting\nHost: host%d\nhttps://hub.example/#/incidents/%s\n", i+30, i+30, id); !strings.Contains(summary, part) {
			t.Fatalf("no %q in\n%s", part, summary)
		}
	}
	if !strings.HasPrefix(summary, "Severity: critical\nhttps://hub.example/#/incidents\n") || strings.Count(summary, "- Open the provider console") != 1 {
		t.Fatal(summary)
	}
}

func TestFR_NOTIF_05_L7_8_TheMessageSaysWhatWhereAndHowBadAndLinksTheIncident(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	incident := s.fire(diskFull, "web", "web disk at 91.5%")
	s.config(`UPDATE incidents SET metric_key = 'disk', threshold = 90, observed_value = 91.46, runbook_snapshot = '- Delete old logs',
		lede = '/data on web is above 90% used.' WHERE id = ?`, incident)
	s.metrics("DELETE FROM notification_outbox")
	s.config("UPDATE incidents SET next_repeat_at = NULL")
	s.elapse(time.Minute, time.Second)
	s.recover(incident)
	s.elapse(time.Minute, time.Second)
	link := "https://hub.example/#/incidents/" + incident
	want(t, "bodies", []string{s.net.received()[0].body, s.net.received()[1].body}, []string{
		"Host: web\n/data on web is above 90% used.\nSeverity: warning\n" + link + "\n\nValue: 91.5% (threshold 90%)\n\n- Delete old logs",
		"Host: web\n" + link + "\n\nRecovered, the alert was open for 1m"})
}

func TestFR_NOTIF_05_ValuesCarryTheirUnit(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	for metric, line := range map[string]string{
		"cpu": "Value: 12% (threshold 14%)", "mem_available": "Value: 12% (threshold 14%)", "tls_days_left": "Value: 12 days left (threshold 14 days)",
		"uptime": "Value: 12s (threshold 14s)", "backup_age": "Value: 12h (threshold 14h)", "heartbeat": "",
	} {
		t.Run(metric, func(t *testing.T) {
			incident := s.fire(diskFull, "", metric)
			s.metrics("DELETE FROM notification_outbox")
			s.config("UPDATE incidents SET metric_key = ?, threshold = 14, observed_value = 12, next_repeat_at = NULL WHERE id = ?", metric, incident)
			s.d.Dispatch(s.ctx)
			got := s.scalar(s.db.Metrics, `SELECT trim(iif(payload_json ->> '$.alerts[0].value' IS NULL, '', 'Value: ' || (payload_json ->> '$.alerts[0].value')
				|| ' (threshold ' || (payload_json ->> '$.alerts[0].threshold') || ')')) FROM notification_outbox WHERE incident_id = ?`, incident)
			want(t, "value", []string{got}, []string{line})
		})
	}
}

func TestFR_ALERT_12_2_ARuleRaisedToWakeSendsAtTheHighestPriority(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	s.config("UPDATE alert_rules SET urgency = 'wake' WHERE id = ?", cpuBusy)
	s.fire(cpuBusy, "web", "web CPU at 99%")
	s.elapse(time.Minute, time.Second)
	want(t, "messages", s.sent(), []string{"30s phone p5 web CPU at 99%"})
}

func TestFR_ALERT_06_TheDispatcherRunsAsSoonAsItIsWoken(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	var told atomic.Int32
	s.d = dispatch.New(s.db, s.clock, s.muted, func() { told.Add(1) }, s.publish, discard)
	ctx, cancel := context.WithCancel(s.ctx)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		s.d.Run(ctx, clock.NewFake(testkit.Epoch))
	}()
	defer func() {
		cancel()
		<-stopped
	}()
	queued := func() string { return s.scalar(s.db.Metrics, "SELECT count(*) FROM notification_outbox") }
	for _, urgent := range []string{"1", "2"} {
		s.config(`INSERT INTO incidents (id, rule_id, rule_name, rule_kind, urgency, severity, dedup_key, subject_type, title, opened_at)
			VALUES (?1, ?2, 'Host offline', 'host_offline', 'wake', 'crit', ?1, 'hub', 'title', 0)`, s.newID(ids.Incident), hostOffline)
		s.d.Wake()
		for since := clock.Stopwatch(); queued() != urgent || strconv.Itoa(int(told.Load())) != urgent; time.Sleep(time.Millisecond) {
			if since() > 5*time.Second {
				t.Fatal("not queued, or the sender not told", queued(), told.Load())
			}
		}
	}
}

func TestFR_NOTIF_06_ARecoveryHeldBackByTheLimitStaysItsOwnMessage(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	phone := s.channel("phone")
	over := s.alert(phone)
	for range 29 {
		s.alert(phone)
	}
	s.step()
	s.resolve(over)
	later := s.incident("today")
	hosted := func(n *storemetrics.Notice) { n.GroupKey = "web" }
	s.enqueue(phone, over, "resolved", 0, hosted)
	s.enqueue(phone, later, "firing", 0, hosted)
	s.step()
	s.run(2*time.Minute, time.Second)
	got := s.net.received()
	if len(got) != 32 || got[30].priority != "3" || got[31].priority != "3" || !strings.HasPrefix(got[30].title, "Recovered: ") {
		t.Fatal(len(got), got[30:])
	}
}

func TestFR_HUB_04_D1_AChannelThatNeedsReentryLeavesATraceAndOneTurnedOffIsLeftOut(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	phone, off, lost := s.channel("phone"), s.channel("off"), s.channel("lost")
	s.config("UPDATE notification_channels SET enabled = 0 WHERE id = ?", off)
	s.config("UPDATE notification_channels SET needs_reentry = 1 WHERE id = ?", lost)
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.elapse(time.Minute, time.Second)
	want(t, "rows", s.rows(s.db.Metrics, "SELECT channel_id FROM notification_outbox"), []string{phone, lost})
	want(t, "timeline", s.timeline(incident), []string{"note: Alert not sent to lost: the channel needs its settings entered again",
		"notified: Alert sent to phone"})
}

func TestFR_ALERT_06_D2_AnIncidentReopenedBeforeItWasEverToldSendsNoFiring(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	s.muted.all = true
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.config("UPDATE incidents SET status = 'resolved', resolved_at = 1, resolve_reason = 'manual' WHERE id = ?", incident)
	s.reopenIncident(incident)
	s.muted.all = false
	s.elapse(time.Hour, 15*time.Second)
	want(t, "messages", s.sent(), []string{"30s phone p5 Still firing: web stopped reporting (maintenance ended)"})
	s.elapse(4*time.Hour, 15*time.Second)
	want(t, "messages", s.sent()[1:], []string{"4h1m0s phone p5 Still firing: web stopped reporting"})
}

func TestFR_ALERT_06_N3_AWakeMessageDoesNotPullATodayAlertPastOneStillWaiting(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	s.net.status(500)
	s.fire(diskFull, "db", "first today")
	s.elapse(31*time.Second, time.Second)
	s.net.status(200)
	s.fire(diskFull, "web", "second today")
	s.elapse(5*time.Second, time.Second)
	s.metrics("UPDATE notification_outbox SET next_attempt_at = next_attempt_at + 3600 WHERE attempts > 0")
	s.fire(hostOffline, "web", "wake")
	s.elapse(time.Minute, time.Second)
	want(t, "messages", s.sent(), []string{"1m6s phone p5 wake"})
}

func TestFR_ALERT_06_AReminderIsNeverSetOnAnIncidentThatIsNotOpen(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.ack(incident)
	s.config("UPDATE incidents SET next_repeat_at = NULL WHERE id = ?", incident)
	if err := s.db.Hostwatch.Writer.Do(s.ctx, func(tx *sqlitex.Tx) error {
		return storeconfig.ScheduleReminder(s.ctx, tx, incident, nil, new(int64(5)))
	}); err != nil {
		t.Fatal(err)
	}
	want(t, "reminder", []string{s.next(incident)}, []string{"-"})
	open := s.fire(hostOffline, "db", "db stopped reporting")
	s.config("UPDATE incidents SET next_repeat_at = ? WHERE id = ?", testkit.Epoch.Unix()+900, open)
	if err := s.db.Hostwatch.Writer.Do(s.ctx, func(tx *sqlitex.Tx) error {
		return storeconfig.ScheduleReminder(s.ctx, tx, open, new(int64(1)), new(int64(5)))
	}); err != nil {
		t.Fatal(err)
	}
	want(t, "a reminder set meanwhile", []string{s.next(open)}, []string{"900"})
}

func TestFR_NOTIF_05_ARecoveryAndAnAlertThatFailedTogetherAreRetriedApart(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	over := s.fire(diskFull, "web", "over")
	s.elapse(10*time.Minute, time.Second)
	s.net.status(500)
	s.recover(over)
	s.fire(hostOffline, "web", "new")
	s.elapse(31*time.Second, time.Second)
	s.net.status(200)
	s.elapse(time.Minute, time.Second)
	got := s.sent()[1:]
	slices.Sort(got)
	want(t, "messages", got, []string{"10m40s phone p3 Recovered: over", "10m40s phone p5 new"})
}

func TestFR_NOTIF_05_D4_ARecoveryWaitingWhenTheIncidentIsClosedByHandIsNotSent(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.elapse(time.Minute, time.Second)
	s.recover(incident)
	s.reopenIncident(incident)
	s.config("UPDATE incidents SET status = 'resolved', resolved_at = ?, resolve_reason = 'manual' WHERE id = ?", s.clock.Now().Unix(), incident)
	s.elapse(time.Minute, time.Second)
	want(t, "messages", s.sent(), []string{"30s phone p5 web stopped reporting"})
	want(t, "timeline", s.timeline(incident)[1:], []string{"reopened: Reopened", "note: Recovery not sent to phone: the incident was reopened"})
}

func TestFR_HUB_04_D4_ARecoveryAChannelCannotSendIsDroppedOnce(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	phone := s.channel("phone")
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.elapse(time.Minute, time.Second)
	s.config("UPDATE notification_channels SET needs_reentry = 1 WHERE id = ?", phone)
	s.config(`UPDATE incidents SET status = 'resolved', resolved_at = ?, resolve_reason = 'recovered', next_repeat_at = NULL
		WHERE id = ?`, s.clock.Now().Unix(), incident)
	s.clock.jump(-10 * time.Minute)
	s.elapse(time.Hour, 15*time.Second)
	got := s.timeline(incident)
	slices.Sort(got)
	want(t, "timeline", got, []string{"note: Recovery not sent to phone: the channel needs its settings entered again",
		"notified: Alert sent to phone"})
}

func TestFR_NOTIF_05_ARunbookSharedByTheAlertsOfAMessageIsWrittenOnce(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	s.fire(hostOffline, "web", "first")
	s.fire(hostOffline, "web", "second")
	s.elapse(time.Minute, time.Second)
	if body := s.net.received()[0].body; strings.Count(body, "- Open the provider console") != 1 {
		t.Fatal(body)
	}
}

func TestFR_NOTIF_06_MergedRecoveriesKeepTheUrgencyOfTheirRule(t *testing.T) {
	t.Parallel()
	got := notify.Together([]notify.Message{{Event: notify.Resolved, Urgency: "today"}, {Event: notify.Resolved, Urgency: "wake"}}, false)
	want(t, "urgency and event", []string{got.Urgency, string(got.Event)}, []string{"wake", "resolved"})
	mixed := notify.Together([]notify.Message{{Event: notify.Resolved, Urgency: "today"}, {Event: notify.Repeat, Urgency: "today"}}, true)
	want(t, "a summary with a recovery first", []string{mixed.Urgency, string(mixed.Event)}, []string{"today", "repeat"})
}

func TestFR_NOTIF_05_AReminderMergedWithANewAlertReadsAsNew(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	s.fire(hostOffline, "web", "old")
	s.elapse(4*time.Hour+30*time.Second, 15*time.Second)
	s.fire(diskFull, "web", "new")
	s.elapse(time.Minute, time.Second)
	want(t, "messages", s.sent()[1:], []string{"4h1m0s phone p5 2 alerts on web: old"})
	if body := s.net.received()[1].body; strings.Count(body, "Duration: ") != 1 || !strings.Contains(body, "old\nDuration: 4h 1m\n") {
		t.Fatal(body)
	}
}

func TestFR_ALERT_06_D5_ARecoverySentBeforeARestartStartsNoInterval(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	over := s.fire(diskFull, "web", "over")
	s.elapse(10*time.Minute, time.Second)
	s.recover(over)
	s.elapse(time.Minute, time.Second)
	s.restart()
	s.wire()
	s.fire(diskFull, "web", "new")
	s.elapse(time.Minute, time.Second)
	want(t, "messages", s.sent()[1:], []string{"10m30s phone p3 Recovered: over", "11m30s phone p3 new"})
}

func TestFR_NOTIF_08_V3_OneMessageCarriesAtMostAThousandAlerts(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	phone := s.channel("phone")
	incident := s.incident("today")
	s.metrics(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 1001)
		INSERT INTO notification_outbox (kind, incident_id, channel_id, group_key, payload_json, next_attempt_at, created_at)
		SELECT 'firing', ?, ?, 'web', '{"event":"firing","urgency":"today","title":"t"}', 0, 0 FROM n`, incident, phone)
	s.step()
	want(t, "rows", s.rows(s.db.Metrics, "SELECT state || count(*) FROM notification_outbox GROUP BY state ORDER BY 1"), []string{"pending1", "sent1000"})
}

func TestFR_ALERT_06_D6_AChecksAlertDoesNotWaitForAnUnrelatedCheck(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	s.fire(checkFails, "", "shop is failing")
	s.elapse(time.Minute, time.Second)
	s.fire(checkFails, "", "blog is failing")
	s.elapse(10*time.Minute, time.Second)
	want(t, "messages", s.sent(), []string{"30s phone p5 shop is failing", "1m30s phone p5 blog is failing"})
}

func (s *sender) watched(name string, successes int) string {
	s.t.Helper()
	id := ids.New(ids.Check, s.clock.Now())
	s.config("INSERT INTO checks (id, name, type, target) VALUES (?, ?, 'icmp', 'example.test')", id, name)
	s.metrics("INSERT INTO check_state (check_id, state_since, consecutive_successes) VALUES (?, 0, ?)", id, successes)
	return id
}

func TestFR_NOTIF_05_ThreeChecksFailingWhileNonePassesSayTheHubMayBeOffline(t *testing.T) {
	t.Parallel()
	const said = "All checks are failing. The hub's own connection may be down.\n\n"
	for name, c := range map[string]struct {
		failing, passing, paused int
		said                     bool
	}{
		"none passes":               {failing: 3, said: true},
		"only a paused one passes":  {failing: 3, paused: 1, said: true},
		"one passes":                {failing: 3, passing: 1},
		"a message about two only":  {failing: 2},
		"three of them in one host": {failing: 4, said: true},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSender(t)
			s.channel("phone")
			host := ""
			if name == "three of them in one host" {
				host = "web"
			}
			for range c.failing {
				check := s.watched("failing", 0)
				incident := s.fire(checkFails, host, "a check is failing")
				s.config("UPDATE incidents SET check_id = ? WHERE id = ?", check, incident)
			}
			for range c.passing {
				s.watched("fine", 2)
			}
			for range c.paused {
				s.config("UPDATE checks SET paused_at = 1 WHERE id = ?", s.watched("paused", 2))
			}
			s.elapse(time.Minute, time.Second)
			if body := s.net.received()[0].body; strings.HasPrefix(body, said) != c.said || !c.said && strings.Contains(body, "All checks") {
				t.Fatal(body)
			}
		})
	}
}

func TestFR_NOTIF_05_AlertsThatAreNotFailingChecksDoNotBlameTheHub(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	for range 3 {
		check := s.watched("expiring", 0)
		incident := s.fire(certEnds, "", "a certificate is expiring")
		s.config("UPDATE incidents SET check_id = ? WHERE id = ?", check, incident)
	}
	s.elapse(time.Minute, time.Second)
	if body := s.net.received()[0].body; strings.Contains(body, "hub's own connection") {
		t.Fatal(body)
	}
}

func TestFR_NOTIF_05_ACheckMessageSaysWhatFailedUnderTheHostWithoutThePathOfItsTarget(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ host, lede, said, under string }{
		"a url on a host": {"web", "https://shop.example.com:8443/hooks/TESTTESTTEST: unexpected status 503, 2 checks in a row.",
			"shop.example.com:8443: unexpected status 503, 2 checks in a row.", "Host: web\n"},
		"a url without a port": {"", "http://blog.example.com/health: no answer in time, 2 checks in a row.",
			"blog.example.com: no answer in time, 2 checks in a row.", "\n\n"},
		"a port": {"", "db.example.net:5432: the connection was refused, 2 checks in a row.",
			"db.example.net:5432: the connection was refused, 2 checks in a row.", "\n\n"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSender(t)
			s.channel("phone")
			incident := s.fire(checkFails, c.host, "shop is failing")
			s.config("UPDATE incidents SET lede = ?, next_repeat_at = NULL WHERE id = ?", c.lede, incident)
			s.metrics("DELETE FROM notification_outbox")
			s.elapse(4*time.Hour+2*time.Minute, 15*time.Second)
			s.recover(incident)
			s.elapse(time.Minute, time.Second)
			got := s.net.received()
			if len(got) != 3 {
				t.Fatal(got)
			}
			for _, m := range got[:2] {
				if !strings.Contains(m.body, c.under+c.said) || strings.Contains(m.body, "TESTTEST") || strings.Contains(m.body, "/health") {
					t.Fatal(m.body)
				}
				c.said = strings.Replace(c.said, ", 2 checks in a row.", ".", 1)
			}
			if body := got[1].body; strings.Contains(body, "in a row") {
				t.Fatal("a reminder repeats the count of the first alert", body)
			}
			if body := got[2].body; strings.Contains(body, "in a row") {
				t.Fatal(body)
			}
		})
	}
}

func TestFR_NOTIF_05_EachCheckOfAMergedMessageKeepsItsOwnSentence(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	for _, target := range []string{"a.example.net:22", "b.example.net:25"} {
		incident := s.fire(checkFails, "web", target+" is failing")
		s.config("UPDATE incidents SET lede = ? WHERE id = ?", target+": the connection was refused, 2 checks in a row.", incident)
	}
	s.metrics("DELETE FROM notification_outbox")
	s.config("UPDATE incidents SET next_repeat_at = NULL")
	s.elapse(time.Minute, time.Second)
	body := s.net.received()[0].body
	for _, part := range []string{"a.example.net:22 is failing\na.example.net:22: the connection was refused, 2 checks in a row.\n",
		"b.example.net:25 is failing\nb.example.net:25: the connection was refused, 2 checks in a row.\n"} {
		if !strings.Contains(body, part) {
			t.Fatalf("no %q in\n%s", part, body)
		}
	}
}

func TestFR_NOTIF_05_ARecoveryNamesWhatRecoveredWithoutTheNumberItOpenedWith(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ metric, host, check, opened, recovered string }{
		{"disk", "web-00", "", "web-00 disk at 97%", "web-00 disk"},
		{"cpu", "web-00", "", "web-00 CPU at 99%", "web-00 CPU"},
		{"mem_available", "web-00", "", "web-00 has 4% memory available", "web-00 memory"},
		{"tls_days_left", "web-00", "shop", "shop certificate expiring, days left: 3", "shop certificate"},
		{"tls_days_left", "", "blog", "blog certificate expired, days ago: 2", "blog certificate"},
		{"heartbeat", "web-00", "", "web-00 stopped reporting", "web-00 stopped reporting"},
		{"check_latency_ms", "", "api", "api is failing", "api is failing"},
		{"uptime", "web-00", "", "web-00 rebooted", "web-00 rebooted"},
		{"backup_age", "", "", "Backups are stale", "Backups are stale"},
	} {
		t.Run(c.opened, func(t *testing.T) {
			s := newSender(t)
			s.channel("phone")
			incident := s.fire(diskFull, c.host, c.opened)
			s.config(`UPDATE incidents SET metric_key = ?, check_name = nullif(?, ''), threshold = 14, observed_value = 12 WHERE id = ?`,
				c.metric, c.check, incident)
			s.elapse(time.Minute, time.Second)
			s.recover(incident)
			s.elapse(time.Minute, time.Second)
			got := s.net.received()
			if len(got) != 2 || got[1].title != "Recovered: "+c.recovered || strings.Contains(got[1].body, "threshold") ||
				strings.Contains(got[1].body, "Value") {
				t.Fatal(got)
			}
		})
	}
}
