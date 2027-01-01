package netguard

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"testing"
	"time"
)

func TestFR_CHECK_06_ARY110_WhatIsBeyondTheLANAndWhatCanVouchForTheInternet(t *testing.T) {
	for address, want := range map[string]struct{ beyond, public bool }{
		"93.184.216.34":       {true, true},
		"198.51.100.7":        {true, true},
		"2606:4700::1111":     {true, true},
		"100.64.0.1":          {true, false},
		"100.127.255.254":     {true, false},
		"100.128.0.1":         {true, true},
		"fd7a:115c:a1e0::5":   {true, false},
		"fd00::5":             {false, false},
		"10.1.2.3":            {false, false},
		"172.16.0.1":          {false, false},
		"172.32.0.1":          {true, true},
		"192.168.1.10":        {false, false},
		"::ffff:192.168.1.10": {false, false},
		"127.0.0.1":           {false, false},
		"169.254.1.1":         {false, false},
		"fe80::1":             {false, false},
		"::1":                 {false, false},
	} {
		a := netip.MustParseAddr(address)
		if Beyond(a) != want.beyond || Public(a) != want.public {
			t.Errorf("%s: beyond %v, public %v, want %v", address, Beyond(a), Public(a), want)
		}
	}
}

func TestFR_CHECK_06_ARY110_TheHostOfATargetOfEveryCheckType(t *testing.T) {
	for target, want := range map[string]string{
		"https://example.com:8443/a?b=1": "example.com",
		"http://[2606:4700::1111]/":      "2606:4700::1111",
		"example.com:5432":               "example.com",
		"[fd00::5]:22":                   "fd00::5",
		"example.com":                    "example.com",
		"192.0.2.1":                      "192.0.2.1",
		"2606:4700::1111":                "2606:4700::1111",
		"https://ntfy.sh":                "ntfy.sh",
	} {
		if got := HostOf(target); got != want {
			t.Errorf("HostOf(%q) = %q, want %q", target, got, want)
		}
	}
}

func TestFR_CHECK_12_ARY110_AMissingNameIsToldFromALookupThatFailed(t *testing.T) {
	g := New(func() bool { return false })
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	for name, c := range map[string]struct {
		resolver *net.Resolver
		want     error
	}{
		"no such name":     {names(nil), ErrNoSuchName},
		"no answer at all": {&net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("no route") }}, ErrLookup},
	} {
		g.resolver = c.resolver
		_, err := g.Resolve(ctx, "gone.test")
		if !errors.Is(err, c.want) {
			t.Errorf("%s: %v, cause %v", name, err, errors.Unwrap(err))
		}
		_, err = g.Dial(ctx, "gone.test:80")
		if !errors.Is(err, c.want) {
			t.Errorf("%s, dialled: %v, cause %v", name, err, errors.Unwrap(err))
		}
		if _, err = g.Lookup(ctx, "gone.test"); !errors.Is(err, c.want) {
			t.Errorf("%s, looked up: %v, cause %v", name, err, errors.Unwrap(err))
		}
	}
}

func TestFR_CHECK_12_ARY152_ARequestSaysThatItWaitedForTheDNS(t *testing.T) {
	silent := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	hangs := serve(t, "127.0.0.1", func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	_, port, _ := net.SplitHostPort(hangs.Listener.Addr().String())
	for name, c := range map[string]struct {
		resolver *net.Resolver
		lookup   bool
	}{
		"the DNS is silent":  {silent, true},
		"the site is silent": {fakeDNS(func(string) []string { return []string{"127.0.0.1"} }), false},
	} {
		t.Run(name, func(t *testing.T) {
			g := PermitLoopback()
			g.resolver = c.resolver
			ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, "GET", "http://site.test:"+port, nil)
			if err != nil {
				t.Fatal(err)
			}
			_, err = g.Do(req, Options{})
			var failed *Error
			if errors.Is(err, ErrLookup) != c.lookup || !errors.As(err, &failed) || failed.Code != Timeout {
				t.Errorf("%v, cause %v", err, errors.Unwrap(err))
			}
		})
	}
}

func TestFR_CHECK_12_ARY110_AnAddressOfTheSameHomeIsNotOutside(t *testing.T) {
	var own []net.Addr
	for _, cidr := range []string{"127.0.0.1/8", "192.168.1.5/24", "fe80::1/64", "2001:db8:1:2::5/64"} {
		ip, n, err := net.ParseCIDR(cidr)
		if err != nil {
			t.Fatal(err)
		}
		own = append(own, &net.IPNet{IP: ip, Mask: n.Mask})
	}
	for address, want := range map[string]bool{"2001:db8:1:2::9": true, "2001:db8:1:7::9": true, "2001:db8:1:100::9": false, "2001:db8:2::9": false, "198.51.100.7": false} {
		if got := nextTo(own, netip.MustParseAddr(address)); got != want {
			t.Errorf("%s: at home %v", address, got)
		}
	}
}
