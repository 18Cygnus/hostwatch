package httpx

import (
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"sync"

	"github.com/18cygnus/hostwatch/internal/clock"
)

const (
	connsPerAddress = 256
	connsAtMost     = 1024
)

func LimitConns(s *http.Server, files uint64, trusted []netip.Prefix, c clock.Clock, log *slog.Logger) {
	total := int(min(files-files/4, connsAtMost))
	var mu sync.Mutex
	var full, crowded clock.Tally
	open, from := map[net.Conn]string{}, map[string]int{}
	s.ConnState = func(conn net.Conn, state http.ConnState) {
		mu.Lock()
		defer mu.Unlock()
		switch state {
		case http.StateNew:
			ip, _ := parseAddr(conn.RemoteAddr().String())
			key, why, refused := "", "", &full
			if !contains(trusted, ip) {
				key = addressKey(ip)
			}
			switch {
			case len(open) >= total:
				why = "connections refused, the hub has as many open as it takes"
			case key != "" && from[key] >= connsPerAddress:
				why, refused = "connections refused, too many are open from one address; a reverse proxy belongs in trusted_proxies", &crowded
			default:
				open[conn] = key
				from[key]++
				return
			}
			conn.Close()
			if n := refused.Add(c.Now(), 1); n > 0 {
				log.Warn(why, "peer", ip, "refused", n, "open", len(open))
			}
		case http.StateClosed:
			if key, admitted := open[conn]; admitted {
				delete(open, conn)
				if from[key]--; from[key] == 0 {
					delete(from, key)
				}
			}
		}
	}
}
