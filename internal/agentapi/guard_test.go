package agentapi_test

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/proto"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func TestAC_SEC_11_StalledBodiesDoNotHoldTheDecodeSlots(t *testing.T) {
	h := newHub(t)
	var stalled []func() int
	for _, name := range []string{"a", "b", "c", "d", "e"} {
		slow := h.enroll(name)
		body := encode(slow.body(0))
		done := slow.stall(body, 5)
		defer done()
		stalled = append(stalled, done)
	}
	a := h.enroll("app")
	time.Sleep(time.Second)
	counts(h, a.push(0, sample(h.clock.Now())), 1, 0, 0)
	for _, done := range stalled {
		if status := done(); status != 200 {
			t.Fatalf("a stalled push: %d", status)
		}
	}
}

func TestAC_SEC_11_NoMoreThanTwoBodiesAreDecodedAtOnce(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	release := h.agents.HoldDecodeSlots(2)
	answer := make(chan reply, 1)
	go func() { answer <- a.send(encode(a.body(0))) }()
	select {
	case res := <-answer:
		t.Errorf("decoded while two others were decoding: %d %s", res.status, res.raw)
		release()
	case <-time.After(time.Second):
		release()
		counts(h, <-answer, 0, 0, 0)
	}
}

func TestH2_06_AClientThatGivesUpDoesNotUndoItsQueuedWrite(t *testing.T) {
	h := newHub(t)
	gone, other := h.enroll("gone"), h.enroll("other")
	seen := make(chan context.Context, 8)
	h.observe = func(ctx context.Context) { seen <- ctx }
	release := hold(h.db.Metrics.Writer.Do)
	defer release()
	client, giveUp := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(client, "POST", h.server.URL+"/agent/v1/push", bytes.NewReader(encode(gone.body(0, sample(h.clock.Now())))))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+gone.secret)
	left := make(chan struct{})
	go func() {
		defer close(left)
		if res, err := h.server.Client().Do(req); err == nil {
			res.Body.Close()
		}
	}()
	server := <-seen
	neighbour := make(chan reply, 1)
	go func() { neighbour <- other.send(encode(other.body(0, sample(h.clock.Now())))) }()
	time.Sleep(time.Second)
	giveUp()
	<-left
	<-server.Done()
	release()
	counts(h, <-neighbour, 1, 0, 0)
	<-h.service.Touch(context.Background(), "nobody", h.clock.Now())
	h.want([]string{gone.sampleCount()}, "1")
}

func TestFR_METRIC_02_ADuplicateSampleWritesNoDiskPoint(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	h.clock.Advance(time.Hour)
	batch := a.batch(seconds(-360), 1)
	counts(h, a.accept(seconds(-360), batch...), 1, 0, 0)
	points := h.metrics("SELECT mount, ts FROM host_disks_1m ORDER BY mount, ts")
	counts(h, a.accept(seconds(-500), batch...), 0, 1, 0)
	h.want(h.metrics("SELECT mount, ts FROM host_disks_1m ORDER BY mount, ts"), points...)
}

func TestFR_AGENT_02_AFailedSecondWriteStillAnswers201(t *testing.T) {
	h := newHub(t)
	h.exec(h.db.Metrics, "CREATE TRIGGER no_events BEFORE INSERT ON hub_events BEGIN SELECT RAISE(ABORT, 'no'); END")
	h.enroll("app")
	h.want(h.config("SELECT name FROM hosts"), "app")
	if !h.logged("enrolled host has no presence row or event yet") {
		t.Fatal("the failure was not logged")
	}
}

func TestAC_AGENT_20_ARevokedSecretNeverReachesTheDatabaseAgain(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	h.remove(a.id)
	for _, do := range []func(context.Context, func(*sqlitex.Tx) error) error{
		h.db.Hostwatch.Reader.Do, h.db.Hostwatch.Reader.Do, h.db.Metrics.Writer.Do,
	} {
		defer hold(do)()
	}
	refused(h, a.push(0), 401, "invalid_credentials")
}

type pokes []string

func (p *pokes) Poke(hostID string, _ *proto.Sample) { *p = append(*p, hostID) }

func (*pokes) Checked(string) {}

func TestFR_METRIC_05_EveryAuthenticatedPushPokesTheAlertEngine(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	var got pokes
	h.service.Alerts = &got
	a.accept(0)
	refused(h, a.push(0, sample(h.clock.Now().Add(time.Hour))), 400, "invalid_timestamp")
	body := a.body(0)
	body["interval_seconds"] = 0
	refused(h, a.send(encode(body)), 422, "validation_failed")
	if !slices.Equal(got, []string{a.id, a.id, a.id}) {
		t.Fatalf("poked %q", got)
	}
}

type atPoke struct {
	h    *hub
	seen []string
}

func (*atPoke) Checked(string) {}

func (a *atPoke) Poke(hostID string, _ *proto.Sample) {
	a.seen = append(a.seen, a.h.metrics("SELECT count(*) FROM host_samples WHERE host_id = ?", hostID)...)
}

func TestFR_ALERT_04_L2_ThePokeComesAfterTheSampleIsStored(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	got := &atPoke{h: h}
	h.service.Alerts = got
	a.accept(0, sample(h.clock.Now()))
	if !slices.Equal(got.seen, []string{"1"}) {
		t.Fatalf("samples stored when the engine was told: %q", got.seen)
	}
}

type carried struct{ samples []*proto.Sample }

func (*carried) Checked(string) {}

func (c *carried) Poke(_ string, newest *proto.Sample) { c.samples = append(c.samples, newest) }

func TestFR_ALERT_04_L2_A_ThePokeCarriesTheNewestSampleOfThePushInHubTime(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	h.clock.Advance(time.Hour)
	var got carried
	h.service.Alerts = &got
	skew := 10 * time.Minute
	batch := a.batch(skew, 3)
	batch[0], batch[2] = batch[2], batch[0]
	batch[0]["cpu_pct"] = 77
	a.accept(skew, batch...)
	a.accept(0)
	refused(h, a.push(0, sample(h.clock.Now().Add(time.Hour))), 400, "invalid_timestamp")
	if len(got.samples) != 3 || got.samples[1] != nil || got.samples[2] != nil {
		t.Fatalf("%d pokes: %v", len(got.samples), got.samples)
	}
	if newest := got.samples[0]; newest == nil || *newest.CPUPct != 77 || newest.TS.Sub(h.clock.Now()).Abs() > 10*time.Second {
		t.Fatalf("poked with %+v at %s", newest, h.clock.Now())
	}
}

func TestFR_ALERT_04_L2_08_ABufferSentAfterAnOutageCarriesNoOldValue(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	h.clock.Advance(2 * time.Hour)
	var got carried
	h.service.Alerts = &got
	for _, c := range []struct {
		skew, age time.Duration
		carries   bool
	}{{0, 10 * time.Minute, true}, {0, 10*time.Minute + time.Second, false}, {-time.Hour, 10 * time.Minute, true}, {-time.Hour, 11 * time.Minute, false}} {
		got.samples = nil
		newest := h.clock.Now().Add(2*time.Second + c.skew - c.age)
		counts(h, a.accept(c.skew, sample(newest.Add(-20*time.Minute)), sample(newest)), 2, 0, 0)
		if len(got.samples) != 1 || (got.samples[0] != nil) != c.carries {
			t.Errorf("clock %s off, newest sample %s old: poked with %v", c.skew, c.age, got.samples)
		}
	}
}

func TestFR_AGENT_12_TheShiftThresholdsAreExactAndTheShiftIsRounded(t *testing.T) {
	h := newHub(t)
	ms := func(n int) time.Duration { return time.Duration(n) * time.Millisecond }
	for i, c := range []struct {
		first, second int
		shifted       bool
	}{
		{0, -300_000, false},
		{0, -300_001, true},
		{0, 300_000, false},
		{0, 300_001, true},
		{-310_000, -280_000, true},
		{-310_000, -279_999, false},
		{310_000, 280_000, true},
		{310_000, 279_999, false},
	} {
		a := h.enroll(string(rune('a' + i)))
		h.clock.Advance(time.Hour)
		a.accept(ms(c.first), a.batch(ms(c.first), 1)...)
		h.clock.Advance(time.Minute)
		a.shifted(a.accept(ms(c.second), a.batch(ms(c.second), 1)...), c.shifted)
	}
	for i, c := range []struct {
		skew  int
		moved string
	}{{-360_499, "360"}, {-360_500, "361"}, {360_499, "-360"}, {360_500, "-361"}} {
		a := h.enroll(string(rune('r' + i)))
		h.clock.Advance(time.Hour)
		counts(h, a.accept(ms(c.skew), a.batch(ms(c.skew), 1)...), 1, 0, 0)
		h.want(h.metrics("SELECT ts - agent_ts FROM host_samples WHERE host_id = ?", a.id), c.moved)
	}
}

func TestFR_METRIC_05_PresenceIsWrittenBeforeTheBodyIsRead(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	h.clock.Advance(time.Minute)
	body := encode(a.body(0))
	done := a.stall(body, 5)
	defer done()
	want := []string{fmt.Sprint(h.clock.Now().Unix())}
	for start := time.Now(); !slices.Equal(h.metrics("SELECT last_seen_at FROM host_presence"), want); time.Sleep(10 * time.Millisecond) {
		if time.Since(start) > 5*time.Second {
			t.Fatal("presence waits for the body")
		}
	}
	if status := done(); status != 200 {
		t.Fatalf("status %d", status)
	}
}

func TestFR_METRIC_05_AHostWhoseSamplesAlwaysFailStaysOnline(t *testing.T) {
	h := newHub(t)
	broken, healthy := h.enroll("broken"), h.enroll("healthy")
	h.exec(h.db.Metrics, fmt.Sprintf("CREATE TRIGGER poison BEFORE INSERT ON host_samples WHEN new.host_id = '%s' BEGIN SELECT RAISE(ABORT, 'poison'); END", broken.id))
	for range 3 {
		h.clock.Advance(time.Minute)
		refused(h, broken.push(0, sample(h.clock.Now())), 500, "internal")
		counts(h, healthy.push(0, sample(h.clock.Now())), 1, 0, 0)
		if seen := broken.lastSeen(); seen != fmt.Sprint(h.clock.Now().Add(-2*time.Second).Unix()) {
			t.Fatalf("the broken host was last seen at %s", seen)
		}
	}
	h.want([]string{broken.sampleCount()}, "0")
}

func TestH2_06_FR_HOST_03_APushQueuedBeforeARevokeWritesNothing(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	release := hold(h.db.Metrics.Writer.Do)
	defer release()
	answer := make(chan reply, 1)
	body := encode(a.body(0, sample(h.clock.Now())))
	go func() { answer <- a.send(body) }()
	time.Sleep(time.Second)
	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Go(func() { h.remove(a.id) })
	for known := true; known; _, known = h.service.Host(a.secret) {
		time.Sleep(time.Millisecond)
	}
	release()
	refused(h, <-answer, 401, "invalid_credentials")
	wg.Wait()
	h.want(h.orphans(), "0|0|0")
}

func TestFR_AGENT_12_TheSkewIsMeasuredBeforeASlowBodyArrives(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	h.clock.Advance(time.Hour)
	received := h.clock.Now().Unix()
	body := encode(a.body(0, sample(h.clock.Now())))
	finish := a.stall(body, 5)
	defer finish()
	for a.lastSeen() != fmt.Sprint(received) {
		time.Sleep(time.Millisecond)
	}
	h.clock.Advance(20 * time.Second)
	if status := finish(); status != 200 {
		t.Fatal(status)
	}
	h.want(h.metrics("SELECT last_seen_at, clock_skew_ms FROM host_presence"), fmt.Sprintf("%d|0", received))
}

func TestFR_METRIC_02_APushWhoseDiskPointFailsStoresNoSample(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	h.exec(h.db.Metrics, "CREATE TRIGGER no_disks BEFORE INSERT ON host_disks_1m BEGIN SELECT RAISE(ABORT, 'no'); END")
	refused(h, a.push(0, sample(h.clock.Now())), 500, "internal")
	h.want([]string{a.sampleCount()}, "0")
}

func TestFR_METRIC_02_FR_METRIC_05_LateSamplesLeaveTheNewestStateAlone(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	h.clock.Advance(time.Hour)
	first := h.clock.Now().Add(2 * time.Second)
	newest := sample(h.clock.Now())
	counts(h, a.accept(0, newest, sample(h.clock.Now().Add(-15*time.Second))), 2, 0, 0)
	late := sample(h.clock.Now().Add(-10 * time.Second))
	late["disks"].([]object)[0]["used_bytes"] = 999
	counts(h, a.accept(0, late), 1, 0, 0)
	h.want(h.metrics("SELECT first_seen_at, last_sample_ts, last_uptime_seconds FROM host_presence"),
		fmt.Sprintf("%d|%d|%d", first.Unix(), first.Add(-2*time.Second).Unix(), newest["uptime_seconds"]))
	h.want(h.metrics("SELECT DISTINCT used_bytes FROM host_disks_1m WHERE mount = '/'"), "250")
}

func (h *hub) lines(message string) (lines []string) {
	for _, line := range strings.Split(h.logs.String(), "\n") {
		if strings.Contains(line, `msg="`+message+`"`) {
			lines = append(lines, line)
		}
	}
	return lines
}

func TestFR_METRIC_05_APresenceWriteLostWithItsTransactionIsLoggedOnceAMinute(t *testing.T) {
	h := newHub(t)
	first, lost, poisoned := h.enroll("first"), h.enroll("lost"), h.enroll("poisoned")
	h.exec(h.db.Metrics, fmt.Sprintf("CREATE TRIGGER poison BEFORE INSERT ON host_samples WHEN new.host_id = '%s' BEGIN SELECT RAISE(ROLLBACK, 'poison'); END", poisoned.id))
	h.clock.Advance(time.Hour)
	before := lost.lastSeen()
	round := func() {
		release := hold(h.db.Metrics.Writer.Do)
		defer release()
		bad := first.body(0)
		bad["interval_seconds"] = 0
		for _, a := range []*agent{first, lost} {
			refused(h, a.send(encode(bad)), 422, "validation_failed")
		}
		answer := make(chan reply, 1)
		go func() { answer <- poisoned.send(encode(poisoned.body(0, sample(h.clock.Now())))) }()
		time.Sleep(time.Second)
		release()
		refused(h, <-answer, 500, "internal")
		h.settle()
	}
	round()
	if got := lost.lastSeen(); got != before {
		t.Fatalf("the write was meant to be lost, last seen %s", got)
	}
	if got := h.lines("presence not recorded"); len(got) != 1 {
		t.Fatalf("lines: %q", got)
	}
	h.clock.Advance(30 * time.Second)
	round()
	if got := h.lines("presence not recorded"); len(got) != 1 {
		t.Fatalf("lines within the same minute: %q", got)
	}
	h.clock.Advance(31 * time.Second)
	round()
	if got := h.lines("presence not recorded"); len(got) != 2 || strings.Contains(got[1], "failures=1 ") {
		t.Fatalf("lines after a minute: %q", got)
	}
}
