package check

import (
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

var stored = []Code{Timeout, DNS, Refused, Unreachable, TLS, CertExpired, Status, Keyword, Blocked, Internal}

func TestFR_CHECK_07_EveryCodeFitsTheSchema(t *testing.T) {
	schema, err := os.ReadFile("../../spec/schema-metrics.sql")
	if err != nil {
		t.Fatal(err)
	}
	_, list, _ := strings.Cut(string(schema), "error IS NULL OR error IN")
	list, _, _ = strings.Cut(list, ")")
	var want []string
	for _, code := range stored {
		want = append(want, "'"+string(code)+"'")
	}
	got := strings.Split(strings.Trim(strings.TrimSpace(list), "("), ", ")
	if !slices.Equal(got, want) {
		t.Errorf("schema allows %q, check can answer %q", got, want)
	}
	if ICMPNotPermitted != "icmp_not_permitted" || !strings.Contains(string(schema), "'"+string(ICMPNotPermitted)+"'") {
		t.Error("check_state.last_error does not name", ICMPNotPermitted)
	}
}

func TestFR_CHECK_02_ThirtyProbesAtOnceDoNotDisturbEachOther(t *testing.T) {
	good := httpSpec(web(t, answer(200, "")))
	hanging := httpSpec(broken(t) + "/mute")
	hanging.Timeout = time.Second
	p := prober()
	var wg sync.WaitGroup
	for i := range 30 {
		wg.Go(func() {
			if i == 7 {
				expect(t, p.Probe(t.Context(), hanging), Timeout, 0)
				return
			}
			expect(t, p.Probe(t.Context(), good), "", 200)
		})
	}
	wg.Wait()
}

func TestFR_CHECK_01_HostileStoredValuesGiveAListedReason(t *testing.T) {
	url := web(t, answer(200, "a\x00b"))
	long := url + "/" + strings.Repeat("a", 4096)
	specs := []Spec{
		{},
		{Type: "dns", Target: "x", Timeout: time.Second},
		{Type: HTTP, Timeout: time.Second},
		{Type: TCP, Timeout: time.Second},
		{Type: ICMP, Timeout: time.Second},
		httpSpec("http://a\x00b/"),
		httpSpec("http://[fe80::1%25eth0]/"),
		httpSpec("ftp://127.0.0.1/"),
		httpSpec("http://user:pw@127.0.0.1/"),
		httpSpec("http://127.0.0.1:99999/"),
		tcpSpec("a\x00:80"),
		tcpSpec("127.0.0.1:0"),
		tcpSpec("::::"),
		pingSpec("a\x00"),
		pingSpec("192.168.1.300"),
		pingSpec("fe80::1%lo"),
	}
	method := httpSpec(url)
	method.Method = "G T"
	rule := httpSpec(url)
	rule.ExpectedStatus = "1-99999999999999999999"
	none := httpSpec(url)
	none.Timeout = 0
	late := httpSpec(url)
	late.Timeout = -time.Hour
	specs = append(specs, method, rule, none, late)
	for _, s := range specs {
		got := probe(t, s)
		if got.OK || !slices.Contains(stored, got.Error) {
			t.Errorf("%q %q: ok=%v error=%q", s.Type, s.Target, got.OK, got.Error)
		}
	}
	nul := httpSpec(url)
	nul.Keyword = "a\x00b"
	expect(t, probe(t, nul), "", 200)
	expect(t, probe(t, httpSpec(long)), "", 200)
}
