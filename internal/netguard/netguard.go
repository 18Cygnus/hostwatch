package netguard

import (
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unicode"
)

const (
	maxRedirects   = 5
	maxBodyBytes   = 1 << 20
	maxHeaderBytes = 64 << 10
)

type Code string

const (
	Timeout       Code = "timeout"
	DNSFailed     Code = "dns_failed"
	ConnectFailed Code = "connect_failed"
	TLSFailed     Code = "tls_failed"
	HTTP3xx       Code = "http_3xx"
	HTTP4xx       Code = "http_4xx"
	HTTP5xx       Code = "http_5xx"
	BlockedTarget Code = "blocked_target"
)

var (
	ErrCredentials   = errors.New("target URL has credentials")
	ErrInvalidTarget = errors.New("target is not a URL or a host and port")
	errNonASCII      = fmt.Errorf("%w: write a non-ASCII host name in its xn-- form", ErrInvalidTarget)
	errNoDeadline    = errors.New("netguard: the context needs a deadline")
	ErrNoSuchName    = errors.New("netguard: the name does not exist")
	ErrLookup        = errors.New("netguard: the name could not be looked up")
)

type Error struct {
	Code   Code
	Status int
	cause  error
}

func (e *Error) Error() string {
	if e.Status != 0 {
		return fmt.Sprintf("%s (%d)", e.Code, e.Status)
	}
	return string(e.Code)
}

func (e *Error) Unwrap() error { return e.cause }

func StatusError(status int) error {
	code := ConnectFailed
	switch status / 100 {
	case 2:
		return nil
	case 3:
		code = HTTP3xx
	case 4:
		code = HTTP4xx
	case 5:
		code = HTTP5xx
	}
	return &Error{Code: code, Status: status}
}

func classify(ctx context.Context, err error, inHandshake, inLookup bool) error {
	var known *Error
	var dns *net.DNSError
	var timeout net.Error
	var errno syscall.Errno
	var cert *tls.CertificateVerificationError
	out := &Error{Code: ConnectFailed}
	switch {
	case errors.As(err, &known):
		return known
	case errors.As(err, &dns) && !dns.IsTimeout:
		out.Code = DNSFailed
	case ctx.Err() != nil || errors.As(err, &timeout) && timeout.Timeout():
		out.Code = Timeout
	case inHandshake:
		out.Code = TLSFailed
	}
	switch {
	case ctx.Err() == context.Canceled:
		out.cause = context.Canceled
	case dns != nil && dns.IsNotFound:
		out.cause = ErrNoSuchName
	case dns != nil || inLookup:
		out.cause = ErrLookup
	case errors.As(err, &cert):
		out.cause = cert
	case errors.As(err, &errno):
		out.cause = errno
	}
	return out
}

var (
	nat64     = netip.MustParsePrefix("64:ff9b::/96")
	sixToFour = netip.MustParsePrefix("2002::/16")
	global6   = netip.MustParsePrefix("2000::/3")
	never     = prefixes("0.0.0.0/8", "127.0.0.0/8", "169.254.0.0/16", "192.0.0.0/24", "224.0.0.0/3", "168.63.129.16/32", "100.100.100.200/32", "fd00:ec2::254/128")
	private   = prefixes("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10", "fc00::/7")
)

func prefixes(list ...string) (out []netip.Prefix) {
	for _, s := range list {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}

func in(list []netip.Prefix, a netip.Addr) bool {
	return slices.ContainsFunc(list, func(p netip.Prefix) bool { return p.Contains(a) })
}

type Guard struct {
	allowPrivate func() bool
	resolver     *net.Resolver
	seenAs       func(netip.Addr) netip.Addr
	connect      func(context.Context, netip.AddrPort) (net.Conn, error)
}

func New(allowPrivate func() bool) *Guard {
	return &Guard{allowPrivate: allowPrivate, resolver: net.DefaultResolver, seenAs: func(a netip.Addr) netip.Addr { return a }}
}

func PermitLoopback() *Guard {
	g := New(func() bool { return false })
	g.seenAs = func(a netip.Addr) netip.Addr {
		if a.IsLoopback() {
			return netip.MustParseAddr("192.0.2.1")
		}
		return a
	}
	return g
}

func Simulated(resolver *net.Resolver, connect func(context.Context, netip.AddrPort) (net.Conn, error)) *Guard {
	g := New(func() bool { return true })
	g.resolver, g.connect = resolver, connect
	return g
}

func (g *Guard) permits(a netip.Addr) bool {
	a = g.seenAs(a).Unmap()
	if b := a.As16(); nat64.Contains(a) {
		a = netip.AddrFrom4([4]byte(b[12:]))
	} else if sixToFour.Contains(a) {
		a = netip.AddrFrom4([4]byte(b[2:6]))
	}
	switch {
	case in(never, a):
		return false
	case in(private, a):
		return g.allowPrivate()
	}
	return a.Is4() || global6.Contains(a)
}

func (g *Guard) control(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil || !g.permits(ap.Addr()) {
		return &Error{Code: BlockedTarget}
	}
	return nil
}

func (g *Guard) dialer(deadline time.Time) func(context.Context, string, string) (net.Conn, error) {
	if g.connect == nil {
		return (&net.Dialer{Deadline: deadline, Resolver: g.resolver, Control: g.control}).DialContext
	}
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		ctx, cancel := context.WithDeadline(ctx, deadline)
		defer cancel()
		host, port, _ := net.SplitHostPort(address)
		addrs, err := g.resolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil, &net.OpError{Op: "dial", Net: network, Err: err}
		}
		to, err := netip.ParseAddrPort(net.JoinHostPort(slices.MinFunc(addrs, netip.Addr.Compare).Unmap().String(), port))
		if err != nil {
			return nil, err
		}
		return g.connect(ctx, to)
	}
}

func Routed() bool {
	for _, to := range []string{"192.0.2.1:9", "[2001:db8::1]:9"} {
		if c, err := net.Dial("udp", to); err == nil {
			c.Close()
			return true
		}
	}
	return false
}

func HostOf(target string) string {
	if u, err := url.Parse(target); err == nil && u.Host != "" {
		return u.Hostname()
	}
	if host, _, err := net.SplitHostPort(target); err == nil {
		return host
	}
	return target
}

var (
	lan       = prefixes("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "fc00::/7")
	tailscale = netip.MustParsePrefix("fd7a:115c:a1e0::/48")
)

func Beyond(a netip.Addr) bool {
	a = a.Unmap()
	return !a.IsLoopback() && !a.IsLinkLocalUnicast() && (tailscale.Contains(a) || !in(lan, a))
}

func Home(a netip.Addr) bool {
	if a.Unmap().Is4() {
		return false
	}
	own, err := net.InterfaceAddrs()
	return err == nil && nextTo(own, a)
}

func nextTo(own []net.Addr, a netip.Addr) bool {
	return slices.ContainsFunc(own, func(o net.Addr) bool {
		p, err := netip.ParsePrefix(o.String())
		if err != nil || !p.Addr().Is6() || !p.Addr().IsGlobalUnicast() {
			return false
		}
		home, err := p.Addr().Prefix(min(p.Bits(), 56))
		return err == nil && home.Contains(a.Unmap())
	})
}

func Public(a netip.Addr) bool {
	a = a.Unmap()
	return !in(never, a) && !in(private, a) && (a.Is4() || global6.Contains(a))
}

func checkHost(host string) error {
	if host == "" {
		return &Error{Code: BlockedTarget, cause: ErrInvalidTarget}
	}
	if strings.ContainsFunc(host, func(r rune) bool { return r > unicode.MaxASCII }) {
		return &Error{Code: BlockedTarget, cause: errNonASCII}
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return nil
	}
	labels := strings.Split(strings.ToLower(strings.TrimSuffix(host, ".")), ".")
	last, digits := labels[len(labels)-1], "0123456789"
	if hex, ok := strings.CutPrefix(last, "0x"); ok {
		last, digits = "0"+hex, "0123456789abcdef"
	}
	if last != "" && strings.Trim(last, digits) == "" {
		return &Error{Code: BlockedTarget, cause: ErrInvalidTarget}
	}
	return nil
}

func checkTarget(host, port string) error {
	if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
		return &Error{Code: BlockedTarget, cause: ErrInvalidTarget}
	}
	return checkHost(host)
}

func checkURL(u *url.URL) error {
	switch {
	case u.Scheme != "http" && u.Scheme != "https":
		return &Error{Code: BlockedTarget, cause: ErrInvalidTarget}
	case u.User != nil:
		return &Error{Code: BlockedTarget, cause: ErrCredentials}
	}
	return checkTarget(u.Hostname(), cmp.Or(u.Port(), "80"))
}

func (g *Guard) CheckURL(ctx context.Context, rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return &Error{Code: BlockedTarget, cause: ErrInvalidTarget}
	}
	if err := checkURL(u); err != nil {
		return err
	}
	_, err = g.Resolve(ctx, u.Hostname())
	return err
}

func (g *Guard) Resolve(ctx context.Context, host string) ([]netip.Addr, error) {
	if _, ok := ctx.Deadline(); !ok {
		return nil, errNoDeadline
	}
	if err := checkHost(host); err != nil {
		return nil, err
	}
	addrs, err := g.resolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, classify(ctx, err, false, false)
	}
	for i, a := range addrs {
		if !g.permits(a) {
			return nil, &Error{Code: BlockedTarget}
		}
		addrs[i] = a.Unmap()
	}
	return addrs, nil
}

func (g *Guard) Lookup(ctx context.Context, host string) ([]netip.Addr, error) {
	addrs, err := g.resolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, classify(ctx, err, false, false)
	}
	for i, a := range addrs {
		addrs[i] = a.Unmap()
	}
	return addrs, nil
}

func (g *Guard) Dial(ctx context.Context, address string) (net.Conn, error) {
	deadline, ok := ctx.Deadline()
	if !ok {
		return nil, errNoDeadline
	}
	host, port, _ := net.SplitHostPort(address)
	if err := checkTarget(host, port); err != nil {
		return nil, err
	}
	c, err := g.dialer(deadline)(ctx, "tcp", address)
	if err != nil {
		return nil, classify(ctx, err, false, false)
	}
	return c, c.SetDeadline(deadline)
}

type Options struct {
	MaxRedirects  int
	SkipTLSVerify bool
	MaxBody       int64
}

func (g *Guard) Do(req *http.Request, o Options) (*http.Response, error) {
	err := errNoDeadline
	deadline, ok := req.Context().Deadline()
	if ok {
		err = checkURL(req.URL)
	}
	if err != nil {
		if req.Body != nil {
			req.Body.Close()
		}
		return nil, err
	}
	var handshakeFailed, lookupFailed atomic.Bool
	transport := &http.Transport{
		DialContext:            g.dialer(deadline),
		TLSClientConfig:        &tls.Config{InsecureSkipVerify: o.SkipTLSVerify},
		DisableKeepAlives:      true,
		DisableCompression:     true,
		MaxResponseHeaderBytes: maxHeaderBytes,
	}
	defer transport.CloseIdleConnections()
	client := http.Client{
		Transport: transport,
		CheckRedirect: func(next *http.Request, via []*http.Request) error {
			switch first := via[0]; {
			case o.MaxRedirects <= 0 || (first.Method != http.MethodGet && first.Method != http.MethodHead):
				return http.ErrUseLastResponse
			case len(via) > min(o.MaxRedirects, maxRedirects):
				return &Error{Code: HTTP3xx, Status: next.Response.StatusCode}
			case next.URL.Scheme != first.URL.Scheme || next.URL.Host != first.URL.Host:
				maps.DeleteFunc(next.Header, func(name string, _ []string) bool { return name != "User-Agent" })
			}
			return checkURL(next.URL)
		},
	}
	resp, err := client.Do(req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
		TLSHandshakeDone: func(_ tls.ConnectionState, err error) { handshakeFailed.Store(err != nil) },
		DNSStart:         func(httptrace.DNSStartInfo) { lookupFailed.Store(true) },
		DNSDone:          func(done httptrace.DNSDoneInfo) { lookupFailed.Store(done.Err != nil) },
	})))
	if err != nil {
		return nil, classify(req.Context(), err, handshakeFailed.Load(), lookupFailed.Load())
	}
	if resp.StatusCode == http.StatusSwitchingProtocols {
		resp.Body.Close()
		return nil, StatusError(resp.StatusCode)
	}
	resp.Body = body{req.Context(), io.LimitReader(resp.Body, cmp.Or(o.MaxBody, maxBodyBytes)), resp.Body}
	return resp, nil
}

type body struct {
	ctx     context.Context
	limited io.Reader
	io.Closer
}

func (b body) Read(p []byte) (int, error) {
	n, err := b.limited.Read(p)
	if err != nil && err != io.EOF {
		err = classify(b.ctx, err, false, false)
	}
	return n, err
}
