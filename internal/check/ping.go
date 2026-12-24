package check

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"time"

	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"

	"github.com/18cygnus/hostwatch/internal/clock"
)

func listenICMP(network, address string) (net.PacketConn, error) {
	return icmp.ListenPacket(network, address)
}

func (p *Prober) ping(ctx context.Context, s Spec) (took time.Duration, err error) {
	elapsed := clock.Stopwatch()
	addrs, err := p.guard.Resolve(ctx, s.Target)
	for i, to := range addrs {
		share, cancel := context.WithTimeout(ctx, (s.Timeout-elapsed())/time.Duration(len(addrs)-i))
		rtt, failed := p.echo(share, to)
		cancel()
		if failed == nil {
			return rtt, nil
		}
		err = cmp.Or(err, failed)
	}
	return 0, err
}

func (p *Prober) echo(ctx context.Context, to netip.Addr) (time.Duration, error) {
	datagram, raw, local := "udp4", "ip4:icmp", "0.0.0.0"
	var request, reply icmp.Type = ipv4.ICMPTypeEcho, ipv4.ICMPTypeEchoReply
	if to.Is6() {
		datagram, raw, local = "udp6", "ip6:ipv6-icmp", "::"
		request, reply = ipv6.ICMPTypeEchoRequest, ipv6.ICMPTypeEchoReply
	}
	conn, err := p.listen(datagram, local)
	var target net.Addr = &net.UDPAddr{IP: to.AsSlice()}
	if err != nil {
		conn, err = p.listen(raw, local)
		target = &net.IPAddr{IP: to.AsSlice()}
	}
	if errors.Is(err, os.ErrPermission) {
		return 0, ICMPNotPermitted
	}
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.SetDeadline(time.Unix(1, 0)) })()

	nonce := []byte(rand.Text())
	packet := make([]byte, 1500)
	var sent []func() time.Duration
	deadline, _ := ctx.Deadline()
	for {
		turn, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		until, _ := turn.Deadline()
		conn.SetReadDeadline(until)
		if ctx.Err() != nil {
			return 0, os.ErrDeadlineExceeded
		}
		echo, err := (&icmp.Message{Type: request, Body: &icmp.Echo{Seq: len(sent), Data: nonce}}).Marshal(nil)
		if err != nil {
			return 0, err
		}
		sent = append(sent, clock.Stopwatch())
		if _, err := conn.WriteTo(echo, target); err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
			return 0, fmt.Errorf("%w: %w", Unreachable, err)
		}
		for {
			n, from, err := conn.ReadFrom(packet)
			if errors.Is(err, os.ErrDeadlineExceeded) && until.Before(deadline) {
				break
			}
			if err != nil {
				return 0, err
			}
			message, err := icmp.ParseMessage(reply.Protocol(), packet[:n])
			if err != nil || message.Type != reply || from.String() != target.String() {
				continue
			}
			if body, ok := message.Body.(*icmp.Echo); ok && bytes.Equal(body.Data, nonce) && body.Seq < len(sent) {
				return sent[body.Seq](), nil
			}
		}
	}
}
