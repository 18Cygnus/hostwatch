package check

import (
	"context"
	"net"
	"testing"

	"github.com/18cygnus/hostwatch/internal/netguard"
)

func TestFR_CHECK_12_1_2_5_AC_SEC_09_C2_09_ForbiddenMistypedAndUnresolvableTargets(t *testing.T) {
	closed := netguard.New(func() bool { return false })
	open := netguard.New(func() bool { return true })
	for _, c := range []struct {
		kind   Type
		target string
		want   error
	}{
		{HTTP, "http://127.0.0.1", ErrBlocked},
		{HTTP, "http://169.254.169.254/latest", ErrBlocked},
		{HTTP, "http://[::ffff:127.0.0.1]", ErrBlocked},
		{HTTP, "http://100.100.1.1", ErrBlocked},
		{HTTP, "https://10.0.0.5:8443/x", ErrBlocked},
		{TCP, "169.254.169.254:80", ErrBlocked},
		{TCP, "10.0.0.5:22", ErrBlocked},
		{TCP, "localhost:22", ErrBlocked},
		{ICMP, "169.254.169.254", ErrBlocked},
		{ICMP, "10.0.0.5", ErrBlocked},
		{ICMP, "::1", ErrBlocked},
		{HTTP, "http://user:secret@203.0.113.5/", ErrCredentials},
		{HTTP, "https://user@203.0.113.5/", ErrCredentials},
		{HTTP, "example.com", ErrInvalid},
		{HTTP, "ftp://203.0.113.5", ErrInvalid},
		{HTTP, "HTTP://203.0.113.5", ErrInvalid},
		{HTTP, "http://", ErrInvalid},
		{HTTP, "http://203.0.113.5:99999", ErrInvalid},
		{HTTP, "http://203.0.113.5:0", ErrInvalid},
		{HTTP, "http://203.0.113.999", ErrInvalid},
		{HTTP, "http://exa%20mple.test", ErrInvalid},
		{HTTP, "http://a..test", ErrInvalid},
		{TCP, "203.0.113.5", ErrInvalid},
		{TCP, "203.0.113.5:", ErrInvalid},
		{TCP, "203.0.113.5:0", ErrInvalid},
		{TCP, "203.0.113.5:65536", ErrInvalid},
		{TCP, "tcp://203.0.113.5:22", ErrInvalid},
		{TCP, ":22", ErrInvalid},
		{TCP, "exa mple.test:22", ErrInvalid},
		{ICMP, "203.0.113.5:22", ErrInvalid},
		{ICMP, "[::1]", ErrInvalid},
		{ICMP, "http://example.test", ErrInvalid},
		{ICMP, "a\x00b", ErrInvalid},
		{ICMP, "bücher.test", ErrInvalid},
		{HTTP, "https://203.0.113.5/health?x=1", nil},
		{TCP, "203.0.113.5:65535", nil},
		{TCP, "[2001:db8::1]:443", nil},
		{ICMP, "2001:db8::1", nil},
	} {
		if got := CheckTarget(t.Context(), closed, c.kind, c.target); got != c.want {
			t.Errorf("%s %q: got %v, want %v", c.kind, c.target, got, c.want)
		}
	}
	for _, target := range []string{"10.0.0.5:22", "100.100.1.1:22"} {
		if err := CheckTarget(t.Context(), open, TCP, target); err != nil {
			t.Error("private targets are allowed by the setting", target, err)
		}
	}
	if err := CheckTarget(t.Context(), open, TCP, "127.0.0.1:22"); err != ErrBlocked {
		t.Error("loopback is never allowed", err)
	}
}

func TestFR_CHECK_12_C2_09_ATargetWhoseNameDoesNotResolveMayBeSaved(t *testing.T) {
	saved := func(when string) {
		t.Helper()
		guard := netguard.New(func() bool { return false })
		for kind, target := range map[Type]string{HTTP: "https://nowhere.example.test", TCP: "nowhere.example.test:22", ICMP: "nowhere.example.test"} {
			if err := CheckTarget(t.Context(), guard, kind, target); err != nil {
				t.Error(when, kind, err)
			}
		}
	}
	resolving(t, map[string][]string{"inside.test": {"127.0.0.1"}}, 0)
	saved("no such name")
	if err := CheckTarget(t.Context(), netguard.New(func() bool { return true }), TCP, "inside.test:22"); err != ErrBlocked {
		t.Error("a name of a forbidden address", err)
	}
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) { return nil, net.ErrClosed }}
	saved("the DNS server is down")
}

func TestFR_CHECK_03_AStatusRuleIsAListOfCodesAndRanges(t *testing.T) {
	for rule, want := range map[string]bool{"200": true, "200-399": true, "200,204": true, "200-299, 404": true, "100-599": true,
		"": false, "99": false, "600": false, "300-200": false, "200-": false, "-200": false, "2xx": false, "200,": false, "200-300-400": false} {
		if got := ValidStatusRule(rule); got != want {
			t.Errorf("%q: %v", rule, got)
		}
	}
}
