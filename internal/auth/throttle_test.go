package auth

import (
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/testkit"
)

func TestFR_AUTH_04_S1_06_MemoryStaysBoundedAndLocksSurviveEviction(t *testing.T) {
	th, now := newThrottle(maxSources), testkit.Epoch
	for i := range 100_000 {
		th.attempt(now, "198.51.100.1", strconv.Itoa(i)+"@example.test")
	}
	if n := len(th.sources["198.51.100.1"].pairs); len(th.sources) != 1 || n != 30 {
		t.Fatalf("one address holds %d pairs", n)
	}
	for i := range 100_000 {
		th.attempt(now, fmt.Sprintf("a%d", i), "ada@example.test")
	}
	if len(th.sources) > maxSources {
		t.Fatalf("%d sources", len(th.sources))
	}
	if q, _ := th.attempt(now, "198.51.100.1", "0@example.test"); q.Wait <= 0 {
		t.Fatal("eviction unlocked a locked address")
	}

	th = newThrottle(2)
	for _, ip := range []string{"a", "b"} {
		for range 5 {
			th.attempt(now, ip, "ada@example.test")
		}
	}
	for _, ip := range []string{"c", "d"} {
		if q, finish := th.attempt(now, ip, "ada@example.test"); q.Wait > 0 || finish == nil {
			t.Fatal("a full table shut out a new address")
		}
	}
	for _, ip := range []string{"a", "b"} {
		if q, _ := th.attempt(now, ip, "ada@example.test"); q.Wait <= 0 {
			t.Fatal("eviction unlocked " + ip)
		}
	}
	if len(th.sources) > 2 {
		t.Fatal(len(th.sources))
	}
	if q, _ := th.attempt(now.Add(time.Hour), "c", "ada@example.test"); q.Wait > 0 {
		t.Fatal("expired entries were kept")
	}
	if len(th.sources) != 1 {
		t.Fatal("expired entries were not freed: ", len(th.sources))
	}
}

func TestFR_AUTH_04_AnAbandonedAttemptIsNotCounted(t *testing.T) {
	th, now := newThrottle(maxSources), testkit.Epoch
	for range 10 {
		q, finish := th.attempt(now, "a", "ada@example.test")
		if q.Wait > 0 || q.Remaining != 4 {
			t.Fatal(q)
		}
		finish(abandoned)
	}
}

func TestFR_AUTH_09_1_OneFailureAuditPerAddressPerMinute(t *testing.T) {
	th, now := newThrottle(maxSources), testkit.Epoch
	th.attempt(now, "a", "ada@example.test")
	if !th.auditDue(now, "a") || th.auditDue(now.Add(time.Minute-time.Second), "a") || !th.auditDue(now.Add(time.Minute), "a") {
		t.Fatal("wrong audit pacing")
	}
}

func TestFR_AUTH_04_S1_06_AbandonedAttemptsLeaveNoPairs(t *testing.T) {
	th, now := newThrottle(maxSources), testkit.Epoch
	for i := range 10_000 {
		_, finish := th.attempt(now, "198.51.100.1", strconv.Itoa(i)+"@example.test")
		finish(abandoned)
	}
	if s := th.sources["198.51.100.1"]; len(s.pairs) != 0 || len(s.failures) != 0 {
		t.Fatalf("%d pairs and %d failures left", len(s.pairs), len(s.failures))
	}
}
