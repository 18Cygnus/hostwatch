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
}
