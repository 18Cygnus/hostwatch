package notify_test

import (
	"fmt"
	"slices"
	"testing"
	"time"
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
			busiest := 0
			for i, at := range got {
				in := slices.IndexFunc(got[i:], func(later time.Duration) bool { return later-at >= time.Minute })
				if in < 0 {
					in = len(got) - i
				}
				busiest = max(busiest, in)
			}
			t.Log(name, "messages", len(got), "busiest minute", busiest)
		})
	}
}
