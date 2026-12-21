package clock

import (
	"testing"
	"time"
)

func TestFR_HUB_13_RealClockIsUTC(t *testing.T) {
	if loc := (Real{}).Now().Location(); loc != time.UTC {
		t.Fatalf("location %v, want UTC", loc)
	}
}

func TestNFR_18_FakeClockAdvances(t *testing.T) {
	start := time.Date(2027, 1, 2, 3, 4, 5, 0, time.FixedZone("x", 7*3600))
	f := NewFake(start)
	if !f.Now().Equal(start) || f.Now().Location() != time.UTC {
		t.Fatalf("Now() = %v, want %v in UTC", f.Now(), start)
	}
	f.Advance(90 * time.Second)
	if got, want := f.Now(), start.Add(90*time.Second); !got.Equal(want) {
		t.Fatalf("after Advance: %v, want %v", got, want)
	}
}

func TestFakeSatisfiesClock(t *testing.T) {
	var _ Clock = Real{}
	var _ Clock = &Fake{}
}
