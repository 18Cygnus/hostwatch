package uplink

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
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
	"github.com/18cygnus/hostwatch/internal/testkit"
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
	lookups   int
	slow      time.Duration
	stepped   time.Duration
}

func (w *wire) Now() time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	return time.Now().Add(w.stepped)
}

func (w *wire) dial(ctx context.Context, address string) (net.Conn, error) {
	w.mu.Lock()
	for name, ip := range w.names {
		address = strings.Replace(address, ip+":", name+":", 1)
	}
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

func (w *wire) answer(host string) testkit.Answer {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.lookups++
	ip := w.names[host]
	if ip == "" {
		return testkit.Answer{Fails: true, After: w.slow}
	}
	return testkit.Answer{IPs: []netip.Addr{netip.MustParseAddr(ip)}, After: w.slow}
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
		witnesses: []Witness{{Host: "beat.test", Port: "443", Primary: true, Answered: 0, Failed: 0}, {Host: "push.test", Port: "443", Primary: true, Answered: 0, Failed: 0}, {Host: "203.0.113.9", Port: "80", Primary: false, Answered: 0, Failed: 0}}}
	r := &rig{t: t, wire: w, db: db}
	r.build()
	r.learn(t.Context())
	return r
}

func (r *rig) tick(context.Context) {
	r.listen()
	r.Uplink.tick()
}

func (r *rig) learn(context.Context) {
	r.listen()
	r.follow()
}

func (r *rig) build() {
	r.t.Helper()
	u, err := New(r.t.Context(), Options{DB: r.db, Clock: r.wire, Timers: clock.RealTimers(), Dial: r.wire.dial, Lookup: testkit.Network(r.wire.answer, nil).Lookup,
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

func (r *rig) outage() storemetrics.Outage { return r.recorded(storemetrics.LineOutage) }
func (r *rig) noNames() bool               { return r.recorded(storemetrics.NamesOutage).Cut > 0 }

func (r *rig) recorded(key string) (o storemetrics.Outage) {
	r.t.Helper()
	if err := r.db.Metrics.Reader.Do(r.t.Context(), func(tx *sqlitex.Tx) (err error) {
		o, err = storemetrics.ReadOutage(r.t.Context(), tx, key)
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

func (r *rig) silent() (down, wait bool) {
	_, down, wait = r.Silent(netip.MustParseAddr("198.51.100.1"), r.Timers.Elapsed())
	return down, wait
}

func (r *rig) fails(host string, lookup bool) bool {
	excused, _ := r.Unreached(r.Timers.Elapsed(), host, lookup)
	return excused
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
		time.Sleep(time.Minute)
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
		if excused, _ := r.Unreached(began, "198.51.100.1", false); !excused {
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
		if excused, _ := r.Unreached(probe, "198.51.100.1", false); !excused {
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
		r.wire.witnesses = append(r.wire.witnesses, Witness{Host: "203.0.113.8", Port: "80", Primary: false, Answered: 0, Failed: 0})
		r.up("203.0.113.8:80")
		r.tick(t.Context())
		synctest.Wait()
		if r.outage().Cut != 0 {
			t.Fatal("still cut off")
		}
		later()
		r.wire.asked()
		r.up()
		if excused, _ := r.Unreached(probe, "198.51.100.1", false); !excused || len(r.wire.asked()) != 0 {
			t.Error("a probe from the outage is judged, or asked about")
		}
		r.cut(probe)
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
		if down, _ := r.silent(); !down || r.outage().Cut == 0 {
			t.Errorf("down %v, record %+v", down, r.outage())
		}
	})
}

func TestFR_CHECK_06_ARY110_TheFailingTargetIsNotItsOwnWitness(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.wire.witnesses = []Witness{{Host: "beat.test", Port: "443", Primary: true, Answered: 0, Failed: 0}}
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
		"only a check target":      {{Host: "203.0.113.9", Port: "80", Primary: false, Answered: 0, Failed: 0}},
		"a heartbeat on the LAN":   {{Host: "lan.test", Port: "443", Primary: true, Answered: 0, Failed: 0}, {Host: "203.0.113.9", Port: "80", Primary: false, Answered: 0, Failed: 0}},
		"a LAN address":            {{Host: "192.168.1.2", Port: "443", Primary: true, Answered: 0, Failed: 0}, {Host: "203.0.113.9", Port: "80", Primary: false, Answered: 0, Failed: 0}},
		"a tailnet address":        {{Host: "100.64.1.2", Port: "443", Primary: true, Answered: 0, Failed: 0}, {Host: "203.0.113.9", Port: "80", Primary: false, Answered: 0, Failed: 0}},
		"a name never looked up":   {{Host: "gone.test", Port: "443", Primary: true, Answered: 0, Failed: 0}, {Host: "203.0.113.9", Port: "80", Primary: false, Answered: 0, Failed: 0}},
		"a ping check and no port": {{Host: "203.0.113.1", Port: "", Primary: true, Answered: 0, Failed: 0}, {Host: "203.0.113.9", Port: "80", Primary: false, Answered: 0, Failed: 0}},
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

func TestFR_CHECK_12_ARY152_FailedLookupsSayNothingAboutTheLine(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		server := netip.MustParseAddr("198.51.100.1")
		names := maps.Clone(r.wire.names)
		r.up(beat, other)
		clear(r.wire.names)
		if !r.fails("site.test", true) || !r.noNames() || r.Online() {
			t.Fatalf("no name can be looked up, and the site is judged, history %q", r.history())
		}
		later()
		_, down, _ := r.Silent(server, r.Timers.Elapsed())
		if r.fails(server.String(), false) || down || r.outage().Times > 0 {
			t.Errorf("what needs no lookup is not judged while an address answers, history %q", r.history())
		}
		if r.build(); r.Online() {
			t.Error("a restart forgot it")
		}
		r.tick(t.Context())
		if !r.noNames() || !r.fails("site.test", true) {
			t.Errorf("an address or a restart ended it, history %q", r.history())
		}
		began := r.Timers.Elapsed()
		r.wire.mu.Lock()
		maps.Copy(r.wire.names, names)
		r.wire.mu.Unlock()
		later()
		r.tick(t.Context())
		if r.noNames() || !r.Online() {
			t.Errorf("names are looked up again, history %q", r.history())
		}
		if excused, _ := r.Unreached(began, "site.test", true); !excused {
			t.Error("a lookup that failed before the names came back is judged")
		}
		if r.fails("site.test", true) {
			t.Error("only the DNS of this site is down and it is not judged")
		}
	})
}

func TestFR_CHECK_12_ARY152_ALineCutWhileNamesFailIsSeen(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.up(beat, other)
		clear(r.wire.names)
		r.fails("site.test", true)
		r.up()
		later()
		if !r.fails("198.51.100.1", false) || r.outage().Cut == 0 {
			t.Errorf("the line is cut, history %q", r.history())
		}
		later()
		r.up(beat, other)
		r.tick(t.Context())
		if r.outage().Cut != 0 || !r.noNames() {
			t.Errorf("the line is back and names are not, history %q", r.history())
		}
	})
}

func TestFR_CHECK_12_ARY152_WhenTheHubSaysItCannotLookUpNames(t *testing.T) {
	two := []Witness{{Host: "beat.test", Port: "443", Primary: true}, {Host: "site.other", Port: "80"}}
	for name, c := range map[string]struct {
		story   func(r *rig)
		noNames bool
		cut     bool
	}{
		"a check finds it": {func(r *rig) { r.fails("site.other", true) }, true, false},
		"one of two domains still can": {func(r *rig) {
			r.wire.names["beat.test"] = "203.0.113.1"
			r.fails("site.other", true)
		}, false, false},
		"the heartbeat finds it": {func(r *rig) {
			r.wire.witnesses[0].Answered, r.wire.witnesses[0].Failed = time.Now().Unix(), time.Now().Unix()+1
			later()
			r.tick(r.t.Context())
		}, true, false},
		"the line went while the check ran": {func(r *rig) {
			r.wire.witnesses[0].Answered = time.Now().Unix()
			r.up()
			r.Unreached(r.Timers.Elapsed()-3*time.Second, "site.other", true)
		}, false, true},
		"it lasts for hours": {func(r *rig) {
			r.fails("site.other", true)
			r.wire.witnesses[0].Failed = time.Now().Unix()
			time.Sleep(2 * proofAge)
			r.tick(r.t.Context())
			if !r.fails("site.other", true) {
				r.t.Error("judged after a while")
			}
		}, true, false},
		"the line was out for long before": {func(r *rig) {
			r.wire.witnesses[0].Answered = time.Now().Unix()
			time.Sleep(time.Second)
			r.up()
			r.cut(r.Timers.Elapsed())
			r.wire.witnesses[0].Failed = time.Now().Unix()
			time.Sleep(2 * proofAge)
			r.up("203.0.113.1:443", beat)
			r.restore()
			if !r.fails("site.other", true) {
				r.t.Error("judged while no name can be looked up")
			}
		}, true, false},
		"a domain that fails for long is no witness": {func(r *rig) {
			r.wire.witnesses[0].Failed = time.Now().Unix()
			r.wire.names["site.other"] = "203.0.113.10"
			for range proofAge/tickEvery + 2 {
				r.tick(r.t.Context())
				time.Sleep(tickEvery)
			}
			clear(r.wire.names)
			if r.fails("site.other", true) {
				r.t.Error("the DNS of one domain is taken for that of the hub")
			}
		}, false, false},
		"a name at home does not end it": {func(r *rig) {
			r.wire.names["lan.test"] = "10.0.0.2"
			r.fails("site.other", true)
			r.only(append(r.wire.witnesses, Witness{Host: "lan.test", Port: "80", Primary: true})...)
			r.wire.witnesses[2].Failed = time.Now().Unix()
			r.tick(r.t.Context())
		}, true, false},
		"the heartbeat finds that nothing answers": {func(r *rig) {
			r.wire.witnesses[0].Answered, r.wire.witnesses[0].Failed = time.Now().Unix(), time.Now().Unix()+1
			r.up()
			later()
			r.listen()
		}, false, true},
		"the line is known to be out": {func(r *rig) {
			r.wire.witnesses[0].Failed = time.Now().Unix()
			r.cut(r.Timers.Elapsed())
			r.listen()
		}, false, true},
		"every machine outside is dead": {func(r *rig) {
			r.known.Dead[beat], r.known.Dead["site.other:80"] = 1, 1
			r.up()
			r.fails("new.test", true)
		}, true, false},
		"the line is back and the names have not been asked since": {func(r *rig) {
			r.wire.witnesses[0].Failed = time.Now().Unix()
			r.cut(r.Timers.Elapsed())
			r.listen()
			time.Sleep(time.Second)
			r.restore()
			if !r.fails("site.other", true) {
				r.t.Error("judged while no name can be looked up")
			}
		}, false, false},
		"nothing with a name is left": {func(r *rig) {
			r.fails("site.other", true)
			r.wire.witnesses = []Witness{{Host: "203.0.113.9", Port: "80"}}
			r.tick(r.t.Context())
		}, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			inBubble(t, func(t *testing.T, r *rig) {
				r.wire.names["site.other"] = "203.0.113.10"
				r.only(slices.Clone(two)...)
				r.up(beat, "203.0.113.1:443")
				time.Sleep(proofAge)
				clear(r.wire.names)
				c.story(r)
				if r.noNames() != c.noNames || (r.outage().Cut > 0) != c.cut {
					t.Errorf("history %q", r.history())
				}
			})
		})
	}
}

func TestFR_CHECK_12_ARY152_AChannelThatMissedOneMessageIsStillAWitness(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.wire.names["ntfy.mine.test"], r.wire.names["site.other"] = "203.0.113.7", "203.0.113.10"
		start := time.Now().Unix()
		r.only(Witness{Host: "ntfy.mine.test", Port: "443", Primary: true, Answered: start, Failed: start + 1}, Witness{Host: "site.other", Port: "80", Answered: start})
		r.up("203.0.113.7:443", "203.0.113.10:80", "ntfy.mine.test:443", "site.other:80")
		time.Sleep(2 * time.Second)
		r.wire.lookups = 0
		for range time.Hour / tickEvery {
			r.wire.witnesses[1].Answered = time.Now().Unix()
			r.tick(t.Context())
			time.Sleep(tickEvery)
		}
		if r.wire.lookups > 20 {
			t.Errorf("%d questions to the DNS in an hour", r.wire.lookups)
		}
		clear(r.wire.names)
		if !r.fails("site.other", true) || !r.noNames() {
			t.Errorf("no name can be looked up, and a site is judged, history %q", r.history())
		}
	})
}

func TestFR_NOTIF_04_ARY152_AMessageDoesNotWaitForALookupThatIsOnlySlow(t *testing.T) {
	for _, slow := range []time.Duration{4 * time.Second, 5 * time.Second, 8 * time.Second} {
		t.Run(slow.String(), func(t *testing.T) {
			inBubble(t, func(t *testing.T, r *rig) {
				r.wire.slow = slow
				time.Sleep(time.Minute)
				r.up(beat, push, other)
				r.wire.witnesses[1].Failed = time.Now().Unix() + 1
				time.Sleep(2 * time.Second)
				r.tick(t.Context())
				if held, _ := r.Reach("https://push.test/x"); held || r.noNames() {
					t.Errorf("held %v, history %q", held, r.history())
				}
			})
		})
	}
}

func TestFR_NOTIF_04_ARY152_AChannelAtHomeWaitsForItsNameToo(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		start := time.Now().Unix()
		r.only(Witness{Host: "beat.test", Port: "443", Primary: true, Answered: start}, Witness{Host: "push.test", Port: "443", Primary: true, Answered: start}, Witness{Host: "lan.test", Port: "80", Primary: true, Answered: start, Failed: start + 1})
		r.up(beat, push)
		time.Sleep(2 * time.Second)
		held := func() bool { held, _ := r.Reach("http://lan.test/x"); return held }
		delete(r.wire.names, "lan.test")
		r.tick(t.Context())
		if !held() || r.noNames() {
			t.Errorf("held %v, history %q", held(), r.history())
		}
		r.up()
		later()
		r.cut(r.Timers.Elapsed())
		r.tick(t.Context())
		if !held() {
			t.Error("tried without a name")
		}
		r.wire.names["lan.test"] = "10.0.0.2"
		for range 4 {
			r.tick(t.Context())
			later()
		}
		if held() || r.outage().Cut == 0 {
			t.Errorf("the name is back and the line is not: held %v, history %q", held(), r.history())
		}
	})
}

func TestFR_HUB_05_ARY152_ANameThatIsGoneKeepsNoOtherFromBeingLearned(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.only(Witness{Host: "beat.test", Port: "80"}, Witness{Host: "push.test", Port: "80"})
		delete(r.wire.names, "beat.test")
		r.wire.names["push.test"] = "203.0.113.20"
		time.Sleep(relearn)
		r.learn(t.Context())
		for host, want := range map[string]string{"beat.test": "203.0.113.1", "push.test": "203.0.113.20"} {
			if got := r.known.Addresses[host]; !slices.Equal(got, []netip.Addr{netip.MustParseAddr(want)}) {
				t.Errorf("%s at %v, want %s", host, got, want)
			}
		}
	})
}

func TestFR_CHECK_12_ARY152_TheNamesComeBackWhileACheckStillWaitsForThem(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.up(beat, other)
		names := maps.Clone(r.wire.names)
		clear(r.wire.names)
		r.fails("site.test", true)
		later()
		r.mute = false
		r.wire.slow = testkit.Never
		excused := make(chan bool)
		go func() { excused <- r.fails("site.test", true) }()
		time.Sleep(3 * time.Second)
		r.wire.mu.Lock()
		maps.Copy(r.wire.names, names)
		r.wire.mu.Unlock()
		r.Uplink.mu.Lock()
		r.mute = true
		r.Uplink.mu.Unlock()
		r.names(false)
		if !<-excused || r.noNames() || !r.Online() {
			t.Errorf("history %q", r.history())
		}
	})
}

func TestFR_HUB_05_ARY152_ANameAddedWhileTheDNSIsOutIsLearnedAfterwards(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		names := maps.Clone(r.wire.names)
		r.up(beat, other)
		clear(r.wire.names)
		r.fails("site.test", true)
		r.wire.mu.Lock()
		r.wire.witnesses = append(r.wire.witnesses, Witness{Host: "new.test", Port: "80"})
		r.wire.mu.Unlock()
		r.tick(t.Context())
		maps.Copy(r.wire.names, names)
		r.wire.names["new.test"] = "203.0.113.30"
		for range 2 {
			later()
			r.tick(t.Context())
		}
		if got := r.known.Addresses["new.test"]; len(got) != 1 {
			t.Errorf("new.test at %v", got)
		}
	})
}

func TestFR_HUB_05_ARY152_AnAddressThatIsSilentAloneIsNotTwoMachines(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.only(Witness{Host: "push.test", Port: "443", Primary: true})
		r.up()
		clear(r.wire.names)
		if r.fails("push.test", false) || r.outage().Times > 0 {
			t.Errorf("one machine is silent, history %q", r.history())
		}
	})
}

func TestFR_HUB_05_ARY152_ARecordLeftByAnOlderHubSaysNothingAboutTheWeeksBetween(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		names := maps.Clone(r.wire.names)
		r.up(beat, other)
		clear(r.wire.names)
		r.fails("site.test", true)
		time.Sleep(30 * 24 * time.Hour)
		r.build()
		maps.Copy(r.wire.names, names)
		time.Sleep(time.Minute)
		r.tick(t.Context())
		if got := r.history(); !strings.HasSuffix(got[len(got)-1], "again after 1m") || r.recorded(storemetrics.NamesOutage).Seconds > 60 {
			t.Errorf("history %q", got)
		}
	})
}

func TestFR_HUB_05_ARY152_TheOneThatAnsweredLastIsAskedFirst(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		now := time.Now().Unix()
		all := []Witness{{Host: "beat.test", Port: "443", Primary: true, Answered: now}}
		for i := range 2 * most {
			all = append(all, Witness{Host: fmt.Sprintf("203.0.113.%d", 50+i), Port: "80", Answered: now})
		}
		all = append(all, Witness{Host: "203.0.113.90", Port: "80", Answered: now + 1})
		r.only(all...)
		time.Sleep(2 * time.Second)
		r.up("203.0.113.90:80")
		r.wire.asked()
		if r.fails("198.51.100.1", false) || !slices.Equal(r.wire.asked(), []string{"203.0.113.90:80"}) {
			t.Errorf("one address answers, history %q", r.history())
		}
	})
}

func TestFR_HUB_05_ARY152_AHeldChannelIsStillAskedWhetherItLives(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		start := time.Now().Unix()
		r.only(Witness{Host: "push.test", Port: "443", Primary: true, Answered: start, Failed: start + 1}, Witness{Host: "beat.test", Port: "443", Primary: true, Answered: start}, Witness{Host: "203.0.113.9", Port: "80", Answered: start})
		delete(r.wire.names, "push.test")
		r.up("203.0.113.1:443", beat, "203.0.113.2:443", other)
		pass := func() {
			for range 12 {
				r.wire.witnesses[2].Answered = time.Now().Unix()
				time.Sleep(tickEvery)
				r.tick(t.Context())
			}
		}
		if pass(); r.known.Dead[push] != 0 {
			t.Fatal("it answers")
		}
		r.up("203.0.113.1:443", beat, other)
		pass()
		if held, _ := r.Reach("https://push.test/x"); !held || r.known.Dead[push] == 0 {
			t.Errorf("held %v, known to be dead %v", held, r.known.Dead)
		}
	})
}

func TestFR_ALERT_05_ARY152_ASilentDNSDoesNotHoldTheBeatUp(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.up(beat, "203.0.113.1:443", other)
		r.wire.witnesses[0].Answered = time.Now().Unix()
		r.wire.witnesses[0].Failed = time.Now().Unix() + 1
		r.wire.witnesses = append(r.wire.witnesses, Witness{Host: "198.51.100.1", Answered: time.Now().Unix()})
		clear(r.wire.names)
		r.wire.slow = testkit.Never
		time.Sleep(time.Minute)
		began := time.Now()
		go r.listen()
		r.Uplink.tick()
		if took := time.Since(began); took > time.Second {
			t.Errorf("the beat took %s", took)
		}
		if _, down, wait := r.Silent(netip.MustParseAddr("198.51.100.1"), 0); down || wait {
			t.Errorf("a silent server waits for the DNS: down %v, wait %v", down, wait)
		}
	})
}

func TestFR_HUB_05_ARY152_TheOnlyServerOutsideAndTheNames(t *testing.T) {
	for name, c := range map[string]struct {
		reported time.Duration
		answers  []string
		cut      bool
	}{
		"both are silent":                {time.Minute, nil, true},
		"it reported a moment ago":       {20 * time.Second, nil, true},
		"it does not report but answers": {time.Minute, []string{"203.0.113.7:80", "ntfy.mine.test:80"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			inBubble(t, func(t *testing.T, r *rig) {
				r.wire.names["ntfy.mine.test"], r.wire.names["site.other"] = "203.0.113.7", "203.0.113.7"
				start := time.Now().Unix()
				r.only(Witness{Host: "ntfy.mine.test", Port: "80", Primary: true, Answered: start}, Witness{Host: "site.other", Port: "80", Answered: start}, Witness{Host: "203.0.113.7", Answered: start})
				time.Sleep(time.Hour)
				r.wire.witnesses[2].Answered = time.Now().Add(-c.reported).Unix()
				r.up(c.answers...)
				clear(r.wire.names)
				if c.cut && !r.fails("203.0.113.7", false) {
					t.Error("a healthy server is judged by its address")
				}
				if !r.fails("site.other", true) || (r.outage().Cut > 0) != (c.cut && c.reported > overdue) || r.noNames() == c.cut {
					t.Errorf("history %q", r.history())
				}
				for range 12 {
					time.Sleep(tickEvery)
					r.tick(t.Context())
				}
				if c.cut && r.outage().Cut == 0 {
					t.Errorf("both are still silent, history %q", r.history())
				}
			})
		})
	}
}

func TestFR_CHECK_12_ARY152_ChecksOfNamesAskNothingOnceTheNamesAreKnownToBeOut(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.up(beat, "203.0.113.1:443", other)
		clear(r.wire.names)
		r.fails("site.test", true)
		later()
		r.wire.asked()
		for range 3 * most {
			if !r.fails("site.test", true) {
				t.Fatal("judged while no name can be looked up")
			}
			time.Sleep(100 * time.Millisecond)
		}
		if got := r.wire.asked(); len(got) > 0 {
			t.Errorf("%d connections", len(got))
		}
	})
}

func TestFR_HUB_05_ARY152_AHubThatStartsWhileTheLineIsOutAsksForTheNames(t *testing.T) {
	for _, slow := range []time.Duration{0, testkit.Never} {
		t.Run(slow.String(), func(t *testing.T) {
			inBubble(t, func(t *testing.T, r *rig) {
				r.wire.names["ntfy.mine.test"], r.wire.names["site.other"] = "203.0.113.7", "203.0.113.7"
				start := time.Now().Unix()
				r.only(Witness{Host: "ntfy.mine.test", Port: "80", Primary: true, Answered: start}, Witness{Host: "site.other", Port: "80", Answered: start})
				time.Sleep(time.Minute)
				r.up()
				clear(r.wire.names)
				r.wire.slow = slow
				r.fails("site.other", true)
				r.build()
				for range 12 {
					r.Uplink.tick()
					time.Sleep(tickEvery)
				}
				if got := r.history(); r.outage().Cut == 0 || len(got) != 1 {
					t.Errorf("nothing came back, history %q", got)
				}
			})
		})
	}
}

func TestFR_HUB_05_ARY152_ARoundThatAskedNoNameOutsideDoesNotEndTheOutage(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.wire.names["site.other"] = "203.0.113.10"
		r.only(Witness{Host: "beat.test", Port: "443", Primary: true}, Witness{Host: "site.other", Port: "80"}, Witness{Host: "lan.test", Port: "80", Primary: true})
		r.up("203.0.113.1:443")
		time.Sleep(time.Minute)
		r.wire.mu.Lock()
		r.wire.slow = testkit.Never
		clear(r.wire.names)
		r.wire.witnesses[2].Failed = time.Now().Unix()
		r.wire.mu.Unlock()
		go r.fails("site.other", true)
		time.Sleep(5 * time.Second)
		if r.listen(); !r.noNames() || r.Online() {
			t.Errorf("the DNS never answered, history %q", r.history())
		}
	})
}

func TestFR_HUB_05_ARY152_AFewNamesTellWhetherTheDNSIsBack(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		all := []Witness{{Host: "beat.test", Port: "443", Primary: true}}
		for i := range 100 {
			host := fmt.Sprintf("m%d.d%d.test", i, i%2)
			r.wire.names[host] = fmt.Sprintf("203.0.113.%d", 50+i)
			all = append(all, Witness{Host: host, Port: "80"})
		}
		r.only(all...)
		r.up("203.0.113.1:443")
		clear(r.wire.names)
		r.fails("m0.d0.test", true)
		r.wire.lookups = 0
		r.tick(t.Context())
		if r.wire.lookups > 40 || !r.noNames() {
			t.Errorf("%d questions in one round, history %q", r.wire.lookups, r.history())
		}
	})
}

func TestFR_CHECK_12_ARY152_NamesThatComeBackWhileAFailureIsWeighedExcuseIt(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.wire.names["site.other"] = "203.0.113.10"
		r.only(Witness{Host: "beat.test", Port: "443", Primary: true, Answered: time.Now().Unix()}, Witness{Host: "site.other", Port: "80", Answered: time.Now().Unix()})
		r.up(beat, "203.0.113.1:443", "site.other:80", "203.0.113.10:80")
		names := maps.Clone(r.wire.names)
		clear(r.wire.names)
		if !r.fails("site.other", true) || !r.noNames() {
			t.Fatal("no name can be looked up")
		}
		time.Sleep(time.Minute)
		began, read := r.Timers.Elapsed(), r.Options.Witnesses
		time.Sleep(time.Second)
		r.Options.Witnesses = func(ctx context.Context) ([]Witness, error) {
			r.Options.Witnesses = read
			r.wire.mu.Lock()
			r.wire.names = names
			r.wire.mu.Unlock()
			r.names(false)
			return read(ctx)
		}
		if excused, _ := r.Unreached(began, "site.other", true); !excused {
			t.Error("the lookup failed while no name could be looked up, and the site is judged")
		}
	})
}

func (r *rig) street(sites, domains int) {
	r.t.Helper()
	all := []Witness{{Host: "beat.test", Port: "443", Primary: true, Answered: time.Now().Unix()}}
	for i := range sites {
		host := fmt.Sprintf("m%d.d%d.test", i, i%domains)
		r.wire.names[host] = fmt.Sprintf("198.51.%d.1", i)
		all = append(all, Witness{Host: host, Port: "80", Answered: time.Now().Unix()})
	}
	r.wire.names["beat.test"] = "203.0.113.1"
	r.only(all...)
	for range sites/(atOnce-few) + 1 {
		later()
		r.listen()
	}
	r.up("203.0.113.1:443", beat)
	for host, ip := range r.wire.names {
		r.wire.delay[host+":80"], r.wire.delay[ip+":80"] = 10*time.Millisecond, 10*time.Millisecond
	}
	later()
	r.wire.asked()
	r.wire.lookups = 0
}

func TestFR_CHECK_12_ARY152_ChecksThatFailTogetherAskTogether(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.street(50, 5)
		for i := 0; i < 50; i += 5 {
			delete(r.wire.names, fmt.Sprintf("m%d.d0.test", i))
		}
		for i := range 300 {
			go func() {
				if r.fails(fmt.Sprintf("m%d.d0.test", i%10*5), true) {
					t.Error("the DNS of one domain is taken for that of the hub")
				}
			}()
			time.Sleep(200 * time.Millisecond)
		}
		time.Sleep(spacing)
		if got := r.wire.asked(); len(got) > 14 || r.wire.lookups > 14*4 {
			t.Errorf("%d connections and %d questions to the DNS in a minute", len(got), r.wire.lookups)
		}
	})
}

func TestFR_HUB_05_ARY152_ASilenceIsExplainedByAnAnswerAfterIt(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.up(beat, push)
		if r.answer(other, r.Timers.Elapsed()) != silent || r.answer(beat, r.Timers.Elapsed()) != reached {
			t.Fatal("one machine is dead and the line is there")
		}
		time.Sleep(time.Second)
		r.dials = slices.Repeat([]time.Duration{r.Timers.Elapsed()}, most)
		if r.fails("198.51.100.1", false) || r.outage().Times > 0 {
			t.Errorf("one dead machine and no connection left to ask the others, history %q", r.history())
		}
		later()
		r.wire.delay[beat] = 1500 * time.Millisecond
		go r.answer(beat, r.Timers.Elapsed())
		time.Sleep(time.Second)
		if r.answer(other, r.Timers.Elapsed()) != silent {
			t.Error("an answer to an older question explains nothing")
		}
	})
}

func TestFR_ALERT_05_ARY152_TheOnlyServerWaitsUntilTheHubKnowsAboutTheNames(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.wire.names["ntfy.mine.test"], r.wire.names["site.other"] = "203.0.113.7", "203.0.113.7"
		start := time.Now().Unix()
		r.only(Witness{Host: "ntfy.mine.test", Port: "80", Primary: true, Answered: start}, Witness{Host: "site.other", Port: "80", Answered: start}, Witness{Host: "203.0.113.7", Answered: start})
		time.Sleep(overdue + time.Second)
		r.up()
		clear(r.wire.names)
		r.wire.slow = testkit.Never
		r.Uplink.tick()
		if _, down, wait := r.Silent(netip.MustParseAddr("203.0.113.7"), 0); down || !wait {
			t.Errorf("the DNS has not failed yet: down %v, wait %v", down, wait)
		}
	})
}

func TestFR_CHECK_06_ARY152_AFailureOfAKnownAddressAsksNoDNS(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.street(4, 2)
		if r.fails("m0.d0.test", false) || r.wire.lookups > 0 {
			t.Errorf("%d questions for an address the hub knows", r.wire.lookups)
		}
	})
}

func TestFR_HUB_05_ARY152_ANameThatStaysAwayIsAskedLessAndLess(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.street(20, 20)
		delete(r.wire.names, "m0.d0.test")
		r.wire.witnesses[1].Failed = time.Now().Unix() + 1
		later()
		asked, last, longest := 0, time.Now(), time.Duration(0)
		for range 6 * 60 {
			was := r.wire.lookups
			r.wire.witnesses[0].Answered = time.Now().Unix()
			r.tick(t.Context())
			if r.wire.lookups > was {
				asked, last, longest = asked+r.wire.lookups-was, time.Now(), max(longest, time.Since(last))
			}
			time.Sleep(tickEvery)
		}
		if asked > 200 || longest > rarely+2*tickEvery {
			t.Errorf("%d questions in an hour, at most %s apart", asked, longest)
		}
		delete(r.wire.names, "m1.d1.test")
		r.wire.witnesses[2].Failed = time.Now().Unix()
		r.tick(t.Context())
		later()
		if r.tick(t.Context()); !r.looked["m1.d1.test"].lost || !r.looked["m0.d0.test"].lost {
			t.Fatalf("both are gone: %v", r.looked)
		}
		r.wire.names["m0.d0.test"], r.wire.names["m1.d1.test"] = "198.51.0.1", "198.51.1.1"
		for range 6 {
			later()
			r.tick(t.Context())
		}
		if r.looked["m1.d1.test"].lost || r.looked["m0.d0.test"].lost {
			t.Errorf("one name is back and the other waits for its turn: %v", r.looked)
		}
	})
}

func TestFR_HUB_05_ARY152_NoMoreThanSixteenNamesAreAskedAtOnce(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.street(200, 20)
		time.Sleep(relearn)
		for i := range 200 {
			r.wire.names[fmt.Sprintf("m%d.d%d.test", i, i%20)] = fmt.Sprintf("198.51.%d.2", i)
		}
		for range 20 {
			was := r.wire.lookups
			if r.listen(); r.wire.lookups-was > 2*atOnce {
				t.Fatalf("%d questions in one round", r.wire.lookups-was)
			}
			time.Sleep(tickEvery)
		}
		for host, ips := range r.known.Addresses {
			if host != "beat.test" && ips[0].As4()[3] != 2 {
				t.Errorf("%s is still at %v", host, ips)
			}
		}
	})
}

func TestFR_CHECK_12_ARY152_AKnownCutAnswersForANameThatCannotBeLookedUp(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.up()
		clear(r.wire.names)
		if !r.fails("198.51.100.1", false) || r.outage().Cut == 0 {
			t.Fatal("the line is out")
		}
		later()
		r.wire.asked()
		if r.wire.lookups = 0; !r.fails("beat.test", true) || len(r.wire.asked()) > 0 || r.wire.lookups > 0 {
			t.Error("judged, or asked about what the hub knows")
		}
	})
}

func TestFR_HUB_05_ARY152_ATargetWithoutAnAddressIsNoSecondMachine(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.only(Witness{Host: "push.test", Port: "443", Primary: true})
		r.up()
		r.wire.slow = 3 * time.Second
		r.wire.names["new.test"] = "203.0.113.2"
		if r.fails("new.test", false) || r.outage().Times > 0 {
			t.Errorf("one machine is silent, history %q", r.history())
		}
	})
}

func TestFR_HUB_05_ARY152_FewAddressesAreAskedWhetherTheyDied(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.street(40, 4)
		for range 20 {
			for i := range r.wire.witnesses {
				if r.wire.witnesses[i].Answered = time.Now().Unix(); i > 0 {
					r.wire.witnesses[i].Failed = time.Now().Unix() + 1
				}
			}
			time.Sleep(2 * time.Second)
			r.wire.witnesses[0].Answered = time.Now().Unix()
			if r.follow(); len(r.dials) > few {
				t.Fatalf("%d connections at once", len(r.dials))
			}
			later()
		}
		asked := map[string]bool{}
		for _, address := range r.wire.asked() {
			asked[address] = true
		}
		if len(asked) != 40 {
			t.Errorf("only %d of 40 addresses had a turn", len(asked))
		}
	})
}

func TestFR_HUB_05_ARY152_NamesAreAskedForAtOnceWhenTheLineIsBack(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		names, start := maps.Clone(r.wire.names), time.Now().Unix()
		r.only(Witness{Host: "push.test", Port: "443", Primary: true, Answered: start, Failed: start + 1}, Witness{Host: "203.0.113.9", Port: "80", Answered: start})
		r.up()
		clear(r.wire.names)
		r.cut(r.Timers.Elapsed())
		r.wire.witnesses[0].Failed = time.Now().Unix() + 1
		for range 120 {
			r.listen()
			time.Sleep(tickEvery)
		}
		if held, _ := r.Reach("https://push.test/x"); !held {
			t.Fatal("tried without a name")
		}
		maps.Copy(r.wire.names, names)
		r.restore()
		r.listen()
		if held, _ := r.Reach("https://push.test/x"); held {
			t.Error("the message waits for a turn of minutes")
		}
	})
}

func TestFR_HUB_05_ARY152_TheLastWordAboutTheNamesCounts(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.up(beat)
		r.street(40, 40)
		all, _ := r.witnesses()
		now := r.Timers.Elapsed()
		r.settled = &attempt{at: now - tickEvery, done: make(chan struct{}), ok: true}
		close(r.settled.done)
		r.naming = &attempt{at: now, done: make(chan struct{})}
		if gone, known := r.unnamed(all, 0, true); gone || !known {
			t.Errorf("a question on its way hides the last answer: gone %v, known %v", gone, known)
		}
		close(r.naming.done)
		r.namedAt = now + 1
		if gone, _ := r.unnamed(all, now, false); gone {
			t.Error("the names came back after that question, yet they are gone")
		}
		clear(r.wire.names)
		r.namedAt, r.wire.lookups = 0, 0
		time.Sleep(time.Second)
		if gone, _ := r.unnamed(all, r.Timers.Elapsed(), false); !gone || r.wire.lookups > 8*atOnce {
			t.Errorf("gone %v after %d questions", gone, r.wire.lookups)
		}
	})
}

func TestFR_HUB_05_ARY152_EveryDomainHasItsTurnToSayThatTheNamesAreBack(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.street(12, 12)
		clear(r.wire.names)
		r.fails("m0.d0.test", true)
		for range 8 {
			later()
			r.wire.lookups = 0
			if r.listen(); !r.noNames() || r.wire.lookups > 8*(few+1) {
				t.Fatalf("%d questions in one round, history %q", r.wire.lookups, r.history())
			}
		}
		r.wire.names["m11.d11.test"] = "198.51.11.1"
		for range 4 {
			later()
			r.listen()
		}
		if r.noNames() {
			t.Error("one domain is back and was not asked")
		}
	})
}

func TestFR_NOTIF_04_ARY152_AChannelIsHeldAmongManyNames(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.street(40, 20)
		clear(r.wire.names)
		if !r.fails("m1.d1.test", true) || !r.noNames() {
			t.Fatal("no name can be looked up")
		}
		later()
		r.looked["beat.test"] = look{asked: r.Timers.Elapsed()}
		r.wire.witnesses[0].Failed = time.Now().Unix()
		for range 2 {
			r.listen()
			later()
		}
		if held, _ := r.Reach("https://beat.test/x"); !held {
			t.Error("the message uses up its retries while the DNS is out")
		}
	})
}

func TestFR_NOTIF_04_ARY152_AnythingThatAnswersAgainIsAReasonToAskForTheNames(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.wire.names["beat.mine.test"], r.wire.names["ntfy.mine.test"] = "203.0.113.1", "203.0.113.2"
		start, names := time.Now().Unix(), maps.Clone(r.wire.names)
		r.only(Witness{Host: "beat.mine.test", Port: "443", Primary: true, Answered: start}, Witness{Host: "ntfy.mine.test", Port: "443", Primary: true, Answered: start})
		time.Sleep(time.Minute)
		clear(r.wire.names)
		r.wire.witnesses[0].Failed, r.wire.witnesses[1].Failed = time.Now().Unix(), time.Now().Unix()
		for range 120 {
			r.tick(t.Context())
			later()
		}
		maps.Copy(r.wire.names, names)
		r.wire.witnesses[0].Answered = time.Now().Unix()
		r.Uplink.tick()
		r.listen()
		if held, _ := r.Reach("https://ntfy.mine.test/x"); held {
			t.Error("the heartbeat answers again and the message still waits")
		}
	})
}

func TestFR_CHECK_12_ARY152_AnAnswerToAnOlderQuestionSaysNothingAboutTheNames(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.street(4, 4)
		all, _ := r.witnesses()
		r.wire.slow = 900 * time.Millisecond
		go r.unnamed(all, r.Timers.Elapsed(), false)
		time.Sleep(hedge / 2)
		r.wire.mu.Lock()
		clear(r.wire.names)
		r.wire.mu.Unlock()
		if gone, _ := r.unnamed(all, r.Timers.Elapsed(), false); !gone {
			t.Error("the names went while an older question was on its way")
		}
	})
}

func TestFR_HUB_05_ARY152_AWitnessThatMovedWhileTheLineWasOutIsFound(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		start := time.Now().Unix()
		r.only(Witness{Host: "push.test", Port: "443", Primary: true, Answered: start}, Witness{Host: "beat.test", Port: "443", Primary: true, Answered: start})
		time.Sleep(time.Minute)
		r.up()
		if !r.fails("198.51.100.1", false) || r.outage().Cut == 0 {
			t.Fatal("the line is out")
		}
		later()
		r.wire.names["push.test"], r.wire.names["beat.test"] = "203.0.113.20", "203.0.113.10"
		r.up(push, beat)
		for range rarely/tickEvery + 2 {
			r.tick(t.Context())
			later()
		}
		if r.outage().Cut != 0 {
			t.Errorf("both answer at a new address, known %v", r.known.Addresses)
		}
	})
}

func TestFR_HUB_05_ARY152_NamesWaitWhileTheLineIsOut(t *testing.T) {
	for _, lasts := range []time.Duration{time.Minute, 2 * relearn} {
		t.Run(lasts.String(), func(t *testing.T) {
			inBubble(t, func(t *testing.T, r *rig) {
				r.only(Witness{Host: "beat.test", Port: "443"}, Witness{Host: "203.0.113.9", Port: "80"})
				r.up()
				r.cut(r.Timers.Elapsed())
				names := maps.Clone(r.wire.names)
				time.Sleep(lasts)
				r.wire.lookups = 0
				r.listen()
				if r.wire.lookups > 0 {
					t.Errorf("%d questions to renew addresses while the line is out", r.wire.lookups)
				}
				clear(r.wire.names)
				r.wire.witnesses = append(r.wire.witnesses, Witness{Host: "new.test", Port: "80"})
				r.listen()
				maps.Copy(r.wire.names, names)
				r.wire.names["new.test"] = "203.0.113.30"
				r.restore()
				r.listen()
				if got := r.known.Addresses["new.test"]; len(got) != 1 {
					t.Errorf("new.test at %v", got)
				}
			})
		})
	}
}

func TestFR_NOTIF_04_ARY152_AChannelThatChangedIsTriedAgain(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		start := time.Now().Unix()
		r.only(Witness{Host: "push.test", Port: "443", Primary: true, Answered: start}, Witness{Host: "beat.test", Port: "443", Primary: true, Answered: start})
		time.Sleep(2 * time.Second)
		delete(r.wire.names, "push.test")
		r.wire.witnesses[0].Failed = time.Now().Unix()
		r.listen()
		if held, _ := r.Reach("https://push.test/x"); !held {
			t.Fatal("tried without a name")
		}
		r.wire.witnesses = r.wire.witnesses[1:]
		r.listen()
		if held, _ := r.Reach("https://push.test/x"); held {
			t.Error("a channel the hub no longer asks for waits for ever")
		}
	})
}

func TestFR_ALERT_05_ARY152_TheBeatNeverWaitsForTheDNS(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.wire.names["ntfy.mine.test"], r.wire.names["site.other"] = "203.0.113.7", "203.0.113.7"
		start := time.Now().Unix()
		r.only(Witness{Host: "ntfy.mine.test", Port: "80", Primary: true, Answered: start}, Witness{Host: "site.other", Port: "80", Answered: start}, Witness{Host: "203.0.113.7", Answered: start})
		time.Sleep(time.Minute)
		r.up()
		clear(r.wire.names)
		r.wire.slow = testkit.Never
		for range 30 {
			began := time.Now()
			if r.Uplink.tick(); time.Since(began) > budget+time.Second {
				t.Errorf("the beat took %s", time.Since(began))
			}
			time.Sleep(tickEvery)
		}
		if got := r.history(); len(got) != 1 || r.outage().Cut == 0 {
			t.Errorf("the only server and the names are silent, history %q", got)
		}
	})
}

func TestFR_NOTIF_04_ARY152_AChannelWaitsWhileItsNameCannotBeLookedUp(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.wire.names["ntfy.mine.test"] = "203.0.113.7"
		r.only(Witness{Host: "ntfy.mine.test", Port: "443", Primary: true, Answered: time.Now().Unix()})
		r.up("203.0.113.7:443")
		time.Sleep(time.Second)
		clear(r.wire.names)
		r.wire.witnesses[0].Failed = time.Now().Unix()
		r.tick(t.Context())
		if held, _ := r.Reach("https://ntfy.mine.test/x"); !held {
			t.Error("a message is tried while the name of its channel cannot be looked up")
		}
		r.wire.names["ntfy.mine.test"] = "203.0.113.7"
		later()
		woken := false
		r.Options.Returned = func() { woken = true }
		r.tick(t.Context())
		if !woken {
			t.Error("the queue of messages is not woken")
		}
		if held, again := r.Reach("https://ntfy.mine.test/x"); held || again != r.Timers.Elapsed() {
			t.Errorf("held %v, again at %v", held, again)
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
		if down, _ := r.silent(); !down {
			t.Errorf("host: down %v", down)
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
		server := Witness{Host: "198.51.100.1", Answered: time.Now().Unix()}
		r.only(Witness{Host: "beat.test", Port: "443", Primary: true}, server)
		r.up(beat)
		start := time.Now()
		if _, wait := r.silent(); !wait || time.Since(start) != 0 || len(r.wire.asked()) > 0 {
			t.Fatal("judged before anyone answered, or the engine asked by itself")
		}
		time.Sleep(overdue + time.Second)
		r.tick(t.Context())
		if down, wait := r.silent(); down || wait || len(r.wire.asked()) != 1 {
			t.Errorf("the heartbeat answered: down %v wait %v", down, wait)
		}
		time.Sleep(2*vouchFor + time.Second)
		if _, wait := r.silent(); !wait {
			t.Error("an answer of a minute ago still vouches")
		}
		time.Sleep(backoff)
		r.wire.witnesses = append(r.wire.witnesses, Witness{Host: "203.0.113.9", Port: "80", Answered: time.Now().Unix()})
		r.tick(t.Context())
		r.wire.asked()
		time.Sleep(vouchFor)
		r.tick(t.Context())
		if _, wait := r.silent(); wait || len(r.wire.asked()) > 0 {
			t.Error("a server that is gone for good is asked about again and again")
		}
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
			got, _, _ := r.Silent(netip.MustParseAddr("198.51.100.1"), since)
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
				if down, _ := r.silent(); !down {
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
		r.wire.witnesses = append(r.wire.witnesses, Witness{Host: "lan.test", Port: "80", Primary: false, Answered: 0, Failed: 0})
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
		r.wire.witnesses = []Witness{{Host: "push.test", Port: "443", Primary: true, Answered: 0, Failed: 0}}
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
			r.wire.witnesses = append(r.wire.witnesses[:1], Witness{Host: a, Answered: time.Now().Unix() - 60})
			r.tick(t.Context())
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
func (r *rig) dies(host string) {
	r.t.Helper()
	server := Witness{Host: "198.51.100.200", Port: "", Primary: false, Answered: 0, Failed: 0}
	r.wire.mu.Lock()
	r.wire.witnesses = append(r.wire.witnesses, server)
	r.wire.mu.Unlock()
	for range 6 {
		r.wire.mu.Lock()
		for i, w := range r.wire.witnesses {
			switch w.Host {
			case host:
				r.wire.witnesses[i].Failed = time.Now().Unix()
			case server.Host:
				r.wire.witnesses[i].Answered = time.Now().Unix() + 5
			}
		}
		r.wire.mu.Unlock()
		r.tick(r.t.Context())
		time.Sleep(tickEvery)
	}
	r.wire.mu.Lock()
	r.wire.witnesses = r.wire.witnesses[:len(r.wire.witnesses)-1]
	r.wire.mu.Unlock()
	later()
	r.wire.asked()
}

func (r *rig) only(witnesses ...Witness) {
	r.wire.mu.Lock()
	r.wire.witnesses = witnesses
	r.wire.mu.Unlock()
	r.learn(r.t.Context())
}

func TestFR_HUB_05_ARY110_AWitnessThatDiedWhileTheInternetWasThereIsNoEvidence(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.only(Witness{Host: "beat.test", Port: "443", Primary: true, Answered: 0, Failed: 0})
		r.dies("beat.test")
		if r.fails("198.51.100.1", false) || r.outage().Times > 0 {
			t.Fatal("a heartbeat that died on its own hides a dead server")
		}
		r.build()
		if r.fails("198.51.100.1", false) {
			t.Error("a restart forgot that the heartbeat is dead")
		}
		r.wire.witnesses = append(r.wire.witnesses, Witness{Host: "203.0.113.9", Port: "80", Primary: false, Answered: 0, Failed: 0})
		later()
		r.up(beat)
		r.wire.asked()
		if r.fails("198.51.100.1", false) || !slices.Contains(r.wire.asked(), beat) {
			t.Error("a dead witness is still asked, last, and its answer counts")
		}
		r.tick(t.Context())
		r.up()
		r.wire.witnesses = r.wire.witnesses[:1]
		later()
		if !r.fails("198.51.100.1", false) {
			t.Error("it answered again, so its silence counts again")
		}
	})
}

func TestFR_HUB_05_ARY110_OnlySilenceSinceTheLastAnswerAndTheLastOutageCountsAgainstAnAddress(t *testing.T) {
	const server = "198.51.100.200"
	for name, between := range map[string]func(t *testing.T, r *rig){
		"it answered since": func(t *testing.T, r *rig) {
			r.wire.witnesses[0].Answered = time.Now().Unix()
			r.tick(t.Context())
		},
		"an outage since": func(t *testing.T, r *rig) {
			if !r.fails("198.51.100.1", false) {
				t.Fatal("two machines are silent, yet the hub is online")
			}
			time.Sleep(time.Minute)
			r.wire.witnesses[1].Answered = time.Now().Unix()
			r.tick(t.Context())
			if r.outage().Cut != 0 {
				t.Fatal("the server reports, yet the hub is offline")
			}
			later()
			clear(r.Uplink.silent)
		},
	} {
		t.Run(name, func(t *testing.T) {
			inBubble(t, func(t *testing.T, r *rig) {
				r.only(Witness{Host: "beat.test", Port: "443", Primary: true}, Witness{Host: server, Answered: time.Now().Unix()})
				r.up()
				time.Sleep(time.Second)
				r.wire.witnesses[0].Failed = time.Now().Unix()
				r.tick(t.Context())
				time.Sleep(tickEvery)
				between(t, r)
				time.Sleep(time.Second)
				r.wire.witnesses[1].Answered = time.Now().Unix()
				time.Sleep(time.Second)
				if name == "it answered since" {
					r.wire.witnesses[0].Failed = time.Now().Unix()
				}
				r.learn(t.Context())
				if _, doubted := r.doubted[beat]; doubted {
					t.Error("one silence with no answer after it is held against the heartbeat")
				}
			})
		})
	}
}

func TestFR_HUB_05_ARY110_TheSecondSilenceNeedsAnAnswerAfterItToo(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.only(Witness{Host: "beat.test", Port: "443", Primary: true}, Witness{Host: "198.51.100.200", Answered: time.Now().Unix()})
		r.up()
		answer := func() {
			time.Sleep(time.Second)
			r.wire.witnesses[1].Answered = time.Now().Unix()
			time.Sleep(time.Second)
			r.learn(t.Context())
			time.Sleep(tickEvery)
			r.learn(t.Context())
		}
		time.Sleep(time.Second)
		r.wire.witnesses[0].Failed = time.Now().Unix()
		answer()
		if r.known.Dead[beat] != 0 {
			t.Error("dead, though nothing has answered since it was asked again: the line may be out")
		}
		if answer(); r.known.Dead[beat] == 0 {
			t.Error("silent twice, each time with an answer after it, and not dead")
		}
	})
}

func TestFR_HUB_05_ARY110_AWitnessThatFellSilentWithTheRestIsEvidence(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.only(Witness{Host: "beat.test", Port: "443", Primary: true}, Witness{Host: "203.0.113.9", Port: "80"})
		time.Sleep(time.Minute)
		r.wire.witnesses[0].Failed = time.Now().Unix()
		r.up()
		r.tick(t.Context())
		time.Sleep(30 * time.Minute)
		r.tick(t.Context())
		if !r.fails("198.51.100.1", false) {
			t.Fatal("nothing answered since, yet the heartbeat was taken for dead")
		}
		r.build()
		time.Sleep(30 * time.Hour)
		r.tick(t.Context())
		if r.outage().Cut == 0 {
			t.Error("a long outage lost its witness, also over a restart")
		}
	})
}

func TestFR_CHECK_06_ARY110_OneMachineThatFallsSilentIsNoOutage(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.only(Witness{Host: "beat.test", Port: "443", Primary: true, Answered: 0, Failed: 0}, Witness{Host: "203.0.113.9", Port: "80", Primary: false, Answered: 0, Failed: 0})
		r.dies("203.0.113.9")
		r.up()
		if r.fails("203.0.113.9", false) || r.outage().Times > 0 {
			t.Error("the site was dead before, so only the heartbeat fell silent, and the hub calls itself offline")
		}
		if !r.fails("198.51.100.1", false) {
			t.Error("the heartbeat and another machine fell silent together")
		}
	})
}

func TestFR_CHECK_06_ARY110_AFailureWithAnAnsweringWitnessIsWorthOneMoreTry(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.up(beat, push)
		if excused, doubtful := r.Unreached(r.Timers.Elapsed(), "203.0.113.9", false); excused || !doubtful {
			t.Errorf("excused %v, doubtful %v", excused, doubtful)
		}
		r.dies("203.0.113.9")
		if excused, doubtful := r.Unreached(r.Timers.Elapsed(), "203.0.113.9", false); excused || doubtful {
			t.Errorf("a site known to be dead: excused %v, doubtful %v", excused, doubtful)
		}
	})
}

func TestFR_ALERT_05_ARY110_ALateServerMakesTheHubLookBeforeARuleIsDue(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.only(Witness{Host: "beat.test", Port: "443", Primary: true, Answered: 0, Failed: 0}, Witness{Host: "198.51.100.1", Port: "", Primary: false, Answered: time.Now().Unix(), Failed: 0})
		r.up()
		time.Sleep(overdue)
		r.tick(t.Context())
		if r.outage().Cut != 0 {
			t.Error("not late yet")
		}
		time.Sleep(tickEvery)
		r.tick(t.Context())
		if r.outage().Cut == 0 {
			t.Error("the server is late and the heartbeat is silent, yet the hub did not look")
		}
	})
}

func TestFR_CHECK_12_ARY110_R4_NamesOfOneDomainDoNotVouchForEachOther(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.wire.names["ntfy.mine.test"] = "203.0.113.2"
		r.wire.witnesses = []Witness{{Host: "ntfy.mine.test", Port: "443", Primary: true, Answered: 0, Failed: 0}, {Host: "203.0.113.9", Port: "80", Primary: false, Answered: 0, Failed: 0}}
		r.learn(t.Context())
		r.up(other)
		if r.fails("app.mine.test", true) {
			t.Error("the DNS of one domain is down and the hub calls itself offline")
		}
		r.wire.names["app.theirs.test"] = "203.0.113.3"
		r.only(append(r.wire.witnesses, Witness{Host: "app.theirs.test", Port: "80"})...)
		if r.fails("app.theirs.test", true) {
			t.Error("the names of another domain are looked up, so the DNS of this one is down")
		}
		clear(r.wire.names)
		if !r.fails("app.theirs.test", true) {
			t.Error("another domain is judged by it")
		}
	})
}

func TestFR_HUB_05_ARY110_R5_StoppingTheHubIsNoOutage(t *testing.T) {
	for name, ask := range map[string]func(r *rig){
		"a check": func(r *rig) { r.fails("198.51.100.1", false) },
		"a host": func(r *rig) {
			r.wire.witnesses = append(r.wire.witnesses, Witness{Host: "198.51.100.1", Answered: time.Now().Unix() - 60})
			r.watch()
		},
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
		r.wire.witnesses = append(r.wire.witnesses, Witness{Host: "gone.test", Port: "80", Primary: false, Answered: 0, Failed: 0})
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
			r.wire.witnesses = append(r.wire.witnesses, Witness{Host: fmt.Sprintf("203.0.113.%d", 100+i), Port: "80", Primary: false, Answered: 0, Failed: 0})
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

func TestFR_HUB_05_ARY110_EveryWitnessIsAskedBeforeTheHubCallsItselfOffline(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.wire.witnesses = r.wire.witnesses[:1]
		for i := range most - 1 {
			r.wire.witnesses = append(r.wire.witnesses, Witness{Host: fmt.Sprintf("203.0.113.%d", 100+i), Port: "80", Primary: false, Answered: 0, Failed: 0})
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
		if excused, _ := r.Unreached(probe, "198.51.100.1", false); excused || len(r.wire.asked()) > 0 || r.outage().Times > 0 {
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
			r.wire.witnesses = append(r.wire.witnesses, Witness{Host: "198.51.100.1", Port: strconv.Itoa(8000 + port), Primary: false, Answered: 0, Failed: 0})
		}
		r.wire.witnesses = append(r.wire.witnesses, Witness{Host: "203.0.113.9", Port: "80", Primary: false, Answered: 0, Failed: 0})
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
			r.wire.witnesses = append(r.wire.witnesses, Witness{Host: "203.0.113.50", Port: strconv.Itoa(8000 + port), Primary: false, Answered: 0, Failed: 0})
		}
		r.wire.witnesses = append(r.wire.witnesses, Witness{Host: "203.0.113.9", Port: "80", Primary: false, Answered: 0, Failed: 0})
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
			go r.fails("198.51.100.1", false)
			time.Sleep(100 * time.Millisecond)
		}
		time.Sleep(spacing)
		if got := r.wire.asked(); len(got) != 2 {
			t.Errorf("%d connections for the failures of 3 s", len(got))
		}
		r.dials = slices.Repeat([]time.Duration{r.Timers.Elapsed()}, most)
		if r.fails("198.51.100.1", false); r.outage().Times > 0 || len(r.wire.asked()) > 0 {
			t.Error("a question the limit did not allow was taken as silence")
		}
		clear(r.tried)
		clear(r.answered)
		r.wire.witnesses = append(r.wire.witnesses, Witness{Host: "198.51.100.1", Answered: time.Now().Unix() - 60})
		r.watch()
		if down, wait := r.silent(); down || !wait {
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
			r.wire.witnesses = append(r.wire.witnesses, Witness{Host: fmt.Sprintf("203.0.113.%d", 20+i), Port: "80", Primary: false, Answered: 0, Failed: 0})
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
		"a check":                     {Witness{Host: "203.0.113.9", Port: "80", Primary: false, Answered: 0, Failed: 0}, 40 * time.Second, 40 * time.Second},
		"a server that reported":      {Witness{Host: "198.51.100.7", Port: "", Primary: false, Answered: 0, Failed: 0}, 12 * time.Second, 12 * time.Second},
		"a server on the LAN":         {Witness{Host: "10.0.0.7", Port: "", Primary: false, Answered: 0, Failed: 0}, 12 * time.Second, 0},
		"a tailnet server":            {Witness{Host: "100.64.0.7", Port: "", Primary: false, Answered: 0, Failed: 0}, 12 * time.Second, 0},
		"a proof far too old to mean": {Witness{Host: "198.51.100.7", Port: "", Primary: false, Answered: 0, Failed: 0}, proofAge + time.Second, 0},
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
		r.wire.witnesses = append(r.wire.witnesses, Witness{Host: "198.51.100.7", Port: "", Primary: false, Answered: time.Now().Unix(), Failed: 0})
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
				_, down, wait := r.Silent(netip.MustParseAddr(c.address), r.Timers.Elapsed())
				if got := !down && !wait; got != c.judged {
					t.Errorf("judged %v, down %v wait %v", got, down, wait)
				}
			})
		})
	}
}

func TestFR_HUB_05_ARY110_AnOutageLastsWhileTwoMachinesOutsideAreSilent(t *testing.T) {
	const tail, public = "100.64.0.7", "198.51.100.7"
	now, never := time.Duration(0), 24*time.Hour
	for name, c := range map[string]struct {
		other        Witness
		before, back time.Duration
		site, online bool
	}{
		"nothing else is known":                          {Witness{}, now, never, false, true},
		"a site":                                         {Witness{}, now, never, true, false},
		"another port of the same machine":               {Witness{Host: "203.0.113.1", Port: "22"}, now, never, false, true},
		"a Tailscale server":                             {Witness{Host: tail}, now, never, false, false},
		"a Tailscale server that reports again":          {Witness{Host: tail}, now, 3 * time.Minute, false, true},
		"one that reports again, and a silent site":      {Witness{Host: tail}, now, 3 * time.Minute, true, false},
		"one that never stopped, and a silent site":      {Witness{Host: tail}, now, now, true, false},
		"a server that was silent long before":           {Witness{Host: tail}, 10 * time.Minute, never, false, true},
		"a public server that reports, and a site":       {Witness{Host: public}, now, 3 * time.Minute, true, true},
		"a server at home":                               {Witness{Host: "10.0.0.7"}, now, never, false, true},
		"a server at home with a public IPv6":            {Witness{Host: "2a01:4f8:9:9::9"}, now, never, false, true},
		"a ping":                                         {Witness{Host: public, Ping: true}, now, never, false, false},
		"a ping that is answered again":                  {Witness{Host: public, Ping: true}, now, 3 * time.Minute, false, true},
		"a ping of a Tailscale server, and a dead site":  {Witness{Host: tail, Ping: true}, now, 3 * time.Minute, true, false},
		"a ping that failed before the line was dropped": {Witness{Host: public, Ping: true, Failed: 1 << 40}, now, never, false, true},
	} {
		for _, restarts := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, the hub restarts %v", name, restarts), func(t *testing.T) {
				inBubble(t, func(t *testing.T, r *rig) {
					r.Home = func(a netip.Addr) bool { return a.Is6() }
					all := []Witness{{Host: "beat.test", Port: "443", Primary: true}}
					if c.other.Host != "" {
						c.other.Answered = time.Now().Add(-c.before).Unix()
						c.other.Failed = min(c.other.Failed, c.other.Answered+1)
						all = append(all, c.other)
					}
					if c.site {
						all = append(all, Witness{Host: "203.0.113.9", Port: "80"})
					}
					r.only(all...)
					r.up()
					time.Sleep(time.Second)
					r.fails("198.51.100.1", false)
					for at := now; at <= 4*time.Minute; at += tickEvery {
						if at >= c.back {
							r.wire.witnesses[1].Answered = time.Now().Unix()
						}
						if restarts && at == 2*time.Minute {
							r.build()
							r.Home = func(a netip.Addr) bool { return a.Is6() }
						}
						r.tick(t.Context())
						time.Sleep(tickEvery)
					}
					if online := r.outage().Cut == 0; online != c.online {
						t.Errorf("online %v", online)
					}
				})
			})
		}
	}
}

func TestFR_HUB_05_ARY110_AWitnessFoundDeadAfterAnOutageStaysDeadOverARestart(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.only(Witness{Host: "beat.test", Port: "443", Primary: true}, Witness{Host: "100.64.0.7", Answered: time.Now().Unix()})
		r.up()
		time.Sleep(time.Second)
		r.fails("198.51.100.1", false)
		for range 6 {
			time.Sleep(tickEvery)
			r.wire.witnesses[1].Answered = time.Now().Unix()
			r.tick(t.Context())
		}
		r.build()
		if r.outage().Cut != 0 || r.known.Dead[beat] == 0 {
			t.Errorf("outage %+v, dead %v", r.outage(), r.known.Dead)
		}
	})
}

func TestFR_CHECK_12_ARY110_NamesOfTwoDomainsOnOneMachineKeepTheHubOfflineWhileLookupsFail(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.wire.names["site.other"] = "203.0.113.1"
		r.only(Witness{Host: "beat.test", Port: "443", Primary: true}, Witness{Host: "site.other", Port: "443"})
		r.up()
		clear(r.wire.names)
		r.fails("site.other", true)
		for range 12 {
			r.tick(t.Context())
			time.Sleep(tickEvery)
		}
		if r.outage().Cut == 0 || r.noNames() {
			t.Errorf("the names and the only machine are silent, history %q", r.history())
		}
	})
}

func TestFR_CHECK_12_ARY110_WhenOneDomainIsAllTheHubKnowsItsAddressesAreAskedInstead(t *testing.T) {
	const push, site = "203.0.113.7", "203.0.113.8"
	for name, c := range map[string]struct {
		site    string
		answers []string
		excused bool
	}{
		"the line is out":                        {site, nil, true},
		"only the names of the domain are gone":  {site, []string{push + ":443"}, false},
		"the machine that holds both is dead":    {push, nil, false},
		"its machine is dead and another is not": {push, []string{other}, false},
	} {
		t.Run(name, func(t *testing.T) {
			inBubble(t, func(t *testing.T, r *rig) {
				r.wire.names["push.mine.test"], r.wire.names["site.mine.test"] = push, c.site
				r.only(Witness{Host: "push.mine.test", Port: "443", Primary: true}, Witness{Host: "site.mine.test", Port: "80"})
				if slices.Contains(c.answers, other) {
					r.only(append(r.wire.witnesses, Witness{Host: "203.0.113.9", Port: "80"})...)
				}
				r.up(c.answers...)
				clear(r.wire.names)
				if excused := r.fails("site.mine.test", true); excused != c.excused {
					t.Errorf("excused %v", excused)
				}
			})
		})
	}
}

func TestFR_CHECK_12_ARY123_AnOutageFoundByAddressesEndsWhenAnAddressAnswers(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.wire.names["push.mine.test"], r.wire.names["site.mine.test"] = "203.0.113.7", "203.0.113.8"
		r.only(Witness{Host: "push.mine.test", Port: "443", Primary: true}, Witness{Host: "site.mine.test", Port: "80"})
		r.up()
		clear(r.wire.names)
		if !r.fails("site.mine.test", true) {
			t.Fatal("not offline")
		}
		later()
		r.up("203.0.113.7:443", "203.0.113.8:80")
		r.tick(t.Context())
		if r.outage().Cut != 0 {
			t.Errorf("the addresses answer, history %q", r.history())
		}
	})
}

func TestFR_HUB_05_ARY123_ANameNeverResolvedDoesNotMakeOneSilentMachineAnOutage(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.wire.names["push.mine.test"] = "203.0.113.7"
		r.only(Witness{Host: "push.mine.test", Port: "443", Primary: true})
		r.up()
		clear(r.wire.names)
		if r.fails("new.mine.test", true) || r.outage().Times != 0 {
			t.Errorf("one silent machine, history %q", r.history())
		}
	})
}

func TestFR_CHECK_12_ARY123_TheLookupOfADeadOrNewNameDoesNotKeepTheHubOffline(t *testing.T) {
	for name, known := range map[string]bool{"its site is dead": true, "it never answered": false} {
		t.Run(name, func(t *testing.T) {
			inBubble(t, func(t *testing.T, r *rig) {
				r.wire.names["push.mine.test"], r.wire.names["site.mine.test"] = "203.0.113.7", "203.0.113.8"
				mine := []Witness{{Host: "push.mine.test", Port: "443", Primary: true}, {Host: "site.mine.test", Port: "80"}}
				if r.only(mine...); known {
					r.wire.names["old.theirs.test"] = "203.0.113.10"
					r.only(append(mine, Witness{Host: "old.theirs.test", Port: "80"})...)
					r.dies("old.theirs.test")
					delete(r.wire.names, "old.theirs.test")
					r.wire.witnesses[2].Failed = time.Now().Unix()
					for range proofAge/tickEvery + 2 {
						r.tick(t.Context())
						time.Sleep(tickEvery)
					}
				}
				r.up("203.0.113.7:443", "203.0.113.8:80")
				clear(r.wire.names)
				if r.fails("old.theirs.test", true) || r.fails("site.mine.test", true) || r.outage().Times > 0 {
					t.Errorf("the line is there and only the DNS of one domain is not, history %q", r.history())
				}
				r.up()
				later()
				if !r.fails("site.mine.test", true) {
					t.Error("the line is out and a healthy site is judged")
				}
			})
		})
	}
}

func TestFR_CHECK_12_ARY110_TwoMachinesOfOneDomainKeepTheHubOfflineWhileLookupsFail(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.wire.names["push.beat.test"] = "203.0.113.7"
		r.only(Witness{Host: "beat.test", Port: "443", Primary: true}, Witness{Host: "push.beat.test", Port: "443", Primary: true})
		r.up()
		clear(r.wire.names)
		if !r.fails("site.other", true) {
			t.Fatal("not offline")
		}
		for range 12 {
			r.tick(t.Context())
			time.Sleep(tickEvery)
		}
		if r.outage().Cut == 0 {
			t.Errorf("lookups still fail, history %q", r.history())
		}
	})
}

func TestFR_HUB_05_ARY110_ABriefReturnMarksNoHealthyWitnessDead(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.only(Witness{Host: "beat.test", Port: "443", Primary: true}, Witness{Host: "198.51.100.7", Answered: time.Now().Unix()})
		r.up()
		time.Sleep(time.Second)
		r.fails("198.51.100.1", false)
		time.Sleep(time.Minute)
		r.wire.witnesses[1].Answered = time.Now().Unix()
		r.tick(t.Context())
		if r.outage().Cut != 0 || r.known.Dead[beat] != 0 {
			t.Errorf("outage %+v, dead %v", r.outage(), r.known.Dead)
		}
	})
}

func TestFR_CHECK_06_ARY110_NamesOnOneAddressTakeOneConnection(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		all := []Witness{{Host: "beat.test", Port: "443", Primary: true}}
		for i := range 9 {
			name := fmt.Sprintf("app%d.test", i)
			r.wire.names[name] = "198.51.100.1"
			all = append(all, Witness{Host: name, Port: "443"})
		}
		r.only(append(all, Witness{Host: "203.0.113.9", Port: "80"})...)
		r.learn(t.Context())
		r.up(other)
		r.wire.asked()
		if r.fails("198.51.100.1", false) {
			t.Error("a healthy address was not asked")
		}
		if got := r.wire.asked(); len(got) != 3 {
			t.Errorf("dialled %q", got)
		}
	})
}

func TestFR_HUB_05_ARY110_AServerAtHomeWithAPublicIPv6AddressProvesNothing(t *testing.T) {
	for _, atHome := range []bool{true, false} {
		inBubble(t, func(t *testing.T, r *rig) {
			r.Home = func(netip.Addr) bool { return atHome }
			r.only(Witness{Host: "beat.test", Port: "443", Primary: true}, Witness{Host: "2a01:4f8:9:9::9", Answered: time.Now().Unix() + 1})
			r.up()
			if excused := r.fails("198.51.100.1", false); excused != atHome {
				t.Errorf("at home %v, excused %v", atHome, excused)
			}
		})
	}
}

func TestFR_ALERT_05_ARY110_ANameWithTwoAddressesTellsWhichServerItIs(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.only(Witness{Host: "203.0.113.2", Port: "443", Primary: true}, Witness{Host: "app.test", Port: "80"})
		r.known.Addresses["app.test"] = []netip.Addr{netip.MustParseAddr("203.0.113.2"), netip.MustParseAddr("2a01:4f8:1:2::1")}
		r.up()
		if r.fails("2a01:4f8:1:2::1", false) || r.outage().Times > 0 {
			t.Error("a dead server is excused by its own other address")
		}
	})
}

func TestFR_CHECK_06_ARY110_OneSilentWitnessIsEnoughWhenTheLimitKeepsTheOthersUnasked(t *testing.T) {
	inBubble(t, func(t *testing.T, r *rig) {
		r.up()
		r.dials = slices.Repeat([]time.Duration{r.Timers.Elapsed()}, most-1)
		if !r.fails("198.51.100.1", false) {
			t.Error("the target and the heartbeat fell silent, yet the target is blamed")
		}
	})
}

func TestFR_ALERT_06_ARY110_TheHubMayBeAtFaultOnlyWhenNothingOutsideAnswers(t *testing.T) {
	now := time.Now().Unix()
	bad := func(host string) Witness { return Witness{Host: host, Port: "80", Answered: now - 100, Failed: now} }
	for name, c := range map[string]struct {
		more []Witness
		want int
	}{
		"three checks fail":     {nil, 3},
		"another check passes":  {[]Witness{{Host: "203.0.113.4", Port: "80", Answered: now}}, 0},
		"a ping is answered":    {[]Witness{{Host: "203.0.113.4", Ping: true, Answered: now}}, 0},
		"the heartbeat answers": {[]Witness{{Host: "beat.test", Port: "443", Primary: true, Answered: now}}, 0},
		"the NAS answers":       {[]Witness{{Host: "10.0.0.2", Port: "80", Answered: now}}, 3},
		"the NAS fails too":     {[]Witness{bad("10.0.0.2")}, 3},
		"a server had reported": {[]Witness{{Host: "203.0.113.5", Answered: now}}, 3},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.wire.witnesses = append([]Witness{bad("203.0.113.1"), bad("203.0.113.2"), bad("203.0.113.3")}, c.more...)
			if got := r.Blind(); got != c.want {
				t.Errorf("%d checks without anything outside, want %d", got, c.want)
			}
		})
	}
}

func TestFR_HUB_05_ARY110_AHomeChannelThatFailedIsNeverDialledAndAPublicWitnessStillIs(t *testing.T) {
	const home = "192.168.1.30:9100"
	inBubble(t, func(t *testing.T, r *rig) {
		r.wire.witnesses = append(r.wire.witnesses, Witness{Host: "192.168.1.30", Port: "9100", Primary: true, Failed: time.Now().Unix()})
		r.wire.witnesses[1].Failed = time.Now().Unix()
		r.up(home, beat, push, other)
		r.wire.asked()
		dialled := map[string]int{}
		for range 36 {
			time.Sleep(tickEvery)
			r.wire.witnesses[0].Answered = time.Now().Unix()
			r.tick(t.Context())
			synctest.Wait()
			for _, a := range r.wire.asked() {
				dialled[a]++
			}
		}
		if dialled[home] != 0 || dialled[push] == 0 {
			t.Errorf("connections without data in 6 min: %v", dialled)
		}
	})
}
