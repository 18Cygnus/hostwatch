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
		finish(false)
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
		finish(false)
	}
	if s := th.sources["198.51.100.1"]; len(s.pairs) != 0 || len(s.failures) != 0 {
		t.Fatalf("%d pairs and %d failures left", len(s.pairs), len(s.failures))
	}
}

func TestFR_AUTH_04_S1_06_StaleEntriesGoWhenAnyNewAddressArrives(t *testing.T) {
	th, now := newThrottle(maxSources), testkit.Epoch
	for i := range 100 {
		th.attempt(now, strconv.Itoa(i), "ada@example.test")
	}
	th.attempt(now.Add(time.Hour), "new", "ada@example.test")
	if len(th.sources) != 1 {
		t.Fatalf("%d sources kept", len(th.sources))
	}
}

func TestFR_AUTH_04_S1_06_TheTableIsSweptAtMostOncePerSecond(t *testing.T) {
	th, now := newThrottle(maxSources), testkit.Epoch
	add := func(address string, after time.Duration) {
		th.attempt(now.Add(after), address, "ada@example.test")
	}
	add("old", 0)
	add("b", failureWindow-500*time.Millisecond)
	add("c", failureWindow)
	if th.sources["old"] == nil {
		t.Fatal("swept again within a second")
	}
	add("d", failureWindow+500*time.Millisecond)
	if th.sources["old"] != nil {
		t.Fatal("not swept after a second")
	}
}

func TestFR_AUTH_04_S1_06_UntrackedAddressesShareOneAuditPerMinute(t *testing.T) {
	th, now := newThrottle(1), testkit.Epoch
	for range 5 {
		th.attempt(now, "tracked", "ada@example.test")
	}
	th.attempt(now, "b", "ada@example.test")
	due := 0
	for _, address := range []string{"b", "c", "d"} {
		if th.auditDue(now, address) {
			due++
		}
	}
	if due != 1 || !th.auditDue(now, "tracked") || !th.auditDue(now.Add(time.Minute), "e") {
		t.Fatalf("%d audit rows for untracked addresses in one instant", due)
	}
}

func TestFR_AUTH_04_2_AnAbandonedFifthAttemptStartsNoDelay(t *testing.T) {
	th, now := newThrottle(maxSources), testkit.Epoch
	for range 4 {
		th.attempt(now, "a", "ada@example.test")
	}
	_, finish := th.attempt(now, "a", "ada@example.test")
	finish(false)
	if q, _ := th.attempt(now, "a", "ada@example.test"); q.Wait > 0 {
		t.Fatal("locked for an attempt that never ran: ", q.Wait)
	}
}

func TestFR_AUTH_04_S1_06_AFullTableGivesUpOnlyATenthOfTheOpenEntries(t *testing.T) {
	th, now := newThrottle(100), testkit.Epoch
	for i := range 100 {
		th.attempt(now, strconv.Itoa(i), "ada@example.test")
	}
	th.attempt(now.Add(time.Second), "new", "ada@example.test")
	if len(th.sources) != 91 {
		t.Fatalf("%d sources", len(th.sources))
	}
}
