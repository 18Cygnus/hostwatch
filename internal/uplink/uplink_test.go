package uplink

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type wire struct {
	mu        sync.Mutex
	delay     map[string]time.Duration
	refused   map[string]bool
	dialled   []string
	names     map[string]string
	witnesses []Witness
	broken    error
	routed    bool
	stepped   time.Duration
}

func (w *wire) Now() time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	return time.Now().Add(w.stepped)
}

func (w *wire) dial(ctx context.Context, address string) (net.Conn, error) {
	w.mu.Lock()
	w.dialled = append(w.dialled, address)
	delay, answers := w.delay[address]
	refused := w.refused[address]
	host, port, _ := net.SplitHostPort(address)
	if ip := w.names[host]; ip != "" {
		host = ip
	}
	w.mu.Unlock()
	if refused {
		time.Sleep(delay)
		return nil, errors.New("refused")
	}
	if !answers {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	select {
	case <-time.After(delay):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	n, _ := strconv.Atoi(port)
	return conn{net.TCPAddrFromAddrPort(netip.AddrPortFrom(netip.MustParseAddr(host), uint16(n)))}, nil
}

type conn struct{ remote net.Addr }

func (conn) Read([]byte) (int, error)         { return 0, io.EOF }
func (conn) Write(p []byte) (int, error)      { return len(p), nil }
func (conn) Close() error                     { return nil }
func (conn) LocalAddr() net.Addr              { return nil }
func (c conn) RemoteAddr() net.Addr           { return c.remote }
func (conn) SetDeadline(time.Time) error      { return nil }
func (conn) SetReadDeadline(time.Time) error  { return nil }
func (conn) SetWriteDeadline(time.Time) error { return nil }

func (w *wire) lookup(_ context.Context, host string) ([]netip.Addr, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if ip := w.names[host]; ip != "" {
		return []netip.Addr{netip.MustParseAddr(ip)}, nil
	}
	return nil, errors.New("no answer")
}

func (w *wire) asked() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := w.dialled
	w.dialled = nil
	return out
}

type rig struct {
	*Uplink
	t      *testing.T
	wire   *wire
	db     *sqlitex.DB
	events []string
	mu     sync.Mutex
}

const (
	beat  = "beat.test:443"
	push  = "push.test:443"
	other = "203.0.113.9:80"
)

func newRig(t *testing.T) *rig {
	t.Helper()
	db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: t.TempDir(), Readers: 2})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	w := &wire{delay: map[string]time.Duration{}, refused: map[string]bool{}, routed: true,
		names:     map[string]string{"beat.test": "203.0.113.1", "push.test": "203.0.113.2", "lan.test": "10.0.0.2"},
		witnesses: []Witness{{"beat.test", "443", true, false, 0}, {"push.test", "443", true, false, 0}, {"203.0.113.9", "80", false, false, 0}}}
	r := &rig{t: t, wire: w, db: db}
	r.build()
	r.learn(t.Context())
	return r
}

func (r *rig) build() {
	r.t.Helper()
	u, err := New(r.t.Context(), Options{DB: r.db, Clock: r.wire, Timers: clock.RealTimers(), Dial: r.wire.dial, Lookup: r.wire.lookup,
		Witnesses: func(context.Context) ([]Witness, error) {
			r.wire.mu.Lock()
			defer r.wire.mu.Unlock()
			return slices.Clone(r.wire.witnesses), r.wire.broken
		},
		Routed: func() bool {
			r.wire.mu.Lock()
			defer r.wire.mu.Unlock()
			return r.wire.routed
		},
		Publish: func(name string, _ any) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.events = append(r.events, name)
		},
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		r.t.Fatal(err)
	}
	r.Uplink = u
}

func (r *rig) up(addresses ...string) {
	r.wire.mu.Lock()
	defer r.wire.mu.Unlock()
	clear(r.wire.delay)
	for _, a := range addresses {
		r.wire.delay[a] = 10 * time.Millisecond
	}
}

func (r *rig) outage() (o storemetrics.Outage) {
	r.t.Helper()
	if err := r.db.Metrics.Reader.Do(r.t.Context(), func(tx *sqlitex.Tx) (err error) {
		o, err = storemetrics.ReadOutage(r.t.Context(), tx)
		return err
	}); err != nil {
		r.t.Fatal(err)
	}
	return o
}

func (r *rig) history() (out []string) {
	r.t.Helper()
	if err := r.db.Metrics.Reader.Do(r.t.Context(), func(tx *sqlitex.Tx) error {
		rows, err := tx.Query("SELECT (ts - (SELECT min(ts) FROM hub_events)) || ' ' || level || ' ' || text FROM hub_events ORDER BY id")
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				return err
			}
			out = append(out, s)
		}
		return rows.Err()
	}); err != nil {
		r.t.Fatal(err)
	}
	return out
}

func (r *rig) silent(due bool) (down, wait bool) {
	_, down, wait = r.Silent(netip.MustParseAddr("198.51.100.1"), r.Timers.Elapsed(), due)
	return down, wait
}

func (r *rig) fails(host string, lookup bool) bool {
	return r.Unreached(r.Timers.Elapsed(), host, lookup)
}

func later() {
	time.Sleep(reuse)
	synctest.Wait()
}

func inBubble(t *testing.T, story func(t *testing.T, r *rig)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		story(t, r)
		time.Sleep(budget)
	})
}

func TestFR_CHECK_06_ARY110_OneAnswerIsEnoughAndTheHeartbeatIsAskedFirst(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.up(beat, push, other)
		if r.fails("198.51.100.1", false) {
			t.Fatal("excused while the heartbeat answers")
		}
		if got := r.wire.asked(); !slices.Equal(got, []string{beat}) {
			t.Fatalf("dialled %v", got)
		}
		later()
		r.up(push)
		start := time.Now()
		if r.fails("198.51.100.1", false) {
			t.Fatal("excused while a channel answers")
		}
		if got, took := r.wire.asked(), time.Since(start); len(got) != 3 || got[0] != beat || !slices.Contains(got, push) || took < hedge || took > hedge+time.Second {
			t.Fatalf("dialled %v in %s", got, took)
		}
		later()
		r.up(other)
		r.wire.refused[beat] = true
		start = time.Now()
		if r.fails("198.51.100.1", false) {
			t.Fatal("excused while a check target answers")
		}
		if took := time.Since(start); took > hedge+time.Second {
			t.Fatalf("a refused witness is not waited for, took %s", took)
		}
	})
}

func TestFR_CHECK_06_ARY110_NoAnswerIsAnOutageWithinTheBudgetAndOneQuestionServesAll(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.up()
		start := time.Now()
		var excused sync.WaitGroup
		got := make(chan bool, 60)
		for range 60 {
			excused.Go(func() { got <- r.fails("198.51.100.1", false) })
		}
		excused.Wait()
		close(got)
		for ok := range got {
			if !ok {
				t.Fatal("judged while nobody answers")
			}
		}
		if took, asked := time.Since(start), r.wire.asked(); took > budget || len(asked) != 3 {
			t.Fatalf("%d connections in %s", len(asked), took)
		}
		if o := r.outage(); o.Times != 1 || o.Cut == 0 {
			t.Errorf("record %+v", o)
		}
		if got := r.history(); !slices.Equal(got, []string{"0 warn The hub lost its internet connection"}) {
			t.Errorf("history %q", got)
		}
	})
}

func TestFR_CHECK_06_ARY110_TheOutageStartsWithTheProbeAndEndsWithAnAnswer(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.up()
		began := r.Timers.Elapsed()
		first := time.Now().Unix()
		time.Sleep(12 * time.Second)
		if !r.Unreached(began, "198.51.100.1", false) {
			t.Fatal("judged")
		}
		if o := r.outage(); o.Cut != first || o.Since != first {
			t.Errorf("record %+v, the probe began at %d", o, first)
		}
		time.Sleep(29 * time.Minute)
		r.up(beat)
		probe := r.Timers.Elapsed()
		later()
		r.tick(t.Context())
		time.Sleep(time.Second)
		if r.fails("198.51.100.1", false) {
			t.Fatal("a probe that started after the internet was back is excused")
		}
		if !r.Unreached(probe, "198.51.100.1", false) {
			t.Error("a probe that started during the outage is judged")
		}
		o := r.outage()
		if o.Cut != 0 || time.Now().Unix()-o.Back > 15 || o.Since != first || o.Since != o.Back-o.Seconds {
			t.Errorf("record %+v", o)
		}
		if got := r.history(); len(got) != 2 || !strings.Contains(got[1], "ok The hub is back online after 29m") {
			t.Errorf("history %q", got)
		}
		if len(r.events) != 2 || r.events[0] != "hub.status_changed" {
			t.Errorf("published %v", r.events)
		}
	})
}

func TestFR_CHECK_06_ARY110_WhatFailedWhileTheHubWasCutOffStartsNoSecondOutage(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.up()
		r.fails("198.51.100.1", false)
		later()
		probe := r.Timers.Elapsed()
		time.Sleep(time.Second)
		r.up()
		r.fails("198.51.100.2", false)
		r.wire.witnesses = append(r.wire.witnesses, Witness{"203.0.113.8", "80", false, false, 0})
		r.up("203.0.113.8:80")
		r.tick(t.Context())
		if r.outage().Cut != 0 {
			t.Fatal("still cut off")
		}
		r.wire.asked()
		r.up()
		if !r.Unreached(probe, "198.51.100.1", false) || len(r.wire.asked()) != 0 {
			t.Error("a probe from the outage is judged, or asked about")
		}
		r.cut(probe, false)
		if o := r.outage(); o.Cut != 0 || o.Times != 1 {
			t.Errorf("evidence from before the return started another outage: %+v", o)
		}
		r.up(beat)
		time.Sleep(time.Second)
		if r.fails("198.51.100.1", false) || r.outage().Times != 1 {
			t.Error("a failure remembered from the outage was believed after it")
		}
	})
}

func TestFR_CHECK_06_ARY110_AHubClockThatStepsDuringTheOutageDoesNotStretchIt(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.up()
		r.fails("198.51.100.1", false)
		time.Sleep(10 * time.Minute)
		r.wire.stepped = 5 * time.Hour
		r.up(beat)
		r.tick(t.Context())
		o := r.outage()
		if o.Seconds < 10*60 || o.Seconds > 11*60 || o.Since != o.Back-o.Seconds || o.Back != r.wire.Now().Unix() {
			t.Errorf("record %+v at %d", o, r.wire.Now().Unix())
		}
	})
}

func TestFR_CHECK_06_ARY110_AHostFindsTheHubWithoutARoute(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.wire.routed = false
		if down, wait := r.silent(false); !down || wait || r.outage().Cut == 0 {
			t.Errorf("down %v wait %v, record %+v", down, wait, r.outage())
		}
	})
}

func TestFR_CHECK_06_ARY110_TheFailingTargetIsNotItsOwnWitness(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.wire.witnesses = []Witness{{"beat.test", "443", true, false, 0}}
		r.learn(t.Context())
		r.up()
		if r.fails("203.0.113.1", false) {
			t.Error("the only witness is the target's own address")
		}
		later()
		r.wire.names["alias.test"] = "203.0.113.1"
		if r.fails("alias.test", false) {
			t.Error("the only witness is the target under another name")
		}
		later()
		if r.fails("beat.test", true) {
			t.Error("the only witness has the name of the target")
		}
		later()
		if !r.fails("198.51.100.1", false) {
			t.Error("an independent witness was silent")
		}
	})
}

func TestFR_CHECK_06_ARY110_OnlyAPublicHeartbeatOrChannelMakesTheHubGuess(t *testing.T) {
	for name, witnesses := range map[string][]Witness{
		"nothing":                  nil,
		"only a check target":      {{"203.0.113.9", "80", false, false, 0}},
		"a heartbeat on the LAN":   {{"lan.test", "443", true, false, 0}, {"203.0.113.9", "80", false, false, 0}},
		"a LAN address":            {{"192.168.1.2", "443", true, false, 0}, {"203.0.113.9", "80", false, false, 0}},
		"a tailnet address":        {{"100.64.1.2", "443", true, false, 0}, {"203.0.113.9", "80", false, false, 0}},
		"a name never looked up":   {{"gone.test", "443", true, false, 0}, {"203.0.113.9", "80", false, false, 0}},
		"a ping check and no port": {{"203.0.113.1", "", true, false, 0}, {"203.0.113.9", "80", false, false, 0}},
	} {
		t.Run(name, func(t *testing.T) {
			inBubble(t, func(t *testing.T, r *rig) {
				r.wire.witnesses = witnesses
				r.learn(t.Context())
				r.up()
				if r.fails("198.51.100.1", false) || len(r.wire.asked()) > 0 || r.outage().Times > 0 {
					t.Error("the hub guessed")
				}
			})
		})
	}
}

func TestFR_CHECK_12_ARY110_AWitnessThatNowAnswersFromTheLANDoesNotCount(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.wire.names["beat.test"], r.wire.names["push.test"] = "10.0.0.9", "192.168.1.9"
		r.up(beat, push)
		if !r.fails("198.51.100.1", false) {
			t.Error("an answer from the home network vouched for the internet")
		}
	})
}

func TestFR_CHECK_12_ARY110_ALocalTargetIsNeverExcused(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.up()
		for _, host := range []string{"10.0.0.7", "192.168.1.1", "fd00::2", "lan.test"} {
			if r.fails(host, false) {
				t.Errorf("%s excused", host)
			}
		}
		if len(r.wire.asked()) > 0 {
			t.Error("witnesses asked about the home network")
		}
		if !r.fails("100.64.3.3", false) {
			t.Error("a tailnet address is beyond the LAN")
		}
	})
}

func TestFR_CHECK_12_ARY110_AFailedLookupAsksOnlyWitnessesWithNames(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.up(other)
		if !r.fails("site.test", true) {
			t.Fatal("names are not looked up, yet the hub is not offline")
		}
		if got := r.wire.asked(); slices.Contains(got, other) {
			t.Errorf("an address answered for the names: %v", got)
		}
		later()
		if r.fails("198.51.100.1", false) {
			t.Error("a failure that needed no lookup is judged while an address answers")
		}
		if o := r.outage(); o.Cut == 0 {
			t.Error("an address answering ended an outage of the names")
		}
		later()
		r.tick(t.Context())
		if r.outage().Cut == 0 {
			t.Error("the loop ended it too")
		}
		later()
		r.up(beat)
		r.tick(t.Context())
		if o := r.outage(); o.Cut != 0 {
			t.Errorf("a name answered, record %+v", o)
		}
	})
}

func TestFR_CHECK_06_ARY110_AHubWithoutARouteIsOfflineWithoutAsking(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.wire.witnesses = nil
		r.wire.routed = false
		if !r.fails("198.51.100.1", false) || r.fails("10.0.0.2", false) {
			t.Error("outside targets are excused and local ones are not")
		}
		if down, wait := r.silent(true); !down || wait {
			t.Errorf("host: down %v wait %v", down, wait)
		}
		later()
		r.tick(t.Context())
		if r.outage().Cut == 0 {
			t.Error("back without a route")
		}
		r.wire.routed = true
		r.tick(t.Context())
		if r.outage().Cut != 0 {
			t.Error("the route is back and there is nobody to ask")
		}
	})
}

func TestFR_ALERT_05_ARY110_TheEngineIsNeverKeptWaiting(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.up()
		start := time.Now()
		if _, wait := r.silent(false); wait || len(r.wire.asked()) > 0 {
			t.Fatal("asked about a host that is not due")
		}
		for range 3 {
			if _, wait := r.silent(true); !wait {
				t.Fatal("judged before anyone answered")
			}
		}
		if time.Since(start) != 0 {
			t.Fatal("the engine waited")
		}
		later()
		if down, wait := r.silent(true); !down || wait || len(r.wire.asked()) != 3 {
			t.Errorf("offline: down %v wait %v", down, wait)
		}
		r.up(beat)
		time.Sleep(5 * time.Minute)
		r.tick(t.Context())
		if down, wait := r.silent(false); down || wait {
			t.Errorf("still down %v %v", down, wait)
		}
		if _, wait := r.silent(true); !wait {
			t.Error("nobody asked since the return")
		}
		later()
		time.Sleep(time.Second)
		r.wire.asked()
		again := func(after time.Duration, what string, wantWait bool, dials int) {
			t.Helper()
			time.Sleep(after)
			_, wait := r.silent(true)
			time.Sleep(time.Second)
			synctest.Wait()
			if got := r.wire.asked(); wait != wantWait || len(got) != dials {
				t.Errorf("%s: wait %v, dialled %v", what, wait, got)
			}
		}
		again(0, "an answer of 10 s ago vouches and is renewed", false, 1)
		again(reuse-2*time.Second, "a fresh answer is not renewed", false, 0)
		again(vouchFor-reuse-2*time.Second, "an answer of just under 30 s vouches", false, 1)
		r.up(beat)
		again(vouchFor, "an older one does not", true, 1)
		later()
	})
}

func TestFR_ALERT_05_ARY110_R10_OnlyTheTimeWithoutInternetSinceTheLastReportIsTakenOff(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		off := func(d time.Duration) {
			r.up()
			r.fails("198.51.100.1", false)
			time.Sleep(d - reuse)
			r.up(beat)
			later()
			r.tick(t.Context())
		}
		lost := func(since time.Duration) time.Duration {
			got, _, _ := r.Silent(netip.MustParseAddr("198.51.100.1"), since, false)
			return got
		}
		start := r.Timers.Elapsed()
		time.Sleep(time.Minute)
		off(5 * time.Minute)
		between := r.Timers.Elapsed()
		time.Sleep(time.Minute)
		off(2 * time.Minute)
		end := r.Timers.Elapsed()
		for since, want := range map[time.Duration]time.Duration{start: 7 * time.Minute, between: 2 * time.Minute, end: 0, between - 3*time.Minute: 5 * time.Minute} {
			if got := lost(since); (got - want).Abs() > 20*time.Second {
				t.Errorf("since %s: %s lost, want %s", since, got, want)
			}
		}
		r.up()
		later()
		r.fails("198.51.100.1", false)
		time.Sleep(3 * time.Minute)
		if got := lost(end); (got - 3*time.Minute).Abs() > 20*time.Second {
			t.Errorf("while the hub is still out: %s", got)
		}
		r.up(beat)
		later()
		r.tick(t.Context())
		time.Sleep(25 * time.Hour)
		r.up()
		off(time.Minute)
		if got := lost(start); (got - time.Minute).Abs() > 20*time.Second {
			t.Errorf("outages of yesterday are still counted: %s", got)
		}
	})
}

func TestFR_HUB_05_ARY110_AnOutageOutlivesARestart(t *testing.T) {
	for name, still := range map[string]bool{"restarted while still offline": true, "restarted and the line is back": false} {
		t.Run(name, func(t *testing.T) {
			inBubble(t, func(t *testing.T, r *rig) {
				watch := func() {
					for range 20 {
						time.Sleep(tickEvery)
						r.tick(t.Context())
					}
				}
				start := time.Now()
				r.up()
				r.fails("198.51.100.1", false)
				watch()
				time.Sleep(time.Minute)
				synctest.Wait()
				r.build()
				if down, _ := r.silent(false); !down {
					t.Error("the outage was forgotten")
				}
				if still {
					watch()
				}
				r.up(beat)
				later()
				r.tick(t.Context())
				got := r.outage()
				if off := time.Duration(got.Seconds)*time.Second - time.Since(start); got.Cut != 0 || off.Abs() > 10*time.Second || got.Times != 1 {
					t.Errorf("record %+v, off by %s", got, off)
				}
			})
		})
	}
}

func TestFR_HUB_05_ARY110_UnreadWitnessesChangeNothing(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.up()
		r.wire.broken = errors.New("busy")
		if r.fails("198.51.100.1", false) || r.outage().Times > 0 {
			t.Fatal("cut on a read error")
		}
		r.wire.broken = nil
		r.fails("198.51.100.1", false)
		r.wire.broken = errors.New("busy")
		r.tick(t.Context())
		if !r.fails("198.51.100.1", false) || r.outage().Cut == 0 {
			t.Error("a read error ended the outage")
		}
	})
}

func TestFR_ALERT_06_ARY110_WhatIsOutsideTheHomeNetwork(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.wire.witnesses = append(r.wire.witnesses, Witness{"lan.test", "80", false, false, 0})
		r.learn(t.Context())
		for target, want := range map[string]bool{
			"https://beat.test/x":       true,
			"http://lan.test/":          false,
			"10.0.0.2:22":               false,
			"198.51.100.1":              true,
			"100.64.0.1:22":             true,
			"http://never.example.net/": true,
			"http://nas/":               false,
			"http://printer.local/":     false,
			"router.LAN.:80":            false,
			"db.internal:5432":          false,
			"http://x.home.arpa/":       false,
		} {
			if got := r.Outside(target); got != want {
				t.Errorf("Outside(%q) = %v", target, got)
			}
		}
	})
}

func TestFR_ALERT_05_ARY110_R1_AServerWithTwoAddressesIsNotItsOwnWitness(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.wire.witnesses = []Witness{{"push.test", "443", true, false, 0}}
		r.Lookup = func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("203.0.113.2"), netip.MustParseAddr("2a01:4f8:1:2::1")}, nil
		}
		clear(r.known.Addresses)
		r.learn(t.Context())
		r.up()
		if r.fails("203.0.113.2", false) {
			t.Error("a check of the address of the dead server is excused")
		}
		for _, a := range []string{"203.0.113.2", "2a01:4f8:1:2::1", "2a01:4f8:1:2::99"} {
			later()
			r.Silent(netip.MustParseAddr(a), r.Timers.Elapsed(), true)
			later()
			if r.outage().Cut != 0 {
				t.Errorf("%s: the hub calls itself offline", a)
			}
		}
		later()
		if !r.fails("2a01:4f8:1:3::1", false) {
			t.Error("another network is another machine")
		}
	})
}

func (r *rig) failing(t *testing.T, addresses ...string) {
	t.Helper()
	r.wire.mu.Lock()
	for i, w := range r.wire.witnesses {
		r.wire.witnesses[i].Failing = slices.Contains(addresses, net.JoinHostPort(w.Host, w.Port))
	}
	r.wire.mu.Unlock()
	r.learn(t.Context())
}

func TestFR_HUB_05_ARY110_R2_AWitnessThatFellSilentLongBeforeIsNoEvidence(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.wire.witnesses = []Witness{{"beat.test", "443", true, false, 0}}
		r.learn(t.Context())
		r.failing(t, beat)
		time.Sleep(doubtAfter + time.Second)
		r.up()
		if r.fails("198.51.100.1", false) {
			t.Error("a heartbeat that has been failing for minutes hides a dead server")
		}
		r.wire.witnesses = append(r.wire.witnesses, Witness{"203.0.113.9", "80", false, false, 0})
		r.up(beat)
		later()
		r.wire.asked()
		if r.fails("198.51.100.1", false) || !slices.Contains(r.wire.asked(), beat) || r.outage().Times > 0 {
			t.Error("a doubtful witness is still asked and its answer counts")
		}
		r.wire.witnesses = r.wire.witnesses[:1]
		r.failing(t)
		r.up()
		later()
		if !r.fails("198.51.100.1", false) {
			t.Error("it answers again, so its silence counts again")
		}
	})
}

func TestFR_HUB_05_ARY110_R2_WhatJustStartedFailingStillCountsAndKeepsCountingThroughALongOutage(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.wire.witnesses = []Witness{{"beat.test", "443", true, false, 0}}
		r.learn(t.Context())
		r.failing(t, beat)
		time.Sleep(doubtAfter - time.Second)
		r.up()
		if !r.fails("198.51.100.1", false) {
			t.Fatal("not offline")
		}
		r.build()
		time.Sleep(30 * time.Hour)
		r.tick(t.Context())
		if r.outage().Cut == 0 {
			t.Error("a long outage lost the witnesses of its start, also over a restart")
		}
	})
}

func TestFR_HUB_05_ARY110_R2_WhatFailsWhileAnotherEntryAnswersIsNotFailing(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.wire.witnesses = []Witness{{"beat.test", "443", true, true, 0}, {"beat.test", "443", false, false, 0}}
		r.learn(t.Context())
		time.Sleep(doubtAfter + time.Second)
		r.up()
		if !r.fails("198.51.100.1", false) {
			t.Error("the address answers for one of them, so its silence counts")
		}
	})
}

func TestFR_CHECK_06_ARY110_R3_ATargetThatWasAlreadyFailingStartsNoOutage(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.failing(t, other)
		later()
		r.up()
		if r.fails("203.0.113.9", false) || len(r.wire.asked()) > 0 {
			t.Error("asked again about a site that was down before")
		}
		r.wire.witnesses = append(r.wire.witnesses, Witness{"203.0.113.9", "8080", false, false, 0})
		if !r.fails("203.0.113.9", false) {
			t.Error("a port that was down before hides the outage from its neighbour")
		}
	})
}

func TestFR_CHECK_12_ARY110_R4_NamesOfOneDomainDoNotVouchForEachOther(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.wire.names["ntfy.mine.test"] = "203.0.113.2"
		r.wire.witnesses = []Witness{{"ntfy.mine.test", "443", true, false, 0}, {"203.0.113.9", "80", false, false, 0}}
		r.learn(t.Context())
		r.up(other)
		if r.fails("app.mine.test", true) {
			t.Error("the DNS of one domain is down and the hub calls itself offline")
		}
		later()
		if !r.fails("app.theirs.test", true) {
			t.Error("another domain is judged by it")
		}
	})
}

func TestFR_HUB_05_ARY110_R5_StoppingTheHubIsNoOutage(t *testing.T) {
	for name, ask := range map[string]func(r *rig){
		"a check": func(r *rig) { r.fails("198.51.100.1", false) },
		"a host":  func(r *rig) { r.silent(true) },
	} {
		t.Run(name, func(t *testing.T) {
			inBubble(t, func(t *testing.T, r *rig) {
				ctx, stop := context.WithCancel(t.Context())
				r.ctx = ctx
				r.up()
				go func() { time.Sleep(time.Second); stop() }()
				ask(r)
				later()
				if r.outage().Cut != 0 || len(r.history()) > 0 {
					t.Error("a hub that stops writes that it lost its internet")
				}
			})
		})
	}
}

func TestFR_CHECK_12_ARY110_R8_ALocalNameWithoutDNSIsJudged(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.up()
		for _, name := range []string{"nas.lan", "printer", "pi.home.arpa"} {
			if r.fails(name, true) {
				t.Errorf("%s excused", name)
			}
		}
	})
}

func TestFR_CHECK_12_ARY110_R9_ANameThatIsGoneIsLookedUpOnceAnHour(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		n, was := 0, r.Lookup
		r.Lookup = func(ctx context.Context, h string) ([]netip.Addr, error) {
			if h == "gone.test" {
				n++
			}
			return was(ctx, h)
		}
		r.wire.witnesses = append(r.wire.witnesses, Witness{"gone.test", "80", false, false, 0})
		for range 360 {
			r.tick(t.Context())
			time.Sleep(tickEvery)
		}
		if n != 1 {
			t.Errorf("%d lookups in a healthy hour", n)
		}
	})
}

func TestFR_HUB_05_ARY110_C17_NoMoreThanEightWitnessesAreAsked(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		for i := range 20 {
			r.wire.witnesses = append(r.wire.witnesses, Witness{fmt.Sprintf("203.0.113.%d", 100+i), "80", false, false, 0})
		}
		r.up()
		var asking sync.WaitGroup
		for range 60 {
			asking.Go(func() { r.fails("198.51.100.1", false) })
		}
		asking.Wait()
		if got := r.wire.asked(); len(got) > most {
			t.Errorf("%d connections", len(got))
		}
	})
}

func TestFR_HUB_05_ARY110_R2_ForAServerTheDoubtIsCountedFromWhenItFellSilent(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.wire.witnesses = []Witness{{"beat.test", "443", true, false, 0}}
		r.learn(t.Context())
		silent := r.Timers.Elapsed()
		time.Sleep(10 * time.Second)
		r.failing(t, beat)
		time.Sleep(doubtAfter + time.Minute)
		r.up()
		host := netip.MustParseAddr("198.51.100.1")
		r.Silent(host, silent, true)
		later()
		if _, down, _ := r.Silent(host, silent, true); !down {
			t.Error("a witness that fell silent after the server did is evidence")
		}
	})
}

func TestFR_HUB_05_ARY110_R2_DoubtfulWitnessesDoNotCrowdOutTheOthers(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.wire.witnesses = []Witness{{"beat.test", "443", true, true, 0}}
		for i := range most {
			r.wire.witnesses = append(r.wire.witnesses, Witness{fmt.Sprintf("203.0.113.%d", 100+i), "80", false, true, 0})
		}
		r.wire.witnesses = append(r.wire.witnesses, Witness{"203.0.113.9", "80", false, false, 0})
		r.learn(t.Context())
		time.Sleep(doubtAfter + time.Second)
		r.up()
		if !r.fails("198.51.100.1", false) {
			t.Error("the one witness that is evidence was left out")
		}
	})
}

func TestFR_HUB_05_ARY110_EveryWitnessIsAskedBeforeTheHubCallsItselfOffline(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.wire.witnesses = r.wire.witnesses[:1]
		for i := range most - 1 {
			r.wire.witnesses = append(r.wire.witnesses, Witness{fmt.Sprintf("203.0.113.%d", 100+i), "80", false, false, 0})
		}
		last := fmt.Sprintf("203.0.113.%d:80", 100+most-2)
		r.up(last)
		start := time.Now()
		if r.fails("198.51.100.1", false) {
			t.Error("the last witness answers and was never asked")
		}
		if took := time.Since(start); took > 2*hedge {
			t.Errorf("took %s", took)
		}
	})
}

func TestFR_HUB_05_ARY110_V1_AnOutsideAnswerSinceTheProbeStartedIsProofWithoutAskingAgain(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.up()
		probe := r.Timers.Elapsed()
		time.Sleep(3 * time.Second)
		r.wire.witnesses[2].Answered = time.Now().Unix()
		if r.Unreached(probe, "198.51.100.1", false) || len(r.wire.asked()) > 0 || r.outage().Times > 0 {
			t.Error("a check passed outside after the probe started, yet the hub asked or gave up")
		}
		later()
		if !r.fails("198.51.100.1", false) {
			t.Error("an answer from before the probe started is no proof")
		}
		later()
		r.wire.witnesses[2].Answered = time.Now().Unix() + 1
		r.tick(t.Context())
		if r.outage().Cut != 0 {
			t.Error("an answer since the outage was found ends it")
		}
	})
}

func TestFR_HUB_05_ARY110_V1_TheFailedMachineTakesNoneOfTheEightPlaces(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.wire.witnesses = r.wire.witnesses[:1]
		for port := range most {
			r.wire.witnesses = append(r.wire.witnesses, Witness{"198.51.100.1", strconv.Itoa(8000 + port), false, false, 0})
		}
		r.wire.witnesses = append(r.wire.witnesses, Witness{"203.0.113.9", "80", false, false, 0})
		r.up(other)
		if r.fails("198.51.100.1", false) || !slices.Contains(r.wire.asked(), other) {
			t.Error("the one witness on another machine was left out")
		}
	})
}

func TestFR_HUB_05_ARY110_V1_EachMachineIsAskedBeforeAnyIsAskedTwice(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.wire.witnesses = r.wire.witnesses[:1]
		for port := range most {
			r.wire.witnesses = append(r.wire.witnesses, Witness{"203.0.113.50", strconv.Itoa(8000 + port), false, false, 0})
		}
		r.wire.witnesses = append(r.wire.witnesses, Witness{"203.0.113.9", "80", false, false, 0})
		r.up(other)
		if r.fails("198.51.100.1", false) {
			t.Error("one dead machine filled the list")
		}
	})
}

func TestFR_CHECK_06_ARY110_V3_AnAnswerStartedBeforeTheProbeProvesNothing(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.up(beat)
		if r.fails("198.51.100.1", false) {
			t.Fatal("excused while the heartbeat answers")
		}
		time.Sleep(3 * time.Second)
		r.up()
		if !r.fails("198.51.100.1", false) {
			t.Error("the line dropped after that answer, yet it was believed")
		}
	})
}

func TestFR_HUB_05_ARY110_V3_NoMoreThanEightConnectionsInTenSeconds(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.up(beat)
		for range 30 {
			time.Sleep(100 * time.Millisecond)
			r.fails("198.51.100.1", false)
		}
		if got := r.wire.asked(); len(got) != most {
			t.Errorf("%d connections in 3 s", len(got))
		}
		if r.outage().Times > 0 {
			t.Error("a question the limit did not allow was taken as silence")
		}
		clear(r.tried)
		host := netip.MustParseAddr("198.51.100.1")
		r.Silent(host, r.Timers.Elapsed(), true)
		time.Sleep(time.Second)
		if _, down, wait := r.Silent(host, r.Timers.Elapsed(), true); down || !wait {
			t.Error("the limit counted as an answer for the host")
		}
		later()
	})
}

func TestFR_CHECK_06_ARY110_FailuresCloseTogetherShareTheSilenceOfEightWitnesses(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		for i := range most {
			address := fmt.Sprintf("203.0.113.%d:80", 20+i)
			r.wire.refused[address], r.wire.delay[address] = true, 50*time.Millisecond
			r.wire.witnesses = append(r.wire.witnesses, Witness{fmt.Sprintf("203.0.113.%d", 20+i), "80", false, false, 0})
		}
		r.wire.refused[beat], r.wire.refused[push], r.wire.refused[other] = true, true, true
		judged := make(chan bool, 40)
		for range cap(judged) {
			go func() { judged <- !r.fails("198.51.100.1", false) }()
			time.Sleep(20 * time.Millisecond)
		}
		wrong := 0
		for range cap(judged) {
			if <-judged {
				wrong++
			}
		}
		if wrong > 0 || r.outage().Times != 1 {
			t.Errorf("%d of %d failures were held against the target, %d outages", wrong, cap(judged), r.outage().Times)
		}
	})
}

func TestFR_CHECK_06_ARY110_V3_AFailureTheLimitKeptFromAskingIsExcusedWhileOffline(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.up()
		for range most {
			time.Sleep(10 * time.Millisecond)
			r.fails("198.51.100.1", false)
		}
		r.dials = slices.Repeat([]time.Duration{r.Timers.Elapsed()}, most)
		for _, lookup := range []bool{false, true} {
			host := "198.51.100.1"
			if lookup {
				host = "other.test"
			}
			time.Sleep(10 * time.Millisecond)
			if !r.fails(host, lookup) {
				t.Errorf("lookup %v: judged while offline", lookup)
			}
		}
	})
}

func TestFR_HUB_05_ARY110_V6_TheOutageIsToldFromTheLastProofOfLife(t *testing.T) {
	for name, c := range map[string]struct {
		proof Witness
		ago   time.Duration
		want  time.Duration
	}{
		"a check":                     {Witness{"203.0.113.9", "80", false, false, 0}, 40 * time.Second, 40 * time.Second},
		"a server that reported":      {Witness{"198.51.100.7", "", false, false, 0}, 12 * time.Second, 12 * time.Second},
		"a server on the LAN":         {Witness{"10.0.0.7", "", false, false, 0}, 12 * time.Second, 0},
		"a tailnet server":            {Witness{"100.64.0.7", "", false, false, 0}, 12 * time.Second, 0},
		"a proof far too old to mean": {Witness{"198.51.100.7", "", false, false, 0}, proofAge + time.Second, 0},
	} {
		t.Run(name, func(t *testing.T) {
			inBubble(t, func(t *testing.T, r *rig) {
				time.Sleep(time.Hour)
				proof := c.proof
				proof.Answered = time.Now().Add(-c.ago).Unix()
				r.wire.witnesses = append(r.wire.witnesses, proof)
				r.up()
				detected := time.Now().Unix()
				r.fails("198.51.100.1", false)
				o := r.outage()
				if got := time.Duration(detected-o.Cut) * time.Second; got != c.want || o.Since != o.Cut {
					t.Fatalf("told from %s before, want %s", got, c.want)
				}
				time.Sleep(5 * time.Minute)
				r.up(beat)
				r.tick(t.Context())
				if o = r.outage(); time.Duration(o.Seconds)*time.Second < 5*time.Minute+c.want || o.Since != o.Back-o.Seconds {
					t.Errorf("record %+v", o)
				}
			})
		})
	}
}

func TestFR_HUB_05_ARY110_V6_AProofFromBeforeTheLastOutageIsNotCountedTwice(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.wire.witnesses = append(r.wire.witnesses, Witness{"198.51.100.7", "", false, false, time.Now().Unix()})
		time.Sleep(time.Minute)
		r.up()
		r.fails("198.51.100.1", false)
		time.Sleep(time.Minute)
		r.up(beat)
		r.tick(t.Context())
		restored := time.Now().Unix()
		time.Sleep(30 * time.Second)
		r.up()
		r.fails("198.51.100.1", false)
		if o := r.outage(); o.Cut < restored {
			t.Errorf("record %+v, the line was back at %d", o, restored)
		}
	})
}

func TestFR_ALERT_05_ARY110_V7_OnlyATailnetHostWithoutAWitnessIsJudgedByAHubWithoutARoute(t *testing.T) {
	for name, c := range map[string]struct {
		address   string
		witnesses bool
		judged    bool
	}{
		"tailnet, no witness":   {"100.64.0.7", false, true},
		"tailnet v6":            {"fd7a:115c:a1e0::7", false, true},
		"public, no witness":    {"198.51.100.1", false, false},
		"tailnet, with witness": {"100.64.0.7", true, false},
	} {
		t.Run(name, func(t *testing.T) {
			inBubble(t, func(t *testing.T, r *rig) {
				if !c.witnesses {
					r.wire.witnesses = nil
				}
				r.up()
				r.wire.routed = false
				_, down, wait := r.Silent(netip.MustParseAddr(c.address), r.Timers.Elapsed(), true)
				if got := !down && !wait; got != c.judged {
					t.Errorf("judged %v, down %v wait %v", got, down, wait)
				}
			})
		})
	}
}
