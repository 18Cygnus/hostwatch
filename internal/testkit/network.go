package testkit

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/netguard"
)

const Never = time.Duration(1 << 60)

type Answer struct {
	IPs   []netip.Addr
	Fails bool
	After time.Duration
}

type nameServer struct {
	answer func(host string) Answer
	mu     sync.Mutex
	asked  map[string]time.Time
}

var _ = readResolvConfOutsideSynctest()

func readResolvConfOutsideSynctest() error {
	r := &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) { return nil, net.ErrClosed }}
	_, err := r.LookupHost(context.Background(), "once.invalid")
	return err
}

func Network(answer func(host string) Answer, connect func(context.Context, netip.AddrPort) (net.Conn, error)) *netguard.Guard {
	s := &nameServer{answer: answer, asked: map[string]time.Time{}}
	var first string
	var once sync.Once
	return netguard.Simulated(&net.Resolver{PreferGo: true, Dial: func(_ context.Context, _, address string) (net.Conn, error) {
		if once.Do(func() { first = address }); address != first {
			return nil, net.ErrClosed
		}
		client, server := net.Pipe()
		go s.serve(server)
		return client, nil
	}}, connect)
}

func (s *nameServer) serve(c net.Conn) {
	defer c.Close()
	var size [2]byte
	if _, err := io.ReadFull(c, size[:]); err != nil {
		return
	}
	query := make([]byte, binary.BigEndian.Uint16(size[:]))
	if _, err := io.ReadFull(c, query); err != nil {
		return
	}
	var p dnsmessage.Parser
	header, err := p.Start(query)
	if err != nil {
		return
	}
	q, err := p.Question()
	if err != nil {
		return
	}
	host := strings.TrimSuffix(q.Name.String(), ".")
	a := s.answer(host)
	if wait := s.wait(host+q.Type.String(), a.After); wait > 0 {
		gone := make(chan struct{})
		go func() { io.Copy(io.Discard, c); close(gone) }()
		select {
		case <-gone:
			return
		case <-clock.After(wait):
		}
	}
	reply := dnsmessage.Message{Header: dnsmessage.Header{ID: header.ID, Response: true, RecursionDesired: true, RecursionAvailable: true}, Questions: []dnsmessage.Question{q}}
	switch {
	case a.Fails:
		reply.RCode = dnsmessage.RCodeServerFailure
	case len(a.IPs) == 0:
		reply.RCode = dnsmessage.RCodeNameError
	}
	for _, ip := range a.IPs {
		h := dnsmessage.ResourceHeader{Name: q.Name, Type: q.Type, Class: q.Class}
		switch {
		case ip.Is4() && q.Type == dnsmessage.TypeA:
			reply.Answers = append(reply.Answers, dnsmessage.Resource{Header: h, Body: &dnsmessage.AResource{A: ip.As4()}})
		case ip.Is6() && q.Type == dnsmessage.TypeAAAA:
			reply.Answers = append(reply.Answers, dnsmessage.Resource{Header: h, Body: &dnsmessage.AAAAResource{AAAA: ip.As16()}})
		}
	}
	if packed, err := reply.Pack(); err == nil {
		c.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(packed))), packed...))
	}
}

func (s *nameServer) wait(question string, after time.Duration) time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := clock.Real{}.Now()
	first, again := s.asked[question]
	if !again || now.Sub(first) >= max(after, 0)+5*time.Second {
		first = now
	}
	s.asked[question] = first
	return after - now.Sub(first)
}
