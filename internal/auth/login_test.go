package auth

import (
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/argon2"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
)

func (h *harness) login(t *testing.T, email string) Issued {
	t.Helper()
	got, _, err := h.Login(t.Context(), email, password, nil, client)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func (h *harness) principal(t *testing.T, email string) Principal {
	t.Helper()
	p, err := h.Session(t.Context(), h.login(t, email).Secret)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func (h *harness) try(t *testing.T, email, pw string, c Client) (Quota, error) {
	t.Helper()
	_, q, err := h.Login(t.Context(), email, pw, nil, c)
	if err != nil && !errors.Is(err, ErrInvalidCredentials) && !errors.Is(err, ErrLocked) {
		t.Fatal(err)
	}
	return q, err
}

func (h *harness) failFive(t *testing.T, email string, c Client) {
	t.Helper()
	for i := range 5 {
		if _, err := h.try(t, email, otherPw, c); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("attempt %d: %v", i+1, err)
		}
	}
}

func wantLocked(t *testing.T, q Quota, err error, wait time.Duration) {
	t.Helper()
	if !errors.Is(err, ErrLocked) || q.Wait != wait {
		t.Fatalf("got %v wait %v, want locked for %v", err, q.Wait, wait)
	}
}

func TestFR_AUTH_04_1_AC_SEC_01_SixthAttemptIsLocked(t *testing.T) {
	h := newHarness(t)
	h.addUser(t, "ada@example.test", "admin", password)
	h.failFive(t, "ada@example.test", client)
	q, err := h.try(t, "ADA@example.test", otherPw, client)
	wantLocked(t, q, err, 30*time.Second)
}

func TestFR_AUTH_04_2_CorrectPasswordWaitsOutTheDelayWhichDoublesUpTo15Minutes(t *testing.T) {
	h := newHarness(t)
	h.addUser(t, "ada@example.test", "admin", password)
	h.failFive(t, "ada@example.test", client)
	for _, want := range []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 15 * time.Minute, 15 * time.Minute} {
		h.advance(want - time.Second)
		q, err := h.try(t, "ada@example.test", password, client)
		wantLocked(t, q, err, time.Second)
		h.advance(time.Second)
		if _, err := h.try(t, "ada@example.test", otherPw, client); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatal(want, err)
		}
	}
	h.advance(15 * time.Minute)
	if _, err := h.try(t, "ada@example.test", password, client); err != nil {
		t.Fatal(err)
	}
	h.failFive(t, "ada@example.test", client)
}

func TestFR_AUTH_04_1_FailuresSpreadOverMoreThan15MinutesDoNotLock(t *testing.T) {
	h := newHarness(t)
	for range 12 {
		if _, err := h.try(t, "ada@example.test", otherPw, client); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatal(err)
		}
		h.advance(4 * time.Minute)
	}
}

func TestFR_AUTH_04_3_OtherAddressesAndPairsStayOpen(t *testing.T) {
	h := newHarness(t)
	h.addUser(t, "ada@example.test", "admin", password)
	h.addUser(t, "bob@example.test", "viewer", password)
	h.failFive(t, "ada@example.test", from("198.51.100.1"))
	if _, err := h.try(t, "ada@example.test", password, from("198.51.100.1")); !errors.Is(err, ErrLocked) {
		t.Fatal(err)
	}
	if _, err := h.try(t, "ada@example.test", password, client); err != nil {
		t.Fatal("the owner is locked out from another address: ", err)
	}
	if _, err := h.try(t, "bob@example.test", password, from("198.51.100.1")); err != nil {
		t.Fatal(err)
	}
}

func TestFR_AUTH_04_3_AC_SEC_01_S1_06_ThirtyFailuresLockTheAddress(t *testing.T) {
	h := newHarness(t)
	h.addUser(t, "ada@example.test", "admin", password)
	for i := range 30 {
		if _, err := h.try(t, strconv.Itoa(i)+"@example.test", otherPw, client); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatal(i, err)
		}
		h.advance(time.Second)
	}
	q, err := h.try(t, "ada@example.test", password, client)
	wantLocked(t, q, err, 15*time.Minute-30*time.Second)
	if _, err := h.try(t, "ada@example.test", password, from("198.51.100.1")); err != nil {
		t.Fatal(err)
	}
	h.advance(q.Wait)
	if _, err := h.try(t, "ada@example.test", password, client); err != nil {
		t.Fatal(err)
	}
}

func TestFR_AUTH_04_S1_06_SuccessDoesNotForgetTheAddressCount(t *testing.T) {
	h := newHarness(t)
	h.addUser(t, "ada@example.test", "admin", password)
	for i := range 29 {
		h.try(t, strconv.Itoa(i)+"@example.test", otherPw, client)
	}
	for range 3 {
		if _, err := h.try(t, "ada@example.test", password, client); err != nil {
			t.Fatal(err)
		}
	}
	h.try(t, "last@example.test", otherPw, client)
	if _, err := h.try(t, "ada@example.test", password, client); !errors.Is(err, ErrLocked) {
		t.Fatal(err)
	}
}

func TestFR_AUTH_04_S1_06_ConcurrentGuessesCannotOutrunTheCount(t *testing.T) {
	h := newHarness(t)
	var mu sync.Mutex
	counts := map[bool]int{}
	var wg sync.WaitGroup
	for range 40 {
		wg.Go(func() {
			_, _, err := h.Login(t.Context(), "ada@example.test", otherPw, nil, client)
			mu.Lock()
			defer mu.Unlock()
			counts[errors.Is(err, ErrLocked)]++
		})
	}
	wg.Wait()
	if counts[false] != 5 || counts[true] != 35 {
		t.Fatalf("hashed %d, locked %d", counts[false], counts[true])
	}
}

func TestFR_AUTH_04_S1_06_RestartForgetsTheCounts(t *testing.T) {
	h := newHarness(t)
	h.addUser(t, "ada@example.test", "admin", password)
	h.failFive(t, "ada@example.test", client)
	h.Service = New(h.db.Hostwatch, h.clock, h.log, h.auditable)
	if _, err := h.try(t, "ada@example.test", password, client); err != nil {
		t.Fatal(err)
	}
}

func TestFR_AUTH_09_1_S1_11_LoginFailuresAreAuditedOncePerAddressPerMinute(t *testing.T) {
	h := newHarness(t)
	u := h.addUser(t, "ada@example.test", "admin", password)
	rows := func() []string {
		return h.strings(t, "SELECT coalesce(actor_user_id, '-') || ' ' || actor_label || ' ' || outcome || ' ' || ip FROM audit_events WHERE action = 'user.login_failed' ORDER BY id")
	}
	h.try(t, "ada@example.test", otherPw, client)
	h.try(t, password+"@example.test", otherPw, client)
	h.try(t, "nobody@example.test", otherPw, from("198.51.100.1"))
	want := []string{u.ID + " ada@example.test denied 203.0.113.9", "- anonymous denied 198.51.100.1"}
	if got := rows(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("got %q", got)
	}
	h.advance(time.Minute)
	h.try(t, "ada@example.test", otherPw, client)
	if len(rows()) != 3 {
		t.Fatal(rows())
	}
}
func afterVerify(t *testing.T, f func()) {
	t.Helper()
	var once sync.Once
	derive = func(pw, salt []byte, time, memory uint32, threads uint8, size uint32) []byte {
		key := argon2.IDKey(pw, salt, time, memory, threads, size)
		once.Do(f)
		return key
	}
	t.Cleanup(func() { derive = argon2.IDKey })
}

func TestFR_AUTH_05_3_S1_08_AtMostTwoHashesAndAFiveSecondWait(t *testing.T) {
	h := newHarness(t)
	h.addUser(t, "ada@example.test", "admin", password)
	var running, peak atomic.Int32
	release := make(chan struct{})
	entered := make(chan struct{}, 8)
	derive = func(_, _ []byte, _, _ uint32, _ uint8, size uint32) []byte {
		n := running.Add(1)
		defer running.Add(-1)
		if n > peak.Load() {
			peak.Store(n)
		}
		entered <- struct{}{}
		<-release
		return make([]byte, size)
	}
	t.Cleanup(func() { derive = argon2.IDKey })
	var wg sync.WaitGroup
	for i := range 2 {
		wg.Go(func() {
			h.Login(t.Context(), "ada@example.test", password, nil, from(strconv.Itoa(i)))
		})
	}
	<-entered
	<-entered
	start := time.Now()
	if _, _, err := h.Login(t.Context(), "ada@example.test", password, nil, client); !errors.Is(err, ErrBusy) {
		t.Fatal("a busy hub must not hash or count the attempt: ", err)
	}
	if waited := time.Since(start); waited < 5*time.Second || waited > 6*time.Second {
		t.Fatal("waited ", waited)
	}
	close(release)
	wg.Wait()
	if peak.Load() != 2 {
		t.Fatal("concurrent hashes: ", peak.Load())
	}
	if q, _ := h.try(t, "ada@example.test", otherPw, client); q.Remaining != 4 {
		t.Fatal("the refused attempt was counted: ", q.Remaining)
	}
}

func TestFR_AUTH_05_4_WeakerHashIsRedoneAtTheNextLogin(t *testing.T) {
	h := newHarness(t)
	u := h.addUser(t, "ada@example.test", "admin", "")
	salt := []byte("0123456789abcdef")
	weak := "$argon2id$v=19$m=4096,t=1,p=1$" + base64.RawStdEncoding.EncodeToString(salt) + "$" +
		base64.RawStdEncoding.EncodeToString(argon2.IDKey([]byte(password), salt, 1, 4096, 1, 32))
	h.exec(t, "UPDATE users SET password_hash = ? WHERE id = ?", weak, u.ID)
	h.login(t, "ada@example.test")
	got := h.strings(t, "SELECT password_hash FROM users")[0]
	if !strings.HasPrefix(got, "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Fatal(got)
	}
	h.login(t, "ada@example.test")
	if h.strings(t, "SELECT password_hash FROM users")[0] != got {
		t.Fatal("a current hash was redone")
	}
}

func TestFR_AUTH_09_1_S1_11_ManyAddressesCannotFillTheAudit(t *testing.T) {
	h := newHarness(t)
	rows := func() int {
		return len(h.strings(t, "SELECT id FROM audit_events WHERE action = 'user.login_failed'"))
	}
	fail := func(address string) {
		h.throttle.attempt(h.clock.Now(), address, "ada@example.test")
		h.auditLoginFailure(t.Context(), storeconfig.User{}, from(address))
	}
	for i := range 3 {
		fail("new-" + strconv.Itoa(i))
	}
	if rows() != 3 {
		t.Fatal("a first failure from a new address was not recorded: ", rows())
	}
	h.advance(100 * time.Minute)
	for i := range 10_000 {
		fail(strconv.Itoa(i))
		h.advance(time.Minute / 10_000)
	}
	before := rows()
	if n := before - 3; n < 100 || n > 101 {
		t.Fatal("rows written for 10,000 failures in a minute: ", n)
	}
	h.advance(time.Minute)
	fail("after")
	if rows() != before+1 {
		t.Fatal("the audit did not recover: ", rows()-before)
	}
}

func TestFR_AUTH_04_S1_06_UntrackedAddressesAreAuditedOncePerMinuteToo(t *testing.T) {
	h := newHarness(t)
	h.throttle = newThrottle(1)
	h.failFive(t, "ada@example.test", from("tracked"))
	for range 3 {
		h.try(t, "ada@example.test", otherPw, from("untracked"))
	}
	if rows := h.strings(t, "SELECT ip FROM audit_events WHERE ip = 'untracked'"); len(rows) != 1 {
		t.Fatal(rows)
	}
}
