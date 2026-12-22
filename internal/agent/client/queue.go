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

	ring        []proto.Sample
	sent, limit int
	blocked     bool
}

func NewQueue(now, interval time.Duration) *Queue {
	return &Queue{Phase: Retrying, Due: now + 2*interval}
}

func (q *Queue) Len() int { return len(q.ring) }

func (q *Queue) Add(s proto.Sample) {
	q.ring = append(q.ring, s)
	if len(q.ring) > Capacity {
		q.ring = slices.Delete(q.ring, 0, 1)
		q.Dropped++
	}
	if !q.blocked {
		q.Due = 0
	}
}

func (q *Queue) Send() ([]proto.Sample, proto.Stats) {
	q.sent = len(q.ring)
	if q.limit > 0 {
		q.sent = min(q.sent, q.limit)
	}
	return slices.Clone(q.ring[:q.sent]), proto.Stats{
		BufferedSamples:     max(len(q.ring)-1, 0),
		DroppedSamples:      q.Dropped,
		ConsecutiveFailures: q.Failures,
	}
}

func (q *Queue) Done(now, interval time.Duration, o Outcome, rnd float64) (discarded int) {
	sent := q.sent
	q.blocked = false
	heartbeat := now + 2*interval
	switch o.Kind {
	case Acked:
		q.ring = slices.Delete(q.ring, 0, sent)
		q.Phase, q.Failures, q.Due, q.limit = Online, 0, heartbeat, 0
		if len(q.ring) > 0 {
			q.Due = now
		}
	case Rejected:
		q.ring = slices.Delete(q.ring, 0, sent)
		discarded = sent
		q.Phase, q.Due = Retrying, heartbeat
		q.Failures++
	case TooLarge:
		q.Phase, q.Due = Retrying, heartbeat
		q.Failures++
		if sent > 1 {
			q.limit, q.Due = sent/2, now
		} else {
			q.ring = slices.Delete(q.ring, 0, sent)
			discarded = sent
			if len(q.ring) > 0 {
				q.Due = now
			}
		}
	default:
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
