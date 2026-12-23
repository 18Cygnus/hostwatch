package readmodel_test

import (
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/store/readmodel"
)

func TestFR_HOST_05_1_DecisionTable(t *testing.T) {
	now := time.Date(2026, 12, 23, 14, 0, 0, 0, time.FixedZone("WIB", 7*3600))
	ago := func(d time.Duration) int64 { return now.Add(-d).Unix() }
	online := readmodel.HostState{FirstSeenAt: ago(time.Hour), LastSeenAt: ago(5 * time.Second), IntervalSeconds: 15}
	with := func(change func(*readmodel.HostState)) readmodel.HostState {
		s := online
		change(&s)
		return s
	}
	offline := func(s *readmodel.HostState) { s.LastSeenAt = ago(5 * time.Minute) }
	wake := func(s *readmodel.HostState) { s.Wake = "Disk almost full on /var/lib/postgresql" }
	today := func(s *readmodel.HostState) { s.Today = "RAM low" }
	since := ago(5 * time.Minute)
	for name, c := range map[string]struct {
		state readmodel.HostState
		want  readmodel.Health
	}{
		"ok":         {online, readmodel.Health{Status: readmodel.StatusOK, Presence: readmodel.Online}},
		"today":      {with(today), readmodel.Health{Status: readmodel.StatusWarn, Reason: "RAM low", Presence: readmodel.Online}},
		"wake":       {with(wake), readmodel.Health{Status: readmodel.StatusCrit, Reason: "Disk almost full on /var/lib/postgresql", Presence: readmodel.Online}},
		"wake today": {with(func(s *readmodel.HostState) { wake(s); today(s) }), readmodel.Health{Status: readmodel.StatusCrit, Reason: "Disk almost full on /var/lib/postgresql", Presence: readmodel.Online}},
		"offline":    {with(offline), readmodel.Health{Status: readmodel.StatusCrit, Reason: "No heartbeat since 13:55", Presence: readmodel.Offline, OfflineSince: since}},
		"offline and wake": {with(func(s *readmodel.HostState) { offline(s); wake(s) }),
			readmodel.Health{Status: readmodel.StatusCrit, Reason: "No heartbeat since 13:55", Presence: readmodel.Offline, OfflineSince: since}},
		"offline for days": {with(func(s *readmodel.HostState) { s.LastSeenAt = ago(50 * time.Hour) }),
			readmodel.Health{Status: readmodel.StatusCrit, Reason: "No heartbeat since 21 Dec 12:00", Presence: readmodel.Offline, OfflineSince: ago(50 * time.Hour)}},
		"paused": {with(func(s *readmodel.HostState) { s.Paused = true; wake(s) }), readmodel.Health{Status: readmodel.StatusPaused, Presence: readmodel.Online}},
		"paused and offline": {with(func(s *readmodel.HostState) { s.Paused = true; offline(s) }),
			readmodel.Health{Status: readmodel.StatusPaused, Presence: readmodel.Offline, OfflineSince: since}},
		"paused before the first push": {readmodel.HostState{Paused: true}, readmodel.Health{Status: readmodel.StatusPaused, Presence: readmodel.NeverSeen}},
	} {
		if got := readmodel.HealthAt(now, c.state); got != c.want {
			t.Errorf("%s: got %+v, want %+v", name, got, c.want)
		}
	}
}

func TestFR_HOST_05_2_NoFirstReportIsPending(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	want := readmodel.Health{Status: readmodel.StatusPending, Reason: "Waiting for first heartbeat", Presence: readmodel.NeverSeen}
	for name, state := range map[string]readmodel.HostState{
		"no presence row":      {IntervalSeconds: 15},
		"old row, no push":     {LastSeenAt: now.Add(-time.Hour).Unix(), IntervalSeconds: 15},
		"only rejected pushes": {LastSeenAt: now.Unix(), IntervalSeconds: 15, Wake: "Check failing"},
	} {
		if got := readmodel.HealthAt(now, state); got != want {
			t.Errorf("%s: got %+v", name, got)
		}
	}
}

func TestFR_HOST_05_H4_2_OfflineAfterThreeIntervalsAndStaysOffline(t *testing.T) {
	seen := time.Unix(1_800_000_000, 0).UTC()
	for _, interval := range []int{10, 15, 60} {
		state := readmodel.HostState{FirstSeenAt: seen.Unix(), LastSeenAt: seen.Unix(), IntervalSeconds: interval}
		var previous readmodel.PresenceState
		for d := time.Duration(0); d < 10*time.Minute; d += 250 * time.Millisecond {
			got := readmodel.HealthAt(seen.Add(d), state).Presence
			want := readmodel.Online
			if d >= time.Duration(3*interval+1)*time.Second {
				want = readmodel.Offline
			}
			if got != want {
				t.Fatalf("interval %d, %s after the last push: %s, want %s (before: %s)", interval, d, got, want, previous)
			}
			previous = got
		}
	}
}
