package notify_test

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/testkit"
)

func (s *sender) remindEvery(seconds int) {
	s.config("UPDATE alert_rules SET remind_every_seconds = ? WHERE id = ?", seconds, hostOffline)
}

func (s *sender) arrivals() (out []time.Duration) {
	for _, p := range s.net.received() {
		if p.status == 200 {
			out = append(out, p.at)
		}
	}
	return out
}

func TestFR_ALERT_06_D3_AChangedIntervalMovesOnlyTheNextReminder(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		from, to      int
		before, after string
	}{
		"4 h to 30 min":   {14400, 1800, "[30s]", "[2h30m30s 3h1m0s 3h31m30s]"},
		"30 min to 4 h":   {1800, 14400, "[30s 31m0s 1h1m30s 1h32m0s]", "[]"},
		"30 min to never": {1800, 0, "[30s 31m0s 1h1m30s 1h32m0s]", "[]"},
		"never to 30 min": {0, 1800, "[30s]", "[2h30m30s 3h1m0s 3h31m30s]"},
		"4 h to never":    {14400, 0, "[30s]", "[]"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSender(t)
			s.channel("phone")
			s.remindEvery(c.from)
			s.fire(hostOffline, "web", "web stopped reporting")
			s.elapse(2*time.Hour, 15*time.Second)
			early := s.arrivals()
			want(t, "before the change", []string{fmt.Sprint(early)}, []string{c.before})
			s.remindEvery(c.to)
			s.elapse(100*time.Minute, 15*time.Second)
			want(t, "after the change", []string{fmt.Sprint(s.arrivals()[len(early):])}, []string{c.after})
			if c.to == 14400 {
				s.elapse(2*time.Hour, 15*time.Second)
				want(t, "four hours after the last one", []string{fmt.Sprint(s.arrivals()[len(early):])}, []string{"[5h32m30s]"})
			}
		})
	}
}

func TestFR_ALERT_06_D3_L7_7_AWaitingReminderIsNotSentOnceTheRuleStopsRepeating(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	s.remindEvery(1800)
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.elapse(time.Minute, time.Second)
	s.net.status(500)
	s.elapse(31*time.Minute, time.Second)
	s.remindEvery(0)
	s.net.status(200)
	s.elapse(2*time.Hour, 15*time.Second)
	want(t, "messages", s.sent(), []string{"30s phone p5 web stopped reporting"})
	trace := s.timeline(incident)
	want(t, "last in the timeline", trace[len(trace)-1:], []string{"note: Reminder not sent to phone: reminders are turned off for the rule"})
}

func TestFR_ALERT_06_D3_AShorterIntervalQueuesNoSecondReminderBesideAWaitingOne(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	s.fire(hostOffline, "web", "web stopped reporting")
	s.elapse(time.Minute, time.Second)
	s.net.status(500)
	s.elapse(4*time.Hour, 15*time.Second)
	s.remindEvery(1800)
	for range 40 {
		s.elapse(time.Minute, 15*time.Second)
		if queued := s.scalar(s.db.Metrics, "SELECT count(*) FROM notification_outbox WHERE state = 'pending'"); queued != "1" {
			t.Fatal(queued, s.queue())
		}
	}
	s.net.status(200)
	s.elapse(31*time.Minute, 15*time.Second)
	if got := s.arrivals(); len(got) != 2 || got[1] < 4*time.Hour+41*time.Minute {
		t.Fatal(got)
	}
}

func TestFR_ALERT_06_D5_L7_4_FiftyWakeIncidentsOvernightRemindingEveryThirtyMinutes(t *testing.T) {
	t.Parallel()
	const night = 8 * time.Hour
	for name, c := range map[string]struct {
		hosts int
		apart time.Duration
	}{
		"ten hosts, all at once":          {10, 0},
		"thirty hosts, all at once":       {30, 0},
		"fifty hosts, all at once":        {50, 0},
		"ten hosts, six minutes per host": {10, 36 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSender(t)
			s.channel("phone")
			s.remindEvery(1800)
			for i := range 50 {
				s.fire(hostOffline, fmt.Sprintf("host%d", i%c.hosts), fmt.Sprintf("alert %d", i))
				if c.apart > 0 {
					s.elapse(c.apart, time.Second)
				}
			}
			s.elapse(night-s.clock.Elapsed(), 15*time.Second)
			got := s.arrivals()
			if c.hosts == 10 && len(s.repeats()) > 160 {
				t.Error("more than one reminder per host per half hour:", len(s.repeats()))
			}
			busiest := 0
			for i, at := range got {
				in := slices.IndexFunc(got[i:], func(later time.Duration) bool { return later-at >= time.Minute })
				if in < 0 {
					in = len(got) - i
				}
				busiest = max(busiest, in)
			}
			t.Log(name, "messages", len(got), "busiest minute", busiest)
			if busiest > 30 {
				t.Error("over the limit of 30 a minute:", busiest)
			}
		})
	}
}

func (s *sender) repeats() (out []string) {
	for _, p := range s.net.received() {
		if p.status == 200 && strings.HasPrefix(p.title, "Still firing: ") {
			out = append(out, fmt.Sprintf("%s %s %s", p.at, p.to, strings.TrimPrefix(p.title, "Still firing: ")))
		}
	}
	return out
}

func (s *sender) queuedReminders(incident string) string {
	return s.scalar(s.db.Metrics, "SELECT count(*) FROM notification_outbox WHERE incident_id = ? AND kind = 'repeat'", incident)
}

func (s *sender) onlyFor(rule, channel string) {
	s.config("DELETE FROM alert_rule_channels WHERE channel_id = ?1 AND rule_id <> ?2", s.channel(channel), rule)
}

func (s *sender) apart(rule, host, title string, then time.Duration) string {
	id := s.fire(rule, host, title)
	s.elapse(then, 15*time.Second)
	return id
}

func TestFR_ALERT_06_D3_D5_ADueReminderNamesTheOtherAlertsOfItsHost(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	s.remindEvery(1800)
	first := s.apart(hostOffline, "web", "one", 6*time.Minute)
	second := s.apart(hostOffline, "web", "two", 6*time.Minute)
	s.elapse(time.Hour, 15*time.Second)
	want(t, "reminders", s.repeats(), []string{"31m0s phone 2 alerts on web: one", "1h1m30s phone 2 alerts on web: one"})
	want(t, "next", []string{s.next(first), s.next(second)}, []string{"5490", "5490"})
	want(t, "timeline", s.timeline(second), []string{"notified: Alert sent to phone",
		"repeated: Reminder sent to phone", "repeated: Reminder sent to phone"})
}

func TestFR_ALERT_06_D3_D5_EachNamedAlertStartsItsOwnIntervalAgain(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	s.remindEvery(1800)
	s.config("UPDATE alert_rules SET urgency = 'wake', remind_every_seconds = 14400 WHERE id = ?", diskFull)
	slow := s.apart(diskFull, "web", "disk", 6*time.Minute)
	s.apart(hostOffline, "web", "gone", 31*time.Minute)
	want(t, "reminders", s.repeats(), []string{"37m0s phone 2 alerts on web: gone"})
	want(t, "four hours after it was named", []string{s.next(slow)}, []string{"16620"})
}

func TestFR_ALERT_06_D3_AnAlertNamedInAMessageThatNeverArrivedKeepsItsOwnTime(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	s.remindEvery(1800)
	s.config("UPDATE alert_rules SET urgency = 'wake', remind_every_seconds = 14400 WHERE id = ?", diskFull)
	slow := s.apart(diskFull, "web", "disk", 150*time.Minute)
	fast := s.apart(hostOffline, "web", "gone", 20*time.Minute)
	s.net.status(500)
	s.elapse(50*time.Minute, 15*time.Second)
	want(t, "reminders queued", []string{s.queuedReminders(slow)}, []string{"1"})
	s.recover(fast)
	s.elapse(5*time.Minute, 15*time.Second)
	s.net.status(200)
	s.elapse(5*time.Hour, 15*time.Second)
	want(t, "reminders", s.repeats(), []string{"4h1m0s phone disk", "8h1m30s phone disk"})
}

func TestFR_ALERT_06_D3_AnAlertNamedInAMessageThatWasDroppedKeepsItsOwnTime(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	phone := s.channel("phone")
	s.remindEvery(1800)
	s.config("UPDATE alert_rules SET urgency = 'wake', remind_every_seconds = 14400 WHERE id = ?", diskFull)
	slow := s.apart(diskFull, "web", "disk", 150*time.Minute)
	fast := s.apart(hostOffline, "web", "gone", 20*time.Minute)
	s.net.status(500)
	s.elapse(15*time.Minute, 15*time.Second)
	want(t, "reminders queued", []string{s.queuedReminders(slow)}, []string{"1"})
	s.config("DELETE FROM notification_channels WHERE id = ?", phone)
	s.elapse(time.Minute, 15*time.Second)
	s.channel("new phone")
	s.net.status(200)
	s.recover(fast)
	s.elapse(6*time.Hour, 15*time.Second)
	want(t, "reminders", s.repeats(), []string{"4h1m0s new phone disk", "8h1m30s new phone disk"})
}

func TestFR_ALERT_06_D3_L6_7_AClockSetBackCountsNoReminderOfTheTimeThatComesAgain(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	s.remindEvery(1800)
	s.config("UPDATE alert_rules SET urgency = 'wake', remind_every_seconds = 900 WHERE id = ?", certEnds)
	s.apart(hostOffline, "web", "gone", time.Minute)
	other := s.apart(certEnds, "web", "cert", 6*time.Hour)
	s.ack(other)
	s.clock.jump(-6 * time.Hour)
	before, back := len(s.arrivals()), s.clock.Elapsed()
	for s.clock.Elapsed() < back+40*time.Minute {
		s.clock.Advance(15 * time.Second)
		s.dispatch()
	}
	if got := s.arrivals()[before:]; len(got) != 1 {
		t.Fatal("reminders in the 40 minutes after the clock went back:", got)
	}
}

func TestFR_ALERT_06_D3_AnAlertThatFallsDueWhileItsMessageIsRetriedWaitsOnlyForThatMessage(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	s.remindEvery(1800)
	s.config("UPDATE alert_rules SET urgency = 'wake', remind_every_seconds = 14400 WHERE id = ?", diskFull)
	s.apart(diskFull, "web", "disk", 190*time.Minute)
	fast := s.apart(hostOffline, "web", "gone", 20*time.Minute)
	s.net.status(500)
	s.elapse(15*time.Minute, 15*time.Second)
	s.recover(fast)
	s.elapse(41*time.Minute, 15*time.Second)
	s.net.status(200)
	s.elapse(time.Hour, 15*time.Second)
	want(t, "reminders", s.repeats(), []string{"4h26m15s phone disk"})
}

func TestFR_ALERT_06_D3_D7_ARefusedReminderIsNotQueuedAgainWhenItsScheduleCannotBeWritten(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	s.remindEvery(1800)
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.elapse(time.Minute, time.Second)
	s.net.status(404)
	s.config(refuseWrite("UPDATE OF next_repeat_at ON incidents"))
	s.elapse(35*time.Minute, 15*time.Second)
	want(t, "reminders queued", []string{s.queuedReminders(incident)}, []string{"1"})
}

func TestFR_ALERT_06_D3_D8_AnAlertIsNotNamedWhileOneOfItsChannelsWouldMissIt(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	mail := s.channel("mail")
	s.remindEvery(1800)
	due := s.apart(hostOffline, "web", "due", time.Minute)
	s.enqueue(mail, due, "repeat", 2*time.Hour)
	s.elapse(5*time.Minute, 15*time.Second)
	other := s.apart(hostOffline, "web", "other", time.Minute)
	s.elapse(26*time.Minute, 15*time.Second)
	want(t, "queued", []string{s.queuedReminders(due), s.queuedReminders(other)}, []string{"2", "0"})
}

func TestFR_ALERT_06_D3_ADueAlertThatStillWaitsNamesNobody(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	phone := s.channel("phone")
	s.remindEvery(1800)
	due := s.apart(hostOffline, "web", "due", time.Minute)
	s.enqueue(phone, due, "repeat", 2*time.Hour)
	s.elapse(6*time.Minute, 15*time.Second)
	s.apart(hostOffline, "web", "other", 32*time.Minute)
	want(t, "the other keeps its own time", s.repeats(), []string{"38m0s phone other"})
}

func TestFR_ALERT_06_D3_AnAlertIsQueuedOnceWhenTwoRemindersFallDueTogether(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	s.remindEvery(1800)
	s.config("UPDATE alert_rules SET urgency = 'wake', remind_every_seconds = 1800 WHERE id = ?", certEnds)
	s.onlyFor(certEnds, "mail")
	first := s.fire(hostOffline, "web", "one")
	second := s.fire(certEnds, "web", "two")
	named := s.apart(hostOffline, "web", "three", 6*time.Minute)
	s.config("UPDATE incidents SET next_repeat_at = ? WHERE id = ?", testkit.Epoch.Unix()+7200, named)
	s.elapse(27*time.Minute, 15*time.Second)
	for _, id := range []string{first, second, named} {
		if got := s.queuedReminders(id); (id == second && got != "2") || (id != second && got != "1") {
			t.Error(id, "queued", got, s.repeats())
		}
	}
}

func TestFR_ALERT_06_D3_ANamedAlertGetsNoSecondReminderBesideAWaitingOne(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	phone := s.channel("phone")
	s.remindEvery(1800)
	s.apart(hostOffline, "web", "due", 6*time.Minute)
	waiting := s.apart(hostOffline, "web", "waiting", time.Minute)
	s.enqueue(phone, waiting, "repeat", 2*time.Hour)
	s.elapse(26*time.Minute, 15*time.Second)
	want(t, "queued", []string{s.queuedReminders(waiting)}, []string{"1"})
}

func TestFR_ALERT_06_D2_D3_ADueReminderLeavesOutWhatMustStayOut(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		rule, host string
		arrange    func(s *sender, incident string)
	}{
		"acknowledged":    {hostOffline, "web", func(s *sender, i string) { s.ack(i) }},
		"another urgency": {diskFull, "web", nil},
		"another host":    {hostOffline, "db", nil},
		"no interval": {checkFails, "web", func(s *sender, _ string) {
			s.config("UPDATE alert_rules SET remind_every_seconds = 0 WHERE id = ?", checkFails)
		}},
		"never told": {hostOffline, "web", func(s *sender, i string) {
			s.config("UPDATE incidents SET last_notified_at = NULL, notify_count = 0 WHERE id = ?", i)
		}},
		"muted":    {hostOffline, "web", func(s *sender, i string) { s.muted.only = i }},
		"resolved": {hostOffline, "web", func(s *sender, i string) { s.recover(i) }},
		"one channel more": {certEnds, "web", func(s *sender, _ string) {
			s.config("UPDATE alert_rules SET urgency = 'wake' WHERE id = ?", certEnds)
			s.onlyFor(certEnds, "mail")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSender(t)
			s.channel("phone")
			s.remindEvery(1800)
			s.apart(hostOffline, "web", "due", 6*time.Minute)
			other := s.apart(c.rule, c.host, "other", 6*time.Minute)
			if c.arrange != nil {
				c.arrange(s, other)
			}
			s.elapse(20*time.Minute, 15*time.Second)
			want(t, "reminders", s.repeats(), []string{"31m0s phone due"})
			want(t, "reminders queued for the other", []string{s.queuedReminders(other)}, []string{"0"})
		})
	}
}

func TestFR_ALERT_06_D3_D8_AnAlertWithOneChannelMoreNamesTheRestAndTheyFallInStep(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	s.remindEvery(1800)
	s.apart(hostOffline, "web", "one", 6*time.Minute)
	s.config("UPDATE alert_rules SET urgency = 'wake', remind_every_seconds = 1800 WHERE id = ?", certEnds)
	s.onlyFor(certEnds, "mail")
	s.apart(certEnds, "web", "two", 6*time.Minute)
	s.elapse(80*time.Minute, 15*time.Second)
	got := s.repeats()
	slices.Sort(got)
	want(t, "reminders", got, []string{
		"1h7m30s mail two", "1h7m30s phone 2 alerts on web: one",
		"31m0s phone one",
		"37m0s mail two", "37m0s phone 2 alerts on web: two",
	})
}

func TestFR_ALERT_06_D5_ADueReminderOfACheckWithNoHostNamesTheOthers(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	s.channel("phone")
	s.config("UPDATE alert_rules SET remind_every_seconds = 1800 WHERE id = ?", checkFails)
	s.apart(checkFails, "", "site", 6*time.Minute)
	s.apart(checkFails, "", "api", 6*time.Minute)
	s.elapse(20*time.Minute, 15*time.Second)
	want(t, "reminders", s.repeats(), []string{"31m0s phone 2 alerts: site"})
}

const remindDir = "HW_REMIND_CHILD_DIR"

func TestN2_ChildThatReminds(t *testing.T) {
	t.Parallel()
	dir := os.Getenv(remindDir)
	if dir == "" {
		t.Skip("only as a child of the kill test")
	}
	s := &sender{queueWorld: openQueueWorld(t, dir), muted: &quiet{}, cover: &quiet{}}
	s.wire()
	s.d.Dispatch(s.ctx)
}

func TestFR_ALERT_06_D1_D3_AHubKilledWhileNamingTheOthersRemindsOfEachOnce(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		hostwatch bool
		trigger   string
	}{
		"inside the queue insert of a named alert":    {false, "AFTER INSERT ON notification_outbox WHEN new.incident_id = '%[2]s'"},
		"one named, the other not yet queued":         {false, "BEFORE INSERT ON notification_outbox WHEN new.incident_id = '%[3]s'"},
		"all queued, the due one not yet rescheduled": {true, "BEFORE UPDATE OF next_repeat_at ON incidents WHEN old.id = '%[1]s'"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			w := openQueueWorld(t, dir)
			phone := w.channel("phone")
			ids := []any{w.incident("wake"), "", ""}
			for i := 1; i < 3; i++ {
				w.clock.Advance(time.Second)
				ids[i] = w.incident("wake")
			}
			w.config("UPDATE alert_rules SET remind_every_seconds = 1800")
			now := testkit.Epoch.Unix()
			w.config("UPDATE incidents SET opened_at = ?, notify_count = 1, last_notified_at = ?, next_repeat_at = ?", now-1800, now-1800, now)
			w.config("UPDATE incidents SET next_repeat_at = ? WHERE id <> ?", now+600, ids[0])
			trigger := fmt.Sprintf("CREATE TRIGGER die "+c.trigger+" BEGIN SELECT hw_die(); END", ids...)
			file := w.db.Metrics
			if c.hostwatch {
				file = w.db.Hostwatch
			}
			w.exec(file, trigger)
			if err := w.db.Close(); err != nil {
				t.Fatal(err)
			}

			child := exec.Command(os.Args[0], "-test.run=^TestN2_ChildThatReminds$", "-test.count=1")
			child.Env = append(os.Environ(), remindDir+"="+dir, outboxChild+"="+dir)
			out, err := child.CombinedOutput()
			if child.ProcessState.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
				t.Fatal("the child was not killed: ", err, string(out))
			}

			s := &sender{queueWorld: openQueueWorld(t, dir), muted: &quiet{}, cover: &quiet{}}
			file = s.db.Metrics
			if c.hostwatch {
				file = s.db.Hostwatch
			}
			s.exec(file, "DROP TRIGGER die")
			s.wire()
			s.elapse(9*time.Minute, time.Second)
			for _, id := range ids {
				if got := s.scalar(s.db.Metrics, "SELECT count(*) FROM notification_outbox WHERE incident_id = ? AND channel_id = ?", id, phone); got > "1" {
					t.Error("reminded", got, "times:", id)
				}
			}
			if got := s.arrivals(); len(got) != 1 {
				t.Error("messages", got)
			}
			s.elapse(22*time.Minute, time.Second)
			for _, id := range ids {
				if got := s.scalar(s.db.Metrics, "SELECT count(*) FROM notification_outbox WHERE incident_id = ? AND channel_id = ?", id, phone); got == "0" {
					t.Error("never reminded:", id)
				}
			}
			if got := s.arrivals(); len(got) != 2 {
				t.Error("messages in half an hour", got)
			}
		})
	}
}
