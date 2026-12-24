//go:build !race

package check

import (
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
)

func TestFR_CHECK_03_4_Timing_BadServersStopWithin50msOfTheTimeout(t *testing.T) {
	url := broken(t)
	stop := func(name string, s Spec, reason Code, atTheEnd bool) {
		t.Helper()
		s.Timeout = 500 * time.Millisecond
		p := prober()
		elapsed := clock.Stopwatch()
		got := p.Probe(t.Context(), s)
		took := elapsed()
		low := s.Timeout - 50*time.Millisecond
		if !atTheEnd {
			low = 0
		}
		if got.Error != reason || took < low || took > s.Timeout+50*time.Millisecond {
			t.Error(name, "error", got.Error, "after", took)
		}
	}
	for _, c := range badServers {
		stop(c.path, httpSpec(url+c.path), c.reason, c.atTheEnd)
	}
	stop("tcp without a reply", tcpSpec(silentPort(t, "127.0.0.1", 0)), Timeout, true)
}
