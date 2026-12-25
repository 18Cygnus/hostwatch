package clock

import (
	"strings"
	"testing"
	"time"
)

func TestRealKeepsMonotonicReading(t *testing.T) {
	if !strings.Contains((Real{}).Now().String(), "m=") {
		t.Fatal("Real.Now() lost the monotonic reading")
	}
}

func TestNFR_18_FakeClockAdvances(t *testing.T) {
	start := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	f := NewFake(start)
	if !f.Now().Equal(start) {
		t.Fatalf("Now() = %v, want %v", f.Now(), start)
	}
	f.Advance(90 * time.Second)
	if got, want := f.Now(), start.Add(90*time.Second); !got.Equal(want) {
		t.Fatalf("after Advance: %v, want %v", got, want)
	}
}

func TestClocksSatisfyInterface(t *testing.T) {
	var _ Clock = Real{}
	var _ Clock = &Fake{}
	var _ Timers = &Fake{}
}

func TestNFR_18_H6_FakeTimersFireWhenTheFakeTimePassesThem(t *testing.T) {
	f := NewFake(time.Unix(1000, 0))
	soon, late, now := f.After(2*time.Second), f.After(time.Minute), f.After(-time.Second)
	fired := func(c <-chan time.Time) bool {
		select {
		case <-c:
			return true
		default:
			return false
		}
	}
	if !fired(now) || fired(soon) {
		t.Fatal("a due timer fires at once, a future one does not")
	}
	f.Advance(time.Second)
	if fired(soon) {
		t.Fatal("too early")
	}
	f.Advance(time.Second)
	if !fired(soon) || fired(late) || f.Elapsed() != 2*time.Second {
		t.Fatal("elapsed", f.Elapsed())
	}
	f.Advance(-time.Hour)
	if fired(late) || f.Elapsed() != 2*time.Second || !f.Now().Equal(time.Unix(1002-3600, 0)) {
		t.Fatal("a wall clock set back moves no timer", f.Elapsed(), f.Now())
	}
	f.Advance(time.Minute)
	if !fired(late) {
		t.Fatal("the late timer did not fire")
	}
}

func TestNFR_18_L2_AJumpMovesTheWallClockAlone(t *testing.T) {
	f := NewFake(time.Unix(1000, 0))
	due := f.After(time.Second)
	f.Jump(time.Hour)
	select {
	case <-due:
		t.Fatal("a jump fired a timer")
	default:
	}
	if !f.Now().Equal(time.Unix(4600, 0)) || f.Elapsed() != 0 {
		t.Fatal(f.Now(), f.Elapsed())
	}
	f.Jump(-2 * time.Hour)
	if !f.Now().Equal(time.Unix(-2600, 0)) || f.Elapsed() != 0 {
		t.Fatal(f.Now(), f.Elapsed())
	}
}
