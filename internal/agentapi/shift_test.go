package agentapi_test

import (
	"fmt"
	"testing"
	"time"
)

func (a *agent) batch(skew time.Duration, n int) []object {
	now := a.h.clock.Now().Add(skew)
	var out []object
	for i := range n {
		out = append(out, sample(now.Add(time.Duration(i-n+1)*15*time.Second)))
	}
	return out
}

func (a *agent) shifted(res reply, want bool) {
	a.h.t.Helper()
	if res.status != 200 || res.flag("ts_replaced") != want {
		a.h.t.Fatalf("ts_replaced want %v: %d %s", want, res.status, res.raw)
	}
}

func seconds(n float64) time.Duration { return time.Duration(n * float64(time.Second)) }

func TestAC_AGENT_36_FR_AGENT_12_TheLastShiftIsReusedAndSurvivesARestart(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	h.clock.Advance(time.Hour)
	batch := a.batch(seconds(-360), 4)
	first := a.accept(seconds(-360), batch...)
	a.shifted(first, true)
	counts(h, first, 4, 0, 0)
	h.restart()
	for _, skew := range []float64{-362, -389} {
		res := a.accept(seconds(skew), batch...)
		a.shifted(res, true)
		counts(h, res, 0, 4, 0)
	}
	h.want([]string{a.sampleCount()}, "4")
	h.want(h.metrics("SELECT clock_shift_ms, clock_skew_ms FROM host_presence"), "-360000|-389000")

	for _, step := range []struct {
		skew  float64
		shift bool
		saved string
	}{
		{-310, true, "-310000"},
		{-290, true, "-310000"},
		{0, false, "NULL"},
		{-290, false, "NULL"},
		{301, true, "301000"},
		{271, true, "301000"},
		{270, false, "NULL"},
	} {
		h.clock.Advance(time.Minute)
		res := a.accept(seconds(step.skew), a.batch(seconds(step.skew), 1)...)
		a.shifted(res, step.shift)
		counts(h, res, 1, 0, 0)
		h.want(h.metrics("SELECT clock_shift_ms FROM host_presence"), step.saved)
	}
}

func TestFR_AGENT_12_RejectedPushesLeaveTheShiftAlone(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	a.accept(seconds(-360), a.batch(seconds(-360), 1)...)
	body := a.body(0, sample(h.clock.Now()))
	body["samples"].([]object)[0]["cpu_pct"] = 101
	h.clock.Advance(2 * time.Second)
	refused(h, a.send(encode(body)), 422, "validation_failed")
	h.clock.Advance(2 * time.Second)
	refused(h, a.send(encode(a.body(time.Hour, sample(h.clock.Now().Add(time.Hour))))), 400, "invalid_timestamp")
	h.want(h.metrics("SELECT clock_shift_ms FROM host_presence"), "-360000")
}

func TestFR_AGENT_12_H2_03_RetriesAroundTheThresholdStoreOneRow(t *testing.T) {
	h := newHub(t)
	n := 0
	for _, base := range []float64{-301, -300, -299.7, -298, 298, 299.7, 300, 301} {
		for _, latency := range []float64{0, 1, 2, 3} {
			for _, sign := range []float64{1, -1} {
				n++
				a := h.enroll(fmt.Sprintf("app%d", n))
				h.clock.Advance(time.Minute)
				batch := a.batch(seconds(base), 3)
				measured := base - latency
				if sign < 0 {
					measured = base + latency
				}
				counts(h, a.accept(seconds(measured), batch...), 3, 0, 0)
				h.restart()
				counts(h, a.accept(seconds(base), batch...), 0, 3, 0)
				h.want([]string{a.sampleCount()}, "3")
			}
		}
	}
}

func TestFR_AGENT_12_ASlowClockNearThresholdWhoseRetryIsShiftedStoresOneRow(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	h.clock.Advance(time.Hour)
	batch := a.batch(seconds(-299.7), 1)
	first := a.accept(seconds(-299.7), batch...)
	a.shifted(first, false)
	counts(h, first, 1, 0, 0)
	retry := a.accept(seconds(-301), batch...)
	a.shifted(retry, true)
	counts(h, retry, 0, 1, 0)
	h.want([]string{a.sampleCount()}, "1")
}

func TestFR_AGENT_12_AnOldRequestArrivingAfterItsRetryStoresOneRow(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	h.clock.Advance(time.Hour)
	batch := a.batch(seconds(-360), 3)
	old := encode(a.body(seconds(-360), batch...))
	h.clock.Advance(45 * time.Second)
	counts(h, a.accept(seconds(-360), batch...), 3, 0, 0)
	res := a.send(old)
	counts(h, res, 0, 3, 0)
	if res.num("clock_skew_ms") > -400_000 {
		t.Fatalf("the old request must measure a different skew: %s", res.raw)
	}
	h.want([]string{a.sampleCount()}, "3")
}

func TestFR_AGENT_12_ThreeShiftChangesThenTheOldestRequestStoresOneRow(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	h.clock.Advance(time.Hour)
	batch := a.batch(seconds(-360), 3)
	taken := h.clock.Now().Add(seconds(-360))
	old := encode(a.body(seconds(-360), batch...))
	for i, skew := range []float64{-420, -500, -600} {
		batch = append(batch, sample(taken.Add(time.Duration(i+1)*15*time.Second)))
		res := a.accept(seconds(skew), batch...)
		a.shifted(res, true)
		if res.num("accepted") == 0 || res.num("accepted")+res.num("duplicate") != len(batch) {
			t.Fatalf("%s", res.raw)
		}
		h.want(h.metrics("SELECT clock_shift_ms FROM host_presence"), fmt.Sprint(int(skew)*1000))
	}
	h.clock.Advance(2 * time.Second)
	counts(h, a.send(old), 0, 3, 0)
	h.want([]string{a.sampleCount()}, "6")
	h.want(h.metrics("SELECT clock_shift_ms FROM host_presence"), "-600000")
}

func TestFR_AGENT_12_APushThatStoresNothingLeavesTheShiftAlone(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	h.clock.Advance(time.Hour)
	batch := a.batch(seconds(-360), 2)
	a.accept(seconds(-360), batch...)
	a.shifted(a.accept(0), false)
	a.shifted(a.accept(0, batch...), false)
	a.shifted(a.accept(seconds(-500)), true)
	h.want(h.metrics("SELECT clock_shift_ms FROM host_presence"), "-360000")
}

func TestFR_AGENT_12_ANewSampleOnAnOccupiedSecondCountsAsDuplicate(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	h.clock.Advance(time.Hour)
	x := h.clock.Now().Add(2*time.Second + seconds(300))
	counts(h, a.accept(seconds(299.9), sample(x)), 1, 0, 0)
	h.clock.Advance(298 * time.Second)
	res := a.accept(seconds(300.4), sample(x.Add(300*time.Second)))
	a.shifted(res, true)
	counts(h, res, 0, 1, 0)
	h.want(a.stored(), fmt.Sprintf("%d|%d", x.Unix(), x.Unix()))
}

func TestFR_AGENT_12_AClockSteppedBackSevenHoursInPhaseKeepsBothSamples(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	h.clock.Advance(time.Hour)
	agentTS := h.clock.Now().Add(2 * time.Second)
	before := sample(agentTS)
	counts(h, a.accept(0, before), 1, 0, 0)
	h.clock.Advance(7*time.Hour - 2*time.Second)
	after := sample(agentTS)
	after["uptime_seconds"] = before["uptime_seconds"].(int64) + int64((7 * time.Hour).Seconds())
	res := a.accept(-7*time.Hour, after)
	a.shifted(res, true)
	counts(h, res, 1, 0, 0)
	h.want(a.stored(), fmt.Sprintf("%d|%d", agentTS.Unix(), agentTS.Unix()), fmt.Sprintf("%d|%d", h.clock.Now().Unix(), agentTS.Unix()))
}

func TestFR_AGENT_12_ASampleAheadOfItsOwnSentAtIsRejected(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	h.clock.Advance(time.Hour)
	a.accept(0, sample(h.clock.Now()))
	for _, behind := range []time.Duration{7 * time.Hour, h.clock.Now().Sub(time.Unix(0, 0))} {
		refused(h, a.push(-behind, sample(h.clock.Now().Add(2*time.Second))), 400, "invalid_timestamp")
		h.want(h.metrics("SELECT clock_skew_ms, clock_shift_ms FROM host_presence"), fmt.Sprintf("%d|NULL", -behind.Milliseconds()))
		h.clock.Advance(10 * time.Second)
	}
	h.want([]string{a.sampleCount()}, "1")
	sentAt := h.clock.Now().Add(2*time.Second - 7*time.Hour)
	refused(h, a.push(-7*time.Hour, sample(sentAt.Add(601*time.Second))), 400, "invalid_timestamp")
	sentAt = h.clock.Now().Add(2*time.Second - 7*time.Hour)
	counts(h, a.accept(-7*time.Hour, sample(sentAt.Add(600*time.Second))), 1, 0, 0)
}
