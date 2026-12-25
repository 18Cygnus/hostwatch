package check

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/netguard"
)

type packet struct {
	from net.Addr
	data []byte
}

type socket struct {
	net.PacketConn
	network string
	answer  func(request *icmp.Message, to net.Addr) []packet
	sendErr error
	replies chan packet
	expired chan struct{}
	once    sync.Once
	sent    []*icmp.Message
	closed  bool
	until   time.Time
}

func (s *socket) WriteTo(b []byte, to net.Addr) (int, error) {
	if s.sendErr != nil {
		return 0, s.sendErr
	}
	protocol := 1
	if ip(to).Is6() {
		protocol = 58
	}
	m, err := icmp.ParseMessage(protocol, b)
	if err != nil {
		return 0, err
	}
	s.sent = append(s.sent, m)
	for _, p := range s.answer(m, to) {
		s.replies <- p
	}
	return len(b), nil
}

func ip(a net.Addr) netip.Addr {
	var raw net.IP
	switch a := a.(type) {
	case *net.UDPAddr:
		raw = a.IP
	case *net.IPAddr:
		raw = a.IP
	}
	out, _ := netip.AddrFromSlice(raw)
	return out.Unmap()
}

func (s *socket) ReadFrom(b []byte) (int, net.Addr, error) {
	select {
	case <-s.expired:
		return 0, nil, os.ErrDeadlineExceeded
	default:
	}
	select {
	case p := <-s.replies:
		return copy(b, p.data), p.from, nil
	case <-s.expired:
		return 0, nil, os.ErrDeadlineExceeded
	case <-time.After(time.Until(s.until)):
		return 0, nil, os.ErrDeadlineExceeded
	}
}

func (s *socket) SetReadDeadline(t time.Time) error {
	s.until = t
	return nil
}

func (s *socket) SetDeadline(time.Time) error {
	s.once.Do(func() { close(s.expired) })
	return nil
}

func (s *socket) Close() error {
	s.closed = true
	return nil
}

type network struct {
	refuse map[string]error
	answer func(request *icmp.Message, to net.Addr) []packet
	send   error
	opened []string
	socks  []*socket
}

func (n *network) listen(name, _ string) (net.PacketConn, error) {
	n.opened = append(n.opened, name)
	if err := n.refuse[name]; err != nil {
		return nil, err
	}
	s := &socket{network: name, answer: n.answer, sendErr: n.send, replies: make(chan packet, 16), expired: make(chan struct{})}
	n.socks = append(n.socks, s)
	return s, nil
}

func pinging(n *network) *Prober {
	p := prober()
	p.listen = n.listen
	return p
}

func pingSpec(host string) Spec {
	return Spec{Type: ICMP, Target: host, Timeout: 200 * time.Millisecond}
}

func marshal(t *testing.T, kind icmp.Type, body icmp.MessageBody) []byte {
	t.Helper()
	b, err := (&icmp.Message{Type: kind, Body: body}).Marshal(nil)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestFR_CHECK_05_1_OnlyTheReplyToThisPingPasses(t *testing.T) {
	const host = "203.0.113.9"
	other := &net.UDPAddr{IP: net.ParseIP("203.0.113.10")}
	type build = func(echo *icmp.Echo, to net.Addr) []packet
	reply := func(echo *icmp.Echo, from net.Addr) packet {
		return packet{from, marshal(t, ipv4.ICMPTypeEchoReply, echo)}
	}
	wrong := func(echo *icmp.Echo, to net.Addr) []packet {
		another := &icmp.Echo{ID: echo.ID, Seq: echo.Seq, Data: []byte("another ping")}
		return []packet{
			reply(echo, other),
			reply(another, to),
			{to, marshal(t, ipv4.ICMPTypeEcho, echo)},
			{to, marshal(t, ipv4.ICMPTypeDestinationUnreachable, &icmp.DstUnreach{Data: echo.Data})},
			{to, []byte{0}},
		}
	}
	for name, c := range map[string]struct {
		answer build
		reason Code
	}{
		"an answer":        {func(e *icmp.Echo, to net.Addr) []packet { return []packet{reply(e, to)} }, ""},
		"silence":          {func(*icmp.Echo, net.Addr) []packet { return nil }, Timeout},
		"only wrong ones":  {wrong, Timeout},
		"wrong then right": {func(e *icmp.Echo, to net.Addr) []packet { return append(wrong(e, to), reply(e, to)) }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			n := &network{answer: func(m *icmp.Message, to net.Addr) []packet { return c.answer(m.Body.(*icmp.Echo), to) }}
			expect(t, pinging(n).Probe(t.Context(), pingSpec(host)), c.reason, 0)
			if len(n.socks) != 1 || !n.socks[0].closed || len(n.socks[0].sent) != 1 || n.socks[0].sent[0].Type != ipv4.ICMPTypeEcho {
				t.Error("sockets", n.opened, "want one that sent one echo request and was closed")
			}
		})
	}
}

func echoBack(kind icmp.Type) func(*icmp.Message, net.Addr) []packet {
	return func(m *icmp.Message, to net.Addr) []packet {
		b, _ := (&icmp.Message{Type: kind, Body: m.Body}).Marshal(nil)
		return []packet{{to, b}}
	}
}

func TestFR_CHECK_05_1_TheTimeIsTheRoundTrip(t *testing.T) {
	const trip, lookup = 40 * time.Millisecond, 200 * time.Millisecond
	resolving(t, map[string][]string{"slow.test": {"203.0.113.9"}}, lookup)
	n := &network{answer: func(m *icmp.Message, to net.Addr) []packet {
		time.Sleep(trip)
		return echoBack(ipv4.ICMPTypeEchoReply)(m, to)
	}}
	s := pingSpec("slow.test")
	s.Timeout = 2 * time.Second
	got := pinging(n).Probe(t.Context(), s)
	expect(t, got, "", 0)
	if got.LatencyMS != nil && (*got.LatencyMS < int(trip.Milliseconds()) || *got.LatencyMS >= int(lookup.Milliseconds())) {
		t.Error("latency", *got.LatencyMS, "ms for a round trip of", trip)
	}
}

func TestFR_CHECK_05_1_ADeadFirstAddressDoesNotFailThePing(t *testing.T) {
	resolving(t, map[string][]string{
		"dual.test": {"::1", "203.0.113.9"},
		"two.test":  {"203.0.113.9", "203.0.113.10"},
	}, 0)
	for name, c := range map[string]struct {
		host   string
		dead   func(first, to netip.Addr) bool
		refuse map[string]error
		reason Code
		tried  int
	}{
		"dead IPv6, healthy IPv4": {"dual.test", func(_, to netip.Addr) bool { return to.Is6() }, nil, "", 2},
		"silent first A":          {"two.test", func(first, to netip.Addr) bool { return to == first }, nil, "", 2},
		"healthy first":           {"two.test", func(_, _ netip.Addr) bool { return false }, nil, "", 1},
		"all silent":              {"two.test", func(_, _ netip.Addr) bool { return true }, nil, Timeout, 2},
		"the first reason stays":  {"dual.test", func(_, _ netip.Addr) bool { return true }, map[string]error{"udp4": syscall.EMFILE, "ip4:icmp": syscall.EMFILE}, Timeout, 1},
	} {
		t.Run(name, func(t *testing.T) {
			var first netip.Addr
			n := &network{refuse: c.refuse, answer: func(m *icmp.Message, to net.Addr) []packet {
				if !first.IsValid() {
					first = ip(to)
				}
				if c.dead(first, ip(to)) {
					return nil
				}
				time.Sleep(20 * time.Millisecond)
				kind := icmp.Type(ipv4.ICMPTypeEchoReply)
				if ip(to).Is6() {
					kind = ipv6.ICMPTypeEchoReply
				}
				return echoBack(kind)(m, to)
			}}
			s := pingSpec(c.host)
			s.Timeout = 400 * time.Millisecond
			start := time.Now()
			expect(t, pinging(n).Probe(t.Context(), s), c.reason, 0)
			if took := time.Since(start); took > s.Timeout+time.Second {
				t.Error("took", took)
			}
			if len(n.socks) != c.tried {
				t.Error("opened", n.opened, "want", c.tried, "sockets")
			}
			for _, sock := range n.socks {
				if !sock.closed {
					t.Error(sock.network, "left open")
				}
			}
		})
	}
}

func TestFR_CHECK_05_1_ASlowLookupLeavesTimeForTheSecondAddress(t *testing.T) {
	resolving(t, map[string][]string{"slow.test": {"::1", "203.0.113.9"}}, 1200*time.Millisecond)
	n := &network{answer: func(m *icmp.Message, to net.Addr) []packet {
		if ip(to).Is6() {
			return nil
		}
		time.Sleep(20 * time.Millisecond)
		return echoBack(ipv4.ICMPTypeEchoReply)(m, to)
	}}
	s := pingSpec("slow.test")
	s.Timeout = 2 * time.Second
	expect(t, pinging(n).Probe(t.Context(), s), "", 0)
}

func TestFR_CHECK_05_1_ALostEchoIsSentAgain(t *testing.T) {
	for name, c := range map[string]struct {
		answered int
		late     time.Duration
		low, top int
	}{
		"the second is answered":        {1, 20 * time.Millisecond, 20, 900},
		"the first is answered so late": {0, 1300 * time.Millisecond, 1300, 1900},
	} {
		t.Run(name, func(t *testing.T) {
			n := &network{}
			n.answer = func(m *icmp.Message, to net.Addr) []packet {
				if m.Body.(*icmp.Echo).Seq == c.answered {
					sock := n.socks[0]
					time.AfterFunc(c.late, func() { sock.replies <- echoBack(ipv4.ICMPTypeEchoReply)(m, to)[0] })
				}
				return nil
			}
			s := pingSpec("203.0.113.9")
			s.Timeout = 3 * time.Second
			got := pinging(n).Probe(t.Context(), s)
			expect(t, got, "", 0)
			if got.LatencyMS != nil && (*got.LatencyMS < c.low || *got.LatencyMS > c.top) {
				t.Error("latency", *got.LatencyMS)
			}
			if len(n.socks) != 1 || len(n.socks[0].sent) != 2 {
				t.Error("want one socket that sent twice, opened", n.opened)
			}
		})
	}
}

func TestFR_CHECK_05_EveryPingCarriesItsOwnData(t *testing.T) {
	n := &network{answer: echoBack(ipv4.ICMPTypeEchoReply)}
	p := pinging(n)
	for range 2 {
		p.Probe(t.Context(), pingSpec("203.0.113.9"))
	}
	if a, b := n.socks[0].sent[0].Body.(*icmp.Echo).Data, n.socks[1].sent[0].Body.(*icmp.Echo).Data; string(a) == string(b) || len(a) < 16 {
		t.Errorf("data %q and %q", a, b)
	}
}

func TestFR_CHECK_05_IPv6UsesICMPv6(t *testing.T) {
	n := &network{answer: echoBack(ipv6.ICMPTypeEchoReply)}
	expect(t, pinging(n).Probe(t.Context(), pingSpec("2001:db8::1")), "", 0)
	if len(n.opened) != 1 || n.opened[0] != "udp6" || n.socks[0].sent[0].Type != ipv6.ICMPTypeEchoRequest {
		t.Error("opened", n.opened)
	}
}

func TestFR_CHECK_05_2_WithoutPermissionItIsAConfigurationError(t *testing.T) {
	denied := os.NewSyscallError("socket", syscall.EACCES)
	refused := &net.OpError{Op: "listen", Err: os.NewSyscallError("socket", syscall.EPERM)}
	for name, c := range map[string]struct {
		host   string
		refuse map[string]error
		send   error
		reason Code
		opened []string
	}{
		"no ping socket, raw works":     {"203.0.113.9", map[string]error{"udp4": denied}, nil, "", []string{"udp4", "ip4:icmp"}},
		"no ping socket, raw works, v6": {"2001:db8::1", map[string]error{"udp6": denied}, nil, "", []string{"udp6", "ip6:ipv6-icmp"}},
		"neither":                       {"203.0.113.9", map[string]error{"udp4": denied, "ip4:icmp": refused}, nil, ICMPNotPermitted, []string{"udp4", "ip4:icmp"}},
		"neither, v6":                   {"2001:db8::1", map[string]error{"udp6": denied, "ip6:ipv6-icmp": refused}, nil, ICMPNotPermitted, []string{"udp6", "ip6:ipv6-icmp"}},
		"no more files":                 {"203.0.113.9", map[string]error{"udp4": syscall.EMFILE, "ip4:icmp": syscall.EMFILE}, nil, Internal, []string{"udp4", "ip4:icmp"}},
		"the send is refused":           {"203.0.113.9", nil, os.NewSyscallError("sendto", syscall.ENETUNREACH), Unreachable, []string{"udp4"}},
		"the time ends before the send": {"203.0.113.9", nil, os.ErrDeadlineExceeded, Timeout, []string{"udp4"}},
		"the firewall refuses the send": {"203.0.113.9", nil, os.NewSyscallError("sendto", syscall.EPERM), Unreachable, []string{"udp4"}},
	} {
		t.Run(name, func(t *testing.T) {
			kind := icmp.Type(ipv4.ICMPTypeEchoReply)
			if netip.MustParseAddr(c.host).Is6() {
				kind = ipv6.ICMPTypeEchoReply
			}
			n := &network{refuse: c.refuse, send: c.send, answer: echoBack(kind)}
			expect(t, pinging(n).Probe(t.Context(), pingSpec(c.host)), c.reason, 0)
			if len(n.opened) != len(c.opened) || n.opened[len(n.opened)-1] != c.opened[len(c.opened)-1] || n.opened[0] != c.opened[0] {
				t.Error("opened", n.opened, "want", c.opened)
			}
			for _, s := range n.socks {
				if !s.closed {
					t.Error(s.network, "left open")
				}
			}
		})
	}
}

func TestFR_CHECK_05_2_ARealMachineWithoutPermission(t *testing.T) {
	if !inNewNamespace(t, false) {
		return
	}
	for _, host := range []string{"127.0.0.1", "::1"} {
		expect(t, probe(t, pingSpec(host)), ICMPNotPermitted, 0)
	}
}

func TestFR_CHECK_05_1_TheMachineItselfAnswers(t *testing.T) {
	for _, host := range []string{"127.0.0.1", "::1"} {
		s := pingSpec(host)
		s.Timeout = 2 * time.Second
		got := probe(t, s)
		expect(t, got, "", 0)
		if got.LatencyMS != nil && *got.LatencyMS > 1000 {
			t.Error("latency", *got.LatencyMS)
		}
	}
}

func TestFR_CHECK_05_ACancelledPingStopsAtOnce(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	n := &network{answer: func(*icmp.Message, net.Addr) []packet { cancel(); return nil }}
	s := pingSpec("203.0.113.9")
	s.Timeout = time.Minute
	start := time.Now()
	pinging(n).Probe(ctx, s)
	if time.Since(start) > 5*time.Second || !errors.Is(ctx.Err(), context.Canceled) {
		t.Error("took", time.Since(start))
	}
}

func TestFR_CHECK_12_ForbiddenTargetsNeverReachTheSender(t *testing.T) {
	resolving(t, map[string][]string{
		"meta.test":  {"169.254.169.254"},
		"lan.test":   {"10.0.0.5"},
		"mixed.test": {"203.0.113.9", "10.0.0.5"},
	}, 0)
	for _, host := range []string{"169.254.169.254", "10.0.0.5", "::ffff:169.254.169.254", "::ffff:10.0.0.5", "127.0.0.1", "meta.test", "lan.test", "mixed.test"} {
		n := &network{}
		p := New(netguard.New(func() bool { return false }), clock.Real{})
		p.listen = n.listen
		for _, s := range []Spec{pingSpec(host), tcpSpec(net.JoinHostPort(host, "80")), httpSpec("http://" + net.JoinHostPort(host, "80") + "/")} {
			if host == "mixed.test" && s.Type != ICMP {
				continue
			}
			expect(t, p.Probe(t.Context(), s), Blocked, 0)
		}
		if len(n.opened) != 0 {
			t.Error(host, "opened", n.opened)
		}
	}
	n := &network{}
	p := New(netguard.New(func() bool { return true }), clock.Real{})
	p.listen = n.listen
	for _, host := range []string{"169.254.169.254", "meta.test"} {
		expect(t, p.Probe(t.Context(), pingSpec(host)), Blocked, 0)
	}
	if len(n.opened) != 0 {
		t.Error("metadata with private targets allowed opened", n.opened)
	}
}

func TestFR_CHECK_05_06_ASendRefusedForWantOfARouteIsTheHubsProblem(t *testing.T) {
	for name, c := range map[string]struct {
		send   error
		routed bool
		reason Code
	}{
		"no route":            {os.NewSyscallError("sendto", syscall.ENETUNREACH), false, HubOffline},
		"a route after all":   {os.NewSyscallError("sendto", syscall.ENETUNREACH), true, Unreachable},
		"the firewall":        {os.NewSyscallError("sendto", syscall.EPERM), false, Unreachable},
		"an answer is enough": {nil, false, ""},
	} {
		n := &network{send: c.send, answer: echoBack(ipv4.ICMPTypeEchoReply)}
		p := pinging(n)
		p.routed = func() bool { return c.routed }
		if got := p.Probe(t.Context(), pingSpec("203.0.113.9")); got.Error != c.reason {
			t.Error(name, got.Error, "want", c.reason)
		}
	}
}
