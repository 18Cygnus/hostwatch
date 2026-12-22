package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
)

func adminSetup(code string) Setup {
	return Setup{Code: code, Email: "ada@example.test", DisplayName: "Ada", Password: otherPw,
		PublicURL: "https://hub.example.test", Timezone: "UTC"}
}

func (h *harness) restart(t *testing.T) (code string) {
	t.Helper()
	h.Service = New(h.db.Hostwatch, h.clock, h.log, h.auditable)
	code, _, err := h.StartSetup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return code
}

func (h *harness) check(code, ip string) error {
	_, err := h.CheckSetupCode(context.Background(), code, from(ip))
	return err
}

func (h *harness) setupRow(t *testing.T) string {
	t.Helper()
	return h.strings(t, "SELECT coalesce(setup_code_hash, 'none') || ' ' || setup_failed_attempts FROM hub_settings")[0]
}

func TestFR_SETUP_02_S2_03_LookalikeCharactersReadAsCrockfordDigits(t *testing.T) {
	h := newHarness(t)
	h.setupCode = setupCode{setupCodeHash("0011-ABCD-WXYZ"), h.clock.Now().Add(time.Hour)}
	for _, typed := range []string{"0011-ABCD-WXYZ", "OoIl-abcd-wxyz", "o0Li ABCD WXYZ"} {
		if err := h.check(typed, "203.0.113.1"); err != nil {
			t.Error(typed, err)
		}
	}
	for _, typed := range []string{"0011-ABCD-WXY", "0011-ABCD-WXYZ0", "UU11-ABCD-WXYZ", "0011_ABCD_WXYZ"} {
		if err := h.check(typed, "203.0.113.2"); !errors.Is(err, ErrInvalidSetupCode) {
			t.Error(typed, err)
		}
	}
}

func TestFR_SETUP_05_1_FR_SETUP_02_2_AStartKeepsAnUnexpiredCLICodeAndNoOtherCode(t *testing.T) {
	h := newHarness(t)
	own := h.restart(t)
	if h.setupRow(t) != "none 0" {
		t.Fatal("the code of a start is stored: ", h.setupRow(t))
	}
	cli, expires, err := h.RotateSetupCode(t.Context())
	if err != nil || !expires.Equal(h.clock.Now().Add(time.Hour)) || cli == own {
		t.Fatal(cli, expires, err)
	}
	if got := h.strings(t, "SELECT actor_label || ' ' || action || ' ' || meta_json FROM audit_events"); len(got) != 1 || got[0] != "cli setup.code_rotated {}" {
		t.Fatal(got)
	}
	for range 2 {
		h.advance(time.Minute)
		if code := h.restart(t); code != "" {
			t.Fatal("a start replaced the CLI code with ", code)
		}
		if err := h.check(own, "203.0.113.1"); !errors.Is(err, ErrInvalidSetupCode) {
			t.Fatal("the code of an earlier start works: ", err)
		}
		if err := h.check(cli, "203.0.113.2"); err != nil {
			t.Fatal(err)
		}
	}
	h.advance(58 * time.Minute)
	if err := h.check(cli, "203.0.113.2"); !errors.Is(err, ErrInvalidSetupCode) {
		t.Fatal("a CLI code outlives its hour: ", err)
	}
	if next := h.restart(t); next == "" || h.check(next, "203.0.113.2") != nil || h.setupRow(t) != "none 0" {
		t.Fatal("no new code after the CLI code expired: ", next, h.setupRow(t))
	}
}

func TestFR_SETUP_02_3_S2_02_WrongCodesAgainstACLICodeSurviveARestartAndCancelIt(t *testing.T) {
	h := newHarness(t)
	cli, _, err := h.RotateSetupCode(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	h.restart(t)
	for _, ip := range []string{"203.0.113.1", "203.0.113.2", "203.0.113.3", "203.0.113.4", "203.0.113.5", "203.0.113.6"} {
		h.check("nope", ip)
	}
	h.restart(t)
	if got := h.setupRow(t); got != setupCodeHash(cli)+" 6" {
		t.Fatal(got)
	}
	for _, ip := range []string{"198.51.100.1", "198.51.100.2", "198.51.100.3", "198.51.100.4"} {
		h.check("nope", ip)
	}
	if err := h.check(cli, "198.51.100.9"); !errors.Is(err, ErrInvalidSetupCode) || h.setupRow(t) != "none 0" {
		t.Fatal(err, h.setupRow(t))
	}
	if next := h.restart(t); next == "" || h.check(next, "198.51.100.9") != nil {
		t.Fatal("a restart gives no new code")
	}
}

func TestAC_SEC_07_S2_01_FiftyBootstrapsFromOneClientMakeOneAdmin(t *testing.T) {
	h := newHarness(t)
	code := h.restart(t)
	var wait sync.WaitGroup
	results := make([]error, 50)
	for i := range results {
		wait.Go(func() { _, results[i] = h.Bootstrap(context.Background(), adminSetup(code), client) })
	}
	wait.Wait()
	ok := 0
	for _, err := range results {
		switch {
		case err == nil:
			ok++
		case !errors.Is(err, ErrSetupCompleted):
			t.Fatal(err)
		}
	}
	if got := h.strings(t, "SELECT count(*) || ' ' || (SELECT count(*) FROM sessions) FROM users"); ok != 1 || got[0] != "1 1" {
		t.Fatal(ok, got)
	}
}

func TestAC_SEC_07_S2_04_AFailureAtAnyWriteLeavesSetupUnstarted(t *testing.T) {
	const state = `SELECT (SELECT count(*) FROM users) || (SELECT count(*) FROM sessions) || (SELECT count(*) FROM audit_events) ||
		(public_url IS NULL) || (timezone = 'UTC') || (setup_completed_at IS NULL) FROM hub_settings`
	for _, write := range []string{"INSERT ON users", "UPDATE ON hub_settings", "INSERT ON sessions", "UPDATE OF last_login_at ON users", "INSERT ON audit_events"} {
		h := newHarness(t)
		code := h.restart(t)
		h.exec(t, "CREATE TRIGGER fail BEFORE "+write+" BEGIN SELECT RAISE(ABORT, 'injected'); END")
		if _, err := h.Bootstrap(t.Context(), adminSetup(code), client); err == nil || !strings.Contains(err.Error(), "injected") {
			t.Fatal(write, err)
		}
		if got := h.strings(t, state); got[0] != "000111" {
			t.Fatal(write, "left setup half done: ", got)
		}
		h.exec(t, "DROP TRIGGER fail")
		if _, err := h.Bootstrap(t.Context(), adminSetup(code), client); err != nil {
			t.Fatal(write, "the code was spent: ", err)
		}
	}
}

func TestFR_SETUP_02_3_R3_ACancelledCodeLeavesOneWarningInTheLog(t *testing.T) {
	h := newHarness(t)
	code := h.restart(t)
	lines := func() int {
		return strings.Count(h.logs.String(), `level=WARN msg="ten wrong codes cancelled the setup code; restart the hub for a new one"`)
	}
	for i := range 9 {
		h.check("nope", fmt.Sprintf("203.0.113.%d", i))
	}
	if lines() != 0 {
		t.Fatal(h.logs.String())
	}
	for i := range 30 {
		h.check("nope", fmt.Sprintf("198.51.100.%d", i))
	}
	if lines() != 1 || strings.Contains(h.logs.String(), code) {
		t.Fatal(h.logs.String())
	}
}

type leavingClient struct {
	clock.Clock
	leave context.CancelFunc
}

func (c leavingClient) Now() time.Time {
	c.leave()
	return c.Clock.Now()
}

func TestFR_SETUP_02_3_R4_AWrongCodeCountsEvenWhenTheClientHangsUp(t *testing.T) {
	h := newHarness(t)
	h.restart(t)
	ctx, leave := context.WithCancel(t.Context())
	h.Service.clock = leavingClient{h.clock, leave}
	if _, err := h.CheckSetupCode(ctx, "nope", client); !errors.Is(err, ErrInvalidSetupCode) {
		t.Fatal(err)
	}
	if got := h.setupRow(t); got != "none 1" {
		t.Fatal(got)
	}
}
