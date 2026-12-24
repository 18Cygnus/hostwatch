package check

import (
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"
)

func tcpSpec(address string) Spec {
	return Spec{Type: TCP, Target: address, Timeout: 5 * time.Second}
}

func TestFR_CHECK_04_1_AnOpenPortPassesAndAClosedOneFails(t *testing.T) {
	for _, local := range []string{"127.0.0.1:0", "[::1]:0"} {
		l := listen(t, local)
		expect(t, probe(t, tcpSpec(l.Addr().String())), "", 0)
		c, err := l.Accept()
		if err != nil {
			t.Fatal(err)
		}
		c.SetReadDeadline(time.Now().Add(time.Second))
		if _, err := c.Read(make([]byte, 1)); err != io.EOF {
			t.Error("the probe left its connection open:", err)
		}
		c.Close()
		l.Close()
		expect(t, probe(t, tcpSpec(l.Addr().String())), Refused, 0)
	}
}

func TestFR_CHECK_04_1_NoReplyFailsAtTheTimeout(t *testing.T) {
	s := tcpSpec(silentPort(t, "127.0.0.1", 0))
	s.Timeout = 300 * time.Millisecond
	start := time.Now()
	expect(t, probe(t, s), Timeout, 0)
	if took := time.Since(start); took < s.Timeout || took > s.Timeout+time.Second {
		t.Error("took", took)
	}
}

func TestFR_CHECK_04_OneDeadAddressDoesNotFailTheCheck(t *testing.T) {
	port := listen(t, "127.0.0.1:0").Addr().(*net.TCPAddr).Port
	silentPort(t, "127.0.0.2", port)
	resolving(t, map[string][]string{
		"refusing.test": {"127.0.0.3", "127.0.0.1"},
		"silent.test":   {"127.0.0.2", "127.0.0.1"},
		"blocked.test":  {"169.254.169.254", "127.0.0.1"},
	}, 0)
	for _, name := range []string{"refusing.test", "silent.test", "blocked.test"} {
		s := tcpSpec(net.JoinHostPort(name, strconv.Itoa(port)))
		s.Timeout = 4 * time.Second
		expect(t, probe(t, s), "", 0)
	}
}

func TestFR_CHECK_03_ASilentFirstAddressDoesNotFailAnHTTPCheck(t *testing.T) {
	_, port, err := net.SplitHostPort(strings.TrimPrefix(web(t, answer(200, "")), "http://"))
	if err != nil {
		t.Fatal(err)
	}
	number, err := strconv.Atoi(port)
	if err != nil {
		t.Fatal(err)
	}
	silentPort(t, "127.0.0.2", number)
	resolving(t, map[string][]string{"silent.test": {"127.0.0.2", "127.0.0.1"}}, 0)
	s := httpSpec("http://" + net.JoinHostPort("silent.test", port))
	s.Timeout = 4 * time.Second
	expect(t, probe(t, s), "", 200)
}

func TestFR_CHECK_04_ALookupWithoutAnAnswerIsDNS(t *testing.T) {
	resolving(t, nil, 0)
	expect(t, probe(t, tcpSpec("gone.test:80")), DNS, 0)
}
