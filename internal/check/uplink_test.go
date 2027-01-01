package check

import (
	"context"
	"errors"
	"net"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

func TestFR_CHECK_06_ARY110_AProbeSaysWhetherItWasUnansweredAndWhetherTheLookupFailed(t *testing.T) {
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed.Close()
	old := net.DefaultResolver
	t.Cleanup(func() { net.DefaultResolver = old })
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("no name server")
	}}
	p := New(testkit.Guard(), clock.Real{})
	p.Routed = func() bool { return true }
	for _, c := range []struct {
		spec               Spec
		unanswered, lookup bool
		code               Code
	}{
		{Spec{Type: TCP, Target: "gone.test:80", Timeout: time.Second}, true, true, DNS},
		{Spec{Type: ICMP, Target: "gone.test", Timeout: time.Second}, true, true, DNS},
		{Spec{Type: TCP, Target: closed.Addr().String(), Timeout: time.Second}, false, false, Refused},
		{Spec{Type: HTTP, Target: web(t, answer(500, "")), Method: "GET", ExpectedStatus: "200", Timeout: time.Second}, false, false, Status},
		{Spec{Type: HTTP, Target: broken(t) + "/mute", Method: "GET", ExpectedStatus: "200", Timeout: time.Second}, true, false, Timeout},
	} {
		got := p.Probe(t.Context(), c.spec)
		if got.Error != c.code || got.Unanswered != c.unanswered || got.Lookup != c.lookup {
			t.Errorf("%s %s: error %q unanswered %v lookup %v, want %q %v %v", c.spec.Type, c.spec.Target, got.Error, got.Unanswered,
				got.Lookup, c.code, c.unanswered, c.lookup)
		}
	}
}

type excuse struct {
	asked []string
	yes   bool
	again bool
}

func (w *sched) excusing(e *excuse) {
	w.Unreached = func(began time.Duration, host string, lookup bool) (excused, doubtful bool) {
		w.mu.Lock()
		defer w.mu.Unlock()
		e.asked = append(e.asked, host+" "+strconv.FormatBool(lookup)+" "+began.String())
		return e.yes, e.again
	}
}

func unanswered(Spec) Result { return Result{Error: Timeout, Unanswered: true, LatencyMS: ms(3)} }

func TestFR_CHECK_06_ARY110_OnlyTheLastAttemptAsksAndAnExcusedCycleChangesNothing(t *testing.T) {
	w := newSched(t, 16)
	asked := &excuse{}
	w.excusing(asked)
	id := w.add(1, func(c *storeconfig.Check) { c.Retries = 2 })
	w.probing(passing)
	w.turn()
	w.probing(unanswered)
	since := w.state(id).Since
	asked.yes = true
	w.after(time.Minute)
	if len(asked.asked) != 0 {
		t.Fatalf("asked on a first attempt: %v", asked.asked)
	}
	w.after(2 * time.Second)
	w.after(2 * time.Second)
	if !slices.Equal(asked.asked, []string{"host1.test false 1m4s"}) {
		t.Fatalf("asked %v", asked.asked)
	}
	if got := w.standing(id); got != `ok f0 s1 "hub_offline" rows 1` || w.state(id).Since != since {
		t.Errorf("standing %s", got)
	}
	if row, err := w.RunNow(id); err != HubOffline || row.LatencyMS != nil || w.standing(id) != `ok f0 s1 "hub_offline" rows 1` {
		t.Errorf("run now %v, standing %s", err, w.standing(id))
	}
	if len(asked.asked) != 2 {
		t.Errorf("run now did not ask: %v", asked.asked)
	}
	asked.yes = false
	w.after(time.Minute)
	w.after(2 * time.Second)
	w.after(2 * time.Second)
	if got := w.standing(id); got != `crit f1 s0 "timeout" rows 2` {
		t.Errorf("standing %s", got)
	}
}

func TestFR_CHECK_06_ARY110_ADoubtfulFailureIsTriedOnceMore(t *testing.T) {
	w := newSched(t, 16)
	w.excusing(&excuse{again: true})
	id := w.add(1, func(c *storeconfig.Check) { c.Retries = 1 })
	w.probing(passing)
	w.turn()
	w.probing(unanswered)
	w.after(time.Minute)
	w.after(2 * time.Second)
	if got := w.standing(id); got != `ok f0 s1 "" rows 1` {
		t.Errorf("counted before the second look: %s", got)
	}
	w.after(2 * time.Second)
	if got := w.standing(id); got != `crit f1 s0 "timeout" rows 2` {
		t.Errorf("standing %s", got)
	}
}

func TestFR_CHECK_06_ARY110_WhatWasExcusedIsCheckedAgainSoonAfterTheInternetReturns(t *testing.T) {
	w := newSched(t, 16)
	excused, online := &excuse{yes: true}, false
	w.excusing(excused)
	w.Online = func() bool { return online }
	id := w.add(1, func(c *storeconfig.Check) { c.IntervalSeconds, c.Retries = 300, 0 })
	w.probing(unanswered)
	w.turn()
	excused.yes = false
	w.after(30 * time.Second)
	if got := len(excused.asked); got != 1 {
		t.Fatalf("probed %d times while the hub has no internet", got)
	}
	online = true
	w.after(time.Second)
	w.after(recheck)
	if got := w.standing(id); got != `crit f1 s0 "timeout" rows 1` {
		t.Errorf("standing %s", got)
	}
}

func TestFR_CHECK_06_ARY110_AnAnsweredFailureAsksNobody(t *testing.T) {
	w := newSched(t, 16)
	asked := &excuse{yes: true}
	w.excusing(asked)
	id := w.add(1, func(c *storeconfig.Check) { c.Retries = 0 })
	w.probing(failing)
	w.turn()
	if len(asked.asked) != 0 || w.standing(id) != `crit f1 s0 "refused" rows 1` {
		t.Errorf("asked %v, standing %s", asked.asked, w.standing(id))
	}
}

func TestFR_CHECK_12_ARY152_ACheckWithoutItsNameWaitsWhileTheHubKnowsWhy(t *testing.T) {
	w := newSched(t, 16)
	excused, online, tries := &excuse{yes: true}, false, 0
	w.excusing(excused)
	w.Online = func() bool { return online }
	w.add(1, func(c *storeconfig.Check) { c.IntervalSeconds, c.Retries = 60, 2 })
	w.probing(func(Spec) Result {
		tries++
		return Result{Error: DNS, Unanswered: true, Lookup: true}
	})
	w.Jitter = func(d time.Duration) time.Duration { return d / 2 }
	w.turn()
	w.after(30 * time.Second)
	for range 40 {
		w.after(10 * time.Second)
	}
	if tries != 1 || len(excused.asked) != 1 {
		t.Errorf("tried %d times and asked %d times in 7 minutes without names", tries, len(excused.asked))
	}
	w.after(time.Minute)
	if tries != 2 {
		t.Errorf("tried %d times after 8 minutes", tries)
	}
	online, excused.yes = true, false
	w.after(time.Second)
	w.after(recheck)
	w.after(retryGap)
	w.after(retryGap)
	if tries != 5 {
		t.Errorf("tried %d times, want the three of a run soon after the names are back", tries)
	}
}

func TestFR_CHECK_06_ARY152_AnAddressIsTriedEveryIntervalWhileTheHubIsOffline(t *testing.T) {
	w := newSched(t, 16)
	excused := &excuse{yes: true}
	w.excusing(excused)
	w.Online = func() bool { return false }
	w.add(1, func(c *storeconfig.Check) { c.IntervalSeconds, c.Retries = 60, 0 })
	w.probing(unanswered)
	w.turn()
	for range 30 {
		w.after(10 * time.Second)
	}
	if got := len(excused.asked); got < 5 {
		t.Errorf("tried %d times in 5 minutes, its answer may be the first sign that the line is back", got)
	}
}
