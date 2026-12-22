package client

import (
	"slices"
	"time"

	"github.com/18cygnus/hostwatch/internal/proto"
)

const (
	Capacity = 20

	maxRetryBackoff = time.Minute
	maxAuthBackoff  = 5 * time.Minute
	maxRetryAfter   = 5 * time.Minute
)

type Phase string

const (
	Online            Phase = "online"
	Retrying          Phase = "retrying"
	PhaseUnauthorized Phase = "unauthorized"
	PhaseIncompatible Phase = "incompatible"
)

type Kind int

const (
	Retry Kind = iota
	Acked
	Unauthorized
	Incompatible
	TooLarge
	Rejected
)

type Outcome struct {
	Kind       Kind
	Status     int
	Code       string
	RequestID  string
	Detail     string
	RetryAfter time.Duration
	Response   proto.PushResponse
}

type Queue struct {
	Phase    Phase
	Failures int
	Dropped  int
	Due      time.Duration

	ring                   []proto.Sample
	flight, evicted, limit int
	blocked                bool
}

func NewQueue(now, interval time.Duration) *Queue {
	return &Queue{Phase: Retrying, Due: now + 2*interval}
}

func (q *Queue) Len() int { return len(q.ring) }

func (q *Queue) Add(s proto.Sample) {
	q.ring = append(q.ring, s)
	if len(q.ring) > Capacity {
		q.ring = slices.Delete(q.ring, 0, 1)
		if q.flight > 0 {
			q.flight--
			q.evicted++
		} else {
			q.Dropped++
		}
	}
	if !q.blocked {
		q.Due = 0
	}
}

func (q *Queue) Send() ([]proto.Sample, proto.Stats) {
	q.flight, q.evicted = len(q.ring), 0
	if q.limit > 0 {
		q.flight = min(q.flight, q.limit)
	}
	return slices.Clone(q.ring[:q.flight]), proto.Stats{
		BufferedSamples:     max(len(q.ring)-1, 0),
		DroppedSamples:      q.Dropped,
		ConsecutiveFailures: q.Failures,
	}
}

func (q *Queue) Done(now, interval time.Duration, o Outcome, rnd float64) (discarded int) {
	sent, evicted := q.flight, q.evicted
	q.flight, q.evicted, q.blocked = 0, 0, false
	heartbeat := now + 2*interval
	switch o.Kind {
	case Acked:
		q.ring = slices.Delete(q.ring, 0, sent)
		q.Phase, q.Failures, q.Due = Online, 0, heartbeat
		if len(q.ring) > 0 {
			q.Due = now
		}
	case Rejected:
		q.ring = slices.Delete(q.ring, 0, sent)
		discarded = sent + evicted
		q.Phase, q.Due = Retrying, heartbeat
		q.Failures++
	case TooLarge:
		q.Dropped += evicted
		q.Phase, q.Due = Retrying, heartbeat
		q.Failures++
		if size := sent + evicted; size > 1 {
			q.limit, q.Due = size/2, now
		} else {
			q.ring = slices.Delete(q.ring, 0, sent)
			discarded = sent
			if len(q.ring) > 0 {
				q.Due = now
			}
		}
	default:
		q.Dropped += evicted
		q.Failures++
		limit := maxAuthBackoff
		switch o.Kind {
		case Unauthorized:
			q.Phase = PhaseUnauthorized
		case Incompatible:
			q.Phase = PhaseIncompatible
		default:
			q.Phase, limit = Retrying, maxRetryBackoff
		}
		q.Due, q.blocked = now+max(Backoff(q.Failures, limit, rnd), min(o.RetryAfter, maxRetryAfter)), true
	}
	if len(q.ring) == 0 {
		q.limit = 0
	}
	return discarded
}

func Backoff(failures int, limit time.Duration, rnd float64) time.Duration {
	base := min(time.Second<<min(failures-1, 30), limit)
	return time.Duration(float64(base) * (0.8 + 0.4*rnd))
}
