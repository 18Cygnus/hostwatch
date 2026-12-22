package client

import (
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/proto"
)

const interval = 15 * time.Second

func sample(n int) proto.Sample {
	return proto.Sample{TS: time.Unix(int64(n), 0).UTC()}
}

func seconds(samples []proto.Sample) []int {
	out := []int{}
	for _, s := range samples {
		out = append(out, int(s.TS.Unix()))
	}
	return out
}

func span(from, to int) []int {
	out := []int{}
	for n := from; n <= to; n++ {
		out = append(out, n)
	}
	return out
}

func filled(from, to int) *Queue {
	q := NewQueue(0, interval)
	for _, n := range span(from, to) {
		q.Add(sample(n))
	}
	return q
}

func TestAC_AGENT_17_RingKeepsTheNewestTwenty(t *testing.T) {
	q := filled(1, 20)
	batch, stats := q.Send()
	if !slices.Equal(seconds(batch), span(1, 20)) || stats.DroppedSamples != 0 {
		t.Fatalf("batch %v stats %+v", seconds(batch), stats)
	}
	q.Done(0, interval, Outcome{Kind: Retry}, 0.5)
	for _, n := range span(21, 24) {
		q.Add(sample(n))
	}
	batch, stats = q.Send()
	if !slices.Equal(seconds(batch), span(5, 24)) || stats.DroppedSamples != 4 || stats.BufferedSamples != 19 || stats.ConsecutiveFailures != 1 {
		t.Fatalf("batch %v stats %+v", seconds(batch), stats)
	}
	q.Done(0, interval, Outcome{Kind: Acked}, 0.5)
	if q.Len() != 0 || q.Phase != Online || q.Due != 2*interval {
		t.Fatalf("len %d phase %s due %v", q.Len(), q.Phase, q.Due)
	}
}

func TestAC_AGENT_18_BackoffDoublesToSixtySeconds(t *testing.T) {
	q := filled(1, 1)
	now := time.Duration(0)
	var delays []int
	for range 8 {
		q.Send()
		q.Done(now, interval, Outcome{Kind: Retry}, 0.5)
		delays = append(delays, int((q.Due-now)/time.Second))
		now = q.Due
	}
	if want := []int{1, 2, 4, 8, 16, 32, 60, 60}; !slices.Equal(delays, want) {
		t.Fatalf("delays %v, want %v", delays, want)
	}
	q.Send()
	q.Done(now, interval, Outcome{Kind: Acked}, 0.5)
	q.Add(sample(2))
	q.Send()
	q.Done(now, interval, Outcome{Kind: Retry}, 0.5)
	if q.Due-now != time.Second {
		t.Fatalf("after success the delay is %v", q.Due-now)
	}
}

func TestAC_AGENT_18_JitterStaysWithinTwentyPercent(t *testing.T) {
	for failures := 1; failures <= 40; failures++ {
		base := Backoff(failures, time.Minute, 0.5)
		for _, rnd := range []float64{0, 0.25, 0.999999, rand.Float64()} {
			if got := Backoff(failures, time.Minute, rnd); got < base*8/10 || got > base*12/10 {
				t.Fatalf("failures %d rnd %v: %v is outside 20%% of %v", failures, rnd, got, base)
			}
		}
	}
}

func TestAC_AGENT_19_RetryAfterIsAMinimumCappedAtFiveMinutes(t *testing.T) {
	for after, want := range map[time.Duration]time.Duration{
		30 * time.Second:     30 * time.Second,
		365 * 24 * time.Hour: 5 * time.Minute,
		-time.Hour:           time.Second,
		0:                    time.Second,
	} {
		q := filled(1, 1)
		q.Send()
		q.Done(0, interval, Outcome{Kind: Retry, RetryAfter: after}, 0)
		if after <= 0 {
			want = 800 * time.Millisecond
		}
		if q.Due != want {
			t.Fatalf("Retry-After %v: wait %v, want %v", after, q.Due, want)
		}
	}
}

func TestAC_AGENT_20_UnauthorizedBacksOffToFiveMinutesAndKeepsSampling(t *testing.T) {
	for kind, phase := range map[Kind]Phase{Unauthorized: PhaseUnauthorized, Incompatible: PhaseIncompatible} {
		q := filled(1, 1)
		now := time.Duration(0)
		var delays []int
		for range 11 {
			q.Send()
			q.Done(now, interval, Outcome{Kind: kind}, 0.5)
			delays = append(delays, int((q.Due-now)/time.Second))
			due := q.Due
			q.Add(sample(2))
			if q.Due != due {
				t.Fatalf("a new sample moved the retry from %v to %v", due, q.Due)
			}
			now = q.Due
		}
		if want := []int{1, 2, 4, 8, 16, 32, 64, 128, 256, 300, 300}; !slices.Equal(delays, want) || q.Phase != phase {
			t.Fatalf("delays %v phase %s", delays, q.Phase)
		}
	}
}

func TestFR_AGENT_05_RejectedBatchIsDiscardedAndCounted(t *testing.T) {
	q := filled(1, 3)
	q.Send()
	q.Add(sample(4))
	if discarded := q.Done(0, interval, Outcome{Kind: Rejected}, 0.5); discarded != 3 || q.Len() != 1 || q.Dropped != 0 || q.Due != 2*interval {
		t.Fatalf("discarded %d len %d dropped %d due %v", discarded, q.Len(), q.Dropped, q.Due)
	}
	q.Add(sample(5))
	if q.Due != 0 {
		t.Fatalf("the next sample does not send: due %v", q.Due)
	}
}

func TestFR_AGENT_05_SampleEvictedInFlightIsNotCountedWhenAccepted(t *testing.T) {
	for kind, want := range map[Kind]struct{ dropped, discarded, left int }{
		Acked:    {0, 0, 3},
		Rejected: {0, 20, 3},
		Retry:    {3, 0, 20},
	} {
		q := filled(1, 20)
		q.Send()
		for _, n := range span(21, 23) {
			q.Add(sample(n))
		}
		discarded := q.Done(0, interval, Outcome{Kind: kind}, 0.5)
		if q.Dropped != want.dropped || discarded != want.discarded || q.Len() != want.left {
			t.Fatalf("kind %d: dropped %d discarded %d left %d", kind, q.Dropped, discarded, q.Len())
		}
	}
}

func TestFR_AGENT_05_TooLargeSplitsAndAlwaysEnds(t *testing.T) {
	q := filled(1, 20)
	var sizes []int
	discarded := 0
	for q.Len() > 0 {
		batch, _ := q.Send()
		sizes = append(sizes, len(batch))
		discarded += q.Done(0, interval, Outcome{Kind: TooLarge}, 0.5)
		if q.Len() > 0 && q.Due != 0 {
			t.Fatalf("the split waits until %v", q.Due)
		}
		if len(sizes) > 100 {
			t.Fatal("splitting does not end")
		}
	}
	if discarded != 20 || !slices.Equal(sizes[:4], []int{20, 10, 5, 2}) {
		t.Fatalf("discarded %d sizes %v", discarded, sizes)
	}
	q.Add(sample(21))
	q.Add(sample(22))
	if batch, _ := q.Send(); len(batch) != 2 {
		t.Fatalf("the split limit outlives the backlog: %d", len(batch))
	}
}

func TestFR_AGENT_05_TooLargeSendsBothHalves(t *testing.T) {
	q := filled(1, 5)
	q.Send()
	q.Done(0, interval, Outcome{Kind: TooLarge}, 0.5)
	var sent []int
	for q.Len() > 0 {
		batch, _ := q.Send()
		sent = append(sent, seconds(batch)...)
		q.Done(0, interval, Outcome{Kind: Acked}, 0.5)
	}
	if !slices.Equal(sent, span(1, 5)) {
		t.Fatalf("sent %v", sent)
	}
}

func TestFR_AGENT_05_TooLargeHeartbeatDropsNothing(t *testing.T) {
	q := NewQueue(0, interval)
	q.Send()
	if discarded := q.Done(0, interval, Outcome{Kind: TooLarge}, 0.5); discarded != 0 || q.Due != 2*interval {
		t.Fatalf("discarded %d due %v", discarded, q.Due)
	}
}

func TestFR_AGENT_05_EverySampleEndsInExactlyOneState(t *testing.T) {
	kinds := []Kind{Acked, Retry, Unauthorized, Incompatible, TooLarge, Rejected}
	for seed := range uint64(2000) {
		r := rand.New(rand.NewPCG(seed, 1))
		q := NewQueue(0, interval)
		taken, stored, discarded := 0, map[int]int{}, 0
		var flight []proto.Sample
		sending := false
		for range 300 {
			switch {
			case r.IntN(3) > 0:
				taken++
				q.Add(sample(taken))
			case !sending:
				flight, _ = q.Send()
				sending = true
			default:
				kind := kinds[r.IntN(len(kinds))]
				if kind == Acked {
					for _, n := range seconds(flight) {
						stored[n]++
					}
				}
				discarded += q.Done(0, interval, Outcome{Kind: kind}, r.Float64())
				sending = false
			}
			if q.Len() > Capacity {
				t.Fatalf("seed %d: ring holds %d", seed, q.Len())
			}
		}
		if sending {
			discarded += q.Done(0, interval, Outcome{Kind: Retry}, 0.5)
		}
		for _, times := range stored {
			if times != 1 {
				t.Fatalf("seed %d: a sample was stored %d times", seed, times)
			}
		}
		if got := len(stored) + q.Len() + q.Dropped + discarded; got != taken {
			t.Fatalf("seed %d: stored %d + ring %d + dropped %d + discarded %d, taken %d", seed, len(stored), q.Len(), q.Dropped, discarded, taken)
		}
		if q.Len() > 0 {
			batch, _ := q.Send()
			q.Done(0, interval, Outcome{Kind: Acked}, 0.5)
			for q.Len() > 0 && len(batch) > 0 {
				batch, _ = q.Send()
				q.Done(0, interval, Outcome{Kind: Acked}, 0.5)
			}
		}
		if q.Len() != 0 {
			t.Fatalf("seed %d: ring does not drain", seed)
		}
	}
}
