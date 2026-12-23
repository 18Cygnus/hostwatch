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

func TestNFR_10_AC_AGENT_18_JitterAtTheCapOnlyShortensTheWait(t *testing.T) {
	for _, limit := range []time.Duration{time.Minute, 5 * time.Minute} {
		for failures := 1; failures <= 40; failures++ {
			if got := Backoff(failures, limit, 1); got > limit {
				t.Fatalf("after %d failures the wait is %v, longer than %v", failures, got, limit)
			}
		}
		if low, high := Backoff(40, limit, 0), Backoff(40, limit, 1); low != limit*8/10 || high != limit {
			t.Fatalf("at the cap of %v the wait spreads from %v to %v", limit, low, high)
		}
	}
	if got := Backoff(6, time.Minute, 1); got != 38400*time.Millisecond {
		t.Fatalf("below the cap the jitter goes both ways, got %v", got)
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
}

func TestFR_AGENT_05_TheSplitLimitLastsUntilTheNextAcceptedPush(t *testing.T) {
	for _, size := range []int{1, 2} {
		q := filled(1, size)
		for q.Len() > 0 {
			q.Send()
			q.Done(0, interval, Outcome{Kind: TooLarge}, 0.5)
		}
		q.Add(sample(8))
		q.Add(sample(9))
		var sizes []int
		for q.Len() > 0 {
			batch, _ := q.Send()
			sizes = append(sizes, len(batch))
			q.Done(0, interval, Outcome{Kind: Acked}, 0.5)
		}
		if !slices.Equal(sizes, []int{1, 1}) {
			t.Fatalf("after 413 down to nothing from %d: %v", size, sizes)
		}
		q.Add(sample(10))
		q.Add(sample(11))
		if batch, _ := q.Send(); len(batch) != 2 {
			t.Fatalf("the limit outlives an accepted push: %d", len(batch))
		}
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

func TestAC_AGENT_17_AfterASplitAnOutageCostsAtMostTwoPushes(t *testing.T) {
	q := filled(1, 20)
	for range 4 {
		q.Send()
		q.Done(0, interval, Outcome{Kind: TooLarge}, 0.5)
	}
	q.Send()
	q.Done(0, interval, Outcome{Kind: Retry, Status: 429}, 0.5)
	if batch, _ := q.Send(); len(batch) != 1 {
		t.Fatalf("a failed push forgot the split: %d", len(batch))
	}
	pushes := 0
	for q.Len() > 0 {
		q.Send()
		q.Done(0, interval, Outcome{Kind: Acked}, 0.5)
		pushes++
	}
	if pushes != 2 {
		t.Fatalf("%d pushes to drain the ring", pushes)
	}
}

func TestFR_AGENT_05_SplittingEndsWithRateLimitsInBetween(t *testing.T) {
	for seed := range uint64(2000) {
		r := rand.New(rand.NewPCG(seed, 2))
		q := filled(1, 20)
		fits := r.IntN(8)
		requests := 0
		for q.Len() > 0 {
			batch, _ := q.Send()
			kind := Acked
			switch {
			case r.IntN(3) == 0:
				kind = Retry
			case len(batch) > fits:
				kind = TooLarge
			}
			q.Done(0, interval, Outcome{Kind: kind}, r.Float64())
			if requests++; requests > 500 {
				t.Fatalf("seed %d: fits %d, %d samples left", seed, fits, q.Len())
			}
		}
	}
}

func TestFR_AGENT_05_EverySampleEndsInExactlyOneState(t *testing.T) {
	const storedReplyLost = Kind(-1)
	kinds := []Kind{Acked, Retry, storedReplyLost, Unauthorized, Incompatible, TooLarge, Rejected}
	for seed := range uint64(3000) {
		r := rand.New(rand.NewPCG(seed, 1))
		q := NewQueue(0, interval)
		var held []int
		where, stored := map[int]string{}, map[int]bool{}
		taken, dropped, split := 0, 0, false
		end := func(state string, samples []int) {
			for _, n := range samples {
				if where[n] != "" {
					t.Fatalf("seed %d: sample %d is %s and %s", seed, n, where[n], state)
				}
				where[n] = state
			}
		}
		add := func() {
			taken++
			q.Add(sample(taken))
			held = append(held, taken)
			if len(held) > Capacity {
				end("dropped", held[:1])
				held = held[1:]
				dropped++
			}
		}
		push := func(kind Kind) {
			batch, _ := q.Send()
			sent := seconds(batch)
			if !slices.Equal(sent, held[:len(sent)]) {
				t.Fatalf("seed %d: sent %v, oldest are %v", seed, sent, held)
			}
			if kind == Acked || kind == storedReplyLost {
				for _, n := range sent {
					stored[n] = true
				}
			}
			before := len(sent)
			if kind == storedReplyLost {
				kind = Retry
			}
			discarded := q.Done(0, interval, Outcome{Kind: kind}, r.Float64())
			switch {
			case kind == Acked:
				end("acknowledged", sent)
				held, split = held[before:], false
			case kind == Rejected || (kind == TooLarge && before == 1):
				if discarded != before {
					t.Fatalf("seed %d: discarded %d of %d", seed, discarded, before)
				}
				end("discarded", sent)
				held = held[before:]
			case discarded != 0:
				t.Fatalf("seed %d: kind %d discarded %d", seed, kind, discarded)
			}
			split = split || (kind == TooLarge && before > 0)
		}
		check := func() {
			if got := seconds(q.ring); !slices.Equal(got, held) || q.Dropped != dropped {
				t.Fatalf("seed %d: ring %v want %v, dropped %d want %d", seed, got, held, q.Dropped, dropped)
			}
		}
		for range 300 {
			if r.IntN(3) > 0 {
				add()
			} else {
				push(kinds[r.IntN(len(kinds))])
			}
			check()
		}
		most := 1
		if split {
			most = 2
		}
		for pushes := 0; q.Len() > 0; pushes++ {
			if pushes == most {
				t.Fatalf("seed %d: %d samples left after %d pushes", seed, q.Len(), pushes)
			}
			push(Acked)
			check()
		}
		for n := 1; n <= taken; n++ {
			if where[n] == "" || (where[n] == "acknowledged" && !stored[n]) {
				t.Fatalf("seed %d: sample %d ends as %q", seed, n, where[n])
			}
		}
	}
}
