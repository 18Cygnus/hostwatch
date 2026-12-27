package alert

import (
	"net/netip"
	"testing"
	"time"
)

func TestFR_ALERT_05_ARY110_AHostIsNotAccusedWhileTheQuestionIsOpenAndGetsTimeToReconnect(t *testing.T) {
	w := newWorld(t)
	w.only("host_offline")
	h := w.host("vps")
	h.up = true
	w.wait(5 * time.Minute)
	w.metric("UPDATE host_presence SET last_remote_ip = '198.51.100.7'")
	answering := false
	back := time.Duration(0)
	var asked []netip.Addr
	w.engine.Silent = func(a netip.Addr, since time.Duration, due bool) (time.Duration, bool, bool) {
		if due {
			asked = append(asked, a)
		}
		return max(0, back-since), false, !answering
	}
	h.up = false
	w.wait(10 * time.Minute)
	if got := w.incidents("host_offline", "vps"); len(got) != 0 {
		t.Fatalf("accused while nobody had answered: %v", got)
	}
	if len(asked) == 0 || asked[0] != netip.MustParseAddr("198.51.100.7") {
		t.Fatalf("asked about %v", asked)
	}
	answering, back = true, w.clock.Elapsed()
	asked = nil
	w.wait(4 * time.Minute)
	if got := w.incidents("host_offline", "vps"); len(got) != 0 {
		t.Fatalf("time without internet counted, or no time to reconnect: %v", got)
	}
	if len(asked) != 0 {
		t.Fatalf("asked %d times before the host could be accused", len(asked))
	}
	w.wait(2 * time.Minute)
	if got := w.incidents("host_offline", "vps"); len(got) != 1 {
		t.Fatalf("not reported after the return: %v", got)
	}
}
