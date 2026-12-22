package httpx

import (
	"fmt"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/testkit"
)

func TestH1_07_LimiterBurstAndRefill(t *testing.T) {
	clock := testkit.NewClock()
	l := NewLimiter(clock, 2*time.Second, 5, 10)
	for want := 4; want >= 0; want-- {
		if q := l.Take("a"); !q.OK || q.Limit != 5 || q.Remaining != want || q.Reset != time.Duration(5-want)*2*time.Second {
			t.Fatalf("quota %+v, want remaining %d", q, want)
		}
	}
	q := l.Take("a")
	if q.OK || q.Remaining != 0 || q.RetryAfter != 2*time.Second || q.Reset != 10*time.Second {
		t.Fatalf("sixth request %+v", q)
	}
	h := http.Header{}
	q.SetHeaders(h)
	if h.Get("RateLimit-Limit") != "5" || h.Get("RateLimit-Remaining") != "0" || h.Get("RateLimit-Reset") != "10" || h.Get("Retry-After") != "2" {
		t.Fatalf("headers %v", h)
	}
	if !l.Take("b").OK {
		t.Fatal("another key is limited")
	}
	clock.Advance(1500 * time.Millisecond)
	q = l.Take("a")
	h = http.Header{}
	q.SetHeaders(h)
	if q.OK || h.Get("Retry-After") != "1" || h.Get("RateLimit-Reset") != "9" {
		t.Fatalf("after 1.5s %+v %v", q, h)
	}
	clock.Advance(500 * time.Millisecond)
	if q = l.Take("a"); !q.OK {
		t.Fatalf("after 2s %+v", q)
	}
	h = http.Header{}
	q.SetHeaders(h)
	if h.Get("Retry-After") != "" {
		t.Fatal("Retry-After on an allowed request")
	}
}

func TestH1_07_LimiterMapStaysBounded(t *testing.T) {
	l := NewLimiter(testkit.NewClock(), time.Minute, 1, 10000)
	for i := range 100000 {
		l.Take("198.51.100.1")
		l.Take(fmt.Sprintf("10.%d.%d.%d", i>>16, i>>8&255, i&255))
	}
	if len(l.keys) != 10000 || l.order.Len() != 10000 {
		t.Fatalf("%d keys, %d in order", len(l.keys), l.order.Len())
	}
	if l.Take("198.51.100.1").OK {
		t.Fatal("a key in constant use was evicted")
	}
}

func TestFR_AUTH_09_1_LoginFailureAuditsArePacedPerAddressAndForTheHub(t *testing.T) {
	c := testkit.NewClock()
	due := LoginFailureAudits(c)
	if !due("a") || due("a") || !due("b") {
		t.Fatal("not one per address per minute")
	}
	allowed := 0
	for i := range 1000 {
		if due(strconv.Itoa(i)) {
			allowed++
		}
	}
	if allowed != 98 {
		t.Fatal("the hub wide burst is 100 and two are spent: ", allowed)
	}
	if due("c") {
		t.Fatal("over the hub wide limit")
	}
	c.Advance(time.Minute)
	if !due("a") || due("d") {
		t.Fatal("one a minute after the burst")
	}
}
