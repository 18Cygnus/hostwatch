package check

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptrace"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/netguard"
)

type Type string

const (
	HTTP Type = "http"
	TCP  Type = "tcp"
	ICMP Type = "icmp"
)

type Code string

const (
	Timeout          Code = "timeout"
	DNS              Code = "dns"
	Refused          Code = "refused"
	Unreachable      Code = "unreachable"
	TLS              Code = "tls"
	CertExpired      Code = "cert_expired"
	Status           Code = "status"
	Keyword          Code = "keyword"
	Blocked          Code = "blocked"
	Internal         Code = "internal"
	ICMPNotPermitted Code = "icmp_not_permitted"
	HubOffline       Code = "hub_offline"
)

func (c Code) Error() string { return string(c) }

type Spec struct {
	Type           Type
	Target         string
	Timeout        time.Duration
	Method         string
	ExpectedStatus string
	Keyword        string
	MaxRedirects   int
	SkipTLSVerify  bool
	SlowAfter      time.Duration
}

type Result struct {
	OK          bool
	Slow        bool
	Error       Code
	LatencyMS   *int
	StatusCode  int
	TLSDaysLeft *int
	TLSNotAfter *int64
	Unanswered  bool
	Lookup      bool
}

type Prober struct {
	guard  *netguard.Guard
	clock  clock.Clock
	listen func(network, address string) (net.PacketConn, error)
	Routed func() bool
}

func New(guard *netguard.Guard, c clock.Clock) *Prober {
	return &Prober{guard: guard, clock: c, listen: listenICMP, Routed: netguard.Routed}
}

func (p *Prober) Probe(ctx context.Context, s Spec) Result {
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	var r Result
	var took time.Duration
	var err error
	elapsed := clock.Stopwatch()
	switch s.Type {
	case HTTP:
		err = p.http(ctx, s, &r)
		took = elapsed()
	case TCP:
		err = p.tcp(ctx, s.Target)
		took = elapsed()
	case ICMP:
		took, err = p.ping(ctx, s)
	default:
		err = Internal
	}
	r.Error = p.reason(err)
	if (r.Error == DNS || errors.Is(err, syscall.ENETUNREACH)) && !p.Routed() {
		r.Error = HubOffline
	}
	r.OK = r.Error == ""
	r.Lookup = errors.Is(err, netguard.ErrLookup)
	r.Unanswered = (r.Error == Timeout || r.Error == DNS || r.Error == Unreachable || r.Error == HubOffline) && !errors.Is(err, netguard.ErrNoSuchName)
	r.Slow = r.OK && s.SlowAfter > 0 && took > s.SlowAfter
	if r.OK || r.Error == Status || r.Error == Keyword {
		ms := int(took.Milliseconds())
		r.LatencyMS = &ms
	}
	return r
}

func (p *Prober) tcp(ctx context.Context, address string) error {
	conn, err := p.guard.Dial(ctx, address)
	if err != nil {
		return err
	}
	return conn.Close()
}

func (p *Prober) http(ctx context.Context, s Spec, r *Result) error {
	req, err := http.NewRequestWithContext(ctx, s.Method, s.Target, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "hostwatch")
	var leaf atomic.Pointer[x509.Certificate]
	if req.URL.Scheme == "https" {
		req = req.WithContext(httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
			TLSHandshakeDone: func(state tls.ConnectionState, err error) {
				certs := state.PeerCertificates
				var unverified *tls.CertificateVerificationError
				if errors.As(err, &unverified) {
					certs = unverified.UnverifiedCertificates
				}
				if len(certs) > 0 {
					leaf.CompareAndSwap(nil, certs[0])
				}
			},
		}))
	}
	resp, err := p.guard.Do(req, netguard.Options{MaxRedirects: s.MaxRedirects, SkipTLSVerify: s.SkipTLSVerify})
	if cert := leaf.Load(); cert != nil {
		days := int(math.Floor(cert.NotAfter.Sub(p.clock.Now()).Hours() / 24))
		r.TLSDaysLeft, r.TLSNotAfter = &days, new(cert.NotAfter.Unix())
	}
	if err != nil {
		var guarded *netguard.Error
		if errors.As(err, &guarded) {
			r.StatusCode = guarded.Status
		}
		return err
	}
	defer resp.Body.Close()
	r.StatusCode = resp.StatusCode
	switch expected, err := expects(s.ExpectedStatus, resp.StatusCode); {
	case err != nil:
		return err
	case !expected:
		return Status
	}
	var page bytes.Buffer
	sink := io.Discard
	if s.Keyword != "" {
		sink = &page
	}
	if _, err := io.Copy(sink, resp.Body); err != nil {
		return err
	}
	if !bytes.Contains(page.Bytes(), []byte(s.Keyword)) {
		return Keyword
	}
	return nil
}

func expects(rule string, status int) (found bool, err error) {
	for item := range strings.SplitSeq(rule, ",") {
		from, to, err := statusRange(item)
		if err != nil {
			return false, err
		}
		found = found || from <= status && status <= to
	}
	return found, nil
}

func statusRange(item string) (from, to int, err error) {
	low, high, ranged := strings.Cut(strings.TrimSpace(item), "-")
	if !ranged {
		high = low
	}
	from, fromErr := strconv.Atoi(low)
	to, toErr := strconv.Atoi(high)
	return from, to, errors.Join(fromErr, toErr)
}

func ValidStatusRule(rule string) bool {
	for item := range strings.SplitSeq(rule, ",") {
		if from, to, err := statusRange(item); err != nil || from < 100 || to > 599 || from > to {
			return false
		}
	}
	return true
}

func (p *Prober) reason(err error) Code {
	var own Code
	var invalid x509.CertificateInvalidError
	var guarded *netguard.Error
	switch {
	case err == nil:
		return ""
	case errors.As(err, &own):
		return own
	case errors.As(err, &invalid) && invalid.Reason == x509.Expired && p.clock.Now().After(invalid.Cert.NotAfter):
		return CertExpired
	case errors.Is(err, os.ErrDeadlineExceeded):
		return Timeout
	case !errors.As(err, &guarded):
		return Internal
	}
	switch guarded.Code {
	case netguard.Timeout:
		return Timeout
	case netguard.DNSFailed:
		return DNS
	case netguard.TLSFailed:
		return TLS
	case netguard.BlockedTarget:
		return Blocked
	}
	switch {
	case guarded.Status != 0:
		return Status
	case errors.Is(err, syscall.ECONNREFUSED):
		return Refused
	}
	return Unreachable
}
