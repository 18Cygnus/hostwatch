package readmodel

import "time"

type Status string

const (
	StatusOK      Status = "ok"
	StatusWarn    Status = "warn"
	StatusCrit    Status = "crit"
	StatusPending Status = "pending"
	StatusPaused  Status = "paused"
)

type PresenceState string

const (
	Online    PresenceState = "online"
	Offline   PresenceState = "offline"
	NeverSeen PresenceState = "never_seen"
)

type HostState struct {
	Paused          bool
	FirstSeenAt     int64
	LastSeenAt      int64
	IntervalSeconds int
	Wake            string
	Today           string
}

type Health struct {
	Status       Status
	Reason       string
	Presence     PresenceState
	OfflineSince int64
}

func HealthAt(now time.Time, h HostState) Health {
	out := Health{Status: StatusOK, Presence: Online}
	switch {
	case h.FirstSeenAt == 0:
		out.Presence = NeverSeen
	case now.Unix()-h.LastSeenAt > 3*int64(h.IntervalSeconds):
		out.Presence, out.OfflineSince = Offline, h.LastSeenAt
	}
	switch {
	case h.Paused:
		out.Status = StatusPaused
	case out.Presence == NeverSeen:
		out.Status, out.Reason = StatusPending, "Waiting for first heartbeat"
	case out.Presence == Offline:
		last, layout := time.Unix(h.LastSeenAt, 0).In(now.Location()), "15:04"
		if now.Sub(last) >= 24*time.Hour {
			layout = "2 Jan 15:04"
		}
		out.Status, out.Reason = StatusCrit, "No heartbeat since "+last.Format(layout)
	case h.Wake != "":
		out.Status, out.Reason = StatusCrit, h.Wake
	case h.Today != "":
		out.Status, out.Reason = StatusWarn, h.Today
	}
	return out
}
