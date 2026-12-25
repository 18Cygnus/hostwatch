package notify_test

import (
	"testing"
	"time"
)

func TestFR_HUB_14_B4_02_OneDeadChannelDoesNotStopTheBeatOfTheSender(t *testing.T) {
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
