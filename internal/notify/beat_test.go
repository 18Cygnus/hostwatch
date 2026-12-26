package notify_test

import (
	"testing"
	"time"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
)

func TestFR_HUB_14_B4_02_OneDeadChannelDoesNotStopTheBeatOfTheSender(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	beats := 0
	w.out.Beat = func() { beats++ }
	w.step()
	if beats == 0 {
		t.Fatal("an empty queue is not stuck")
	}
	w.net.status(503)
	w.alert(w.channel("phone"))
	beats = 0
	w.run(5*time.Minute, 10*time.Second)
	if beats < 31 {
		t.Fatal("a dead channel stopped the beat: ", beats)
	}
}

func TestFR_HUB_14_B4_02_ASendThatNeverReturnsStopsTheBeat(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	beats := 0
	w.out.Beat = func() { beats++ }
	release := make(chan struct{})
	w.net.answers(func(string) (int, string) {
		<-release
		return 200, ""
	})
	w.alert(w.channel("phone"))
	w.out.Pass(w.ctx, w.clock.Elapsed())
	w.clock.Advance(20 * time.Second)
	beats = 0
	w.out.Pass(w.ctx, w.clock.Elapsed())
	if beats != 1 {
		t.Fatal("20 seconds is not yet stuck: ", beats)
	}
	w.clock.Advance(time.Second)
	beats = 0
	w.out.Pass(w.ctx, w.clock.Elapsed())
	if beats != 0 {
		t.Fatal("a beat although a send hangs")
	}
	close(release)
	w.out.Finish(w.ctx, w.clock.Elapsed())
	w.out.Pass(w.ctx, w.clock.Elapsed())
	if beats != 1 {
		t.Fatal("the send returned: ", beats)
	}
}

func TestFR_HUB_14_ASenderThatCannotReadOrRecordDoesNotBeat(t *testing.T) {
	t.Parallel()
	for name, damage := range map[string]func(*queueWorld){
		"queue unreadable": func(w *queueWorld) { w.metrics("ALTER TABLE notification_outbox RENAME TO broken") },
		"settings unreadable": func(w *queueWorld) {
			w.config("ALTER TABLE notification_channels RENAME COLUMN enabled TO broken")
		},
		"result not recorded": func(w *queueWorld) {
			w.config("CREATE TRIGGER full BEFORE UPDATE ON notification_channels BEGIN SELECT RAISE(ABORT, 'database or disk is full'); END")
		},
	} {
		w := newQueueWorld(t)
		w.alert(w.channel("phone"))
		damage(w)
		beats := 0
		w.out.Beat = func() { beats++ }
		w.step()
		beats = 0
		w.advance(time.Second)
		if beats != 0 {
			t.Error(name, ": ", beats)
		}
	}
}

func TestFR_HUB_14_TheDispatcherBeatsOnlyWhenEveryIncidentWasDecided(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	beats := 0
	s.d.Beat = func() { beats++ }
	s.d.Dispatch(s.ctx)
	if beats != 1 {
		t.Fatal(beats)
	}
	s.channel("phone")
	s.metrics("CREATE TRIGGER full BEFORE INSERT ON notification_outbox BEGIN SELECT RAISE(ABORT, 'database or disk is full'); END")
	s.fire(diskFull, "web-1", "Disk full")
	beats = 0
	s.d.Dispatch(s.ctx)
	if beats != 0 {
		t.Fatal("a beat although an alert cannot be queued")
	}
	s.metrics("DROP TRIGGER full")
	s.d.Dispatch(s.ctx)
	if beats != 1 {
		t.Fatal(beats)
	}
	s.metrics("ALTER TABLE notification_outbox RENAME TO broken")
	beats = 0
	s.d.Dispatch(s.ctx)
	if beats != 0 {
		t.Fatal("a beat although the queue cannot be read")
	}
}

func TestFR_HUB_14_FR_ALERT_06_AReminderThatCannotNameTheOtherAlertsOfAHostIsNotABeat(t *testing.T) {
	t.Parallel()
	s := newSender(t)
	beats := 0
	s.d.Beat = func() { beats++ }
	s.channel("phone")
	first := s.fire(diskFull, "web-1", "Disk full")
	s.elapse(10*time.Minute, time.Second)
	second := s.fire(diskFull, "web-1", "Disk also full")
	s.elapse(time.Minute, time.Second)
	s.metrics("CREATE TRIGGER full BEFORE INSERT ON notification_outbox WHEN NEW.kind = 'repeat' AND NEW.incident_id = '" + second +
		"' BEGIN SELECT RAISE(ABORT, 'database or disk is full'); END")
	reminded := func() bool {
		return s.scalar(s.db.Metrics, "SELECT count(*) FROM notification_outbox WHERE kind = 'repeat' AND incident_id = ?", first) != "0"
	}
	for range 24 * 60 * 4 {
		s.clock.Advance(15 * time.Second)
		before := beats
		s.d.Dispatch(s.ctx)
		if reminded() {
			if beats != before {
				t.Fatal("a beat although the reminder could not name the other alert")
			}
			return
		}
		s.step()
	}
	t.Fatal("no reminder was due")
}

func TestFR_HUB_14_FR_ALERT_08_AMutedAlertIsNotAFailureToSend(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	decided, sent := 0, 0
	s.d.Beat, s.out.Beat = func() { decided++ }, func() { sent++ }
	s.d.Firing = func(string) bool { return false }
	queued := s.fire(hostOffline, "web", "queued when the mute begins")
	s.silence(time.Minute, storeconfig.Silence{IncidentID: queued})
	s.silence(time.Minute, storeconfig.Silence{HostID: s.host("db")})
	s.fire(hostOffline, "db", "muted from the start")
	for minute := range 5 {
		decided, sent = 0, 0
		s.d.Dispatch(s.ctx)
		s.step()
		if decided != 1 || sent == 0 {
			t.Fatal("minute", minute, "the dispatcher beat", decided, "and the sender", sent)
		}
		s.clock.Advance(time.Minute)
	}
	want(t, "nothing left the hub", s.sent(), nil)
}
