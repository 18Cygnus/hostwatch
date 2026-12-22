package agentapi_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func (h *hub) healthz() time.Duration {
	h.t.Helper()
	start := time.Now()
	if res := h.do("GET", "/healthz", "", h.freshIP(), nil); res.status != 200 {
		h.t.Fatalf("healthz: %d %s", res.status, res.raw)
	}
	return time.Since(start)
}

func (h *hub) flood(n int, ip string, body []byte) (statuses map[int]int) {
	statuses = map[int]int{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, 50)
	for i := range n {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			res := h.do("POST", "/agent/v1/push", fmt.Sprintf("hwa_TESTTESTTESTrandom%d", i), ip, body)
			mu.Lock()
			defer mu.Unlock()
			statuses[res.status]++
		})
	}
	wg.Wait()
	return statuses
}

func TestAC_AGENT_15_19_TheHostLimitAnswers429WithRetryAfter(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	h.clock.Advance(time.Minute)
	var passed, limited int
	for range 30 {
		res := a.send(encode(a.body(0)))
		switch {
		case res.status == 200 && limited == 0:
			passed++
		case res.status == 429 && res.header.Get("Retry-After") == "2" && res.code() == "rate_limited":
			limited++
		}
	}
	if passed != 5 || limited != 25 {
		t.Fatalf("passed %d limited %d", passed, limited)
	}
	seen := a.lastSeen()
	h.clock.Advance(time.Second)
	refused(h, a.send(encode(a.body(0))), 429, "rate_limited")
	h.want([]string{a.lastSeen()}, seen)
	if took := h.healthz(); took > slowdown*100*time.Millisecond {
		t.Fatalf("healthz took %v", took)
	}
}

func TestAC_AGENT_16_AC_SEC_11_UnknownBearersNeverReachTheDatabase(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	var releases []func()
	for _, do := range []func(context.Context, func(*sqlitex.Tx) error) error{
		h.db.Hostwatch.Writer.Do, h.db.Metrics.Writer.Do,
		h.db.Hostwatch.Reader.Do, h.db.Hostwatch.Reader.Do, h.db.Metrics.Reader.Do, h.db.Metrics.Reader.Do,
	} {
		release := hold(do)
		defer release()
		releases = append(releases, release)
	}
	finished := make(chan map[int]int)
	go func() { finished <- h.flood(1000, "198.51.100.66", encode(a.body(0))) }()
	select {
	case statuses := <-finished:
		if statuses[401] != 5 || statuses[429] != 995 {
			t.Fatalf("statuses: %v", statuses)
		}
	case <-time.After(time.Minute):
		t.Error("a random bearer waited for the database")
		for _, release := range releases {
			release()
		}
		<-finished
	}
}

func TestAC_AGENT_35_AC_SEC_11_H2_05_KnownAgentsBehindAFloodingIPStayServed(t *testing.T) {
	h := newHub(t)
	const ip = "198.51.100.66"
	var agents []*agent
	for i := range 30 {
		a := h.enroll(fmt.Sprintf("app%d", i))
		a.ip = ip
		agents = append(agents, a)
	}
	if statuses := h.flood(20, ip, nil); statuses[401] != 5 || statuses[429] != 15 {
		t.Fatalf("statuses: %v", statuses)
	}
	var flooding atomic.Bool
	flooding.Store(true)
	var background sync.WaitGroup
	background.Go(func() {
		for i := 0; i < 200 && flooding.Load(); i++ {
			h.flood(100, ip, nil)
		}
	})
	defer background.Wait()
	defer flooding.Store(false)
	var slowest time.Duration
	for range 3 {
		h.clock.Advance(15 * time.Second)
		bodies := make([][]byte, len(agents))
		for i, a := range agents {
			bodies[i] = encode(a.body(0, sample(h.clock.Now())))
		}
		var wg sync.WaitGroup
		for i, a := range agents {
			wg.Go(func() {
				if res := a.send(bodies[i]); res.status != 200 || res.num("accepted") != 1 {
					t.Errorf("legit agent: %d %s", res.status, res.raw)
				}
			})
		}
		slowest = max(slowest, h.healthz())
		wg.Wait()
	}
	if slowest > slowdown*100*time.Millisecond {
		t.Fatalf("healthz took %v during the flood", slowest)
	}
}

func TestH2_06_TheSamePushOnTwoConnectionsStoresOneRow(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	body := encode(a.body(0, a.batch(0, 10)...))
	var accepted, duplicate atomic.Int32
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			res := a.send(body)
			accepted.Add(int32(res.num("accepted")))
			duplicate.Add(int32(res.num("duplicate")))
		})
	}
	wg.Wait()
	if accepted.Load() != 10 || duplicate.Load() != 40 {
		t.Fatalf("accepted %d duplicate %d", accepted.Load(), duplicate.Load())
	}
	h.want([]string{a.sampleCount()}, "10")
}

func (h *hub) orphans() []string {
	return h.metrics(`SELECT (SELECT count(*) FROM host_samples), (SELECT count(*) FROM host_disks_1m), (SELECT count(*) FROM host_presence)`)
}

func TestH2_06_FR_HOST_03_APushAuthenticatedBeforeADeleteWritesNothing(t *testing.T) {
	h := newHub(t)
	for name, c := range map[string]struct {
		change func(object)
		status int
	}{
		"valid":    {func(object) {}, 401},
		"rejected": {func(b object) { b["interval_seconds"] = 0 }, 422},
	} {
		a := h.enroll(name)
		body := a.body(0, sample(h.clock.Now()))
		c.change(body)
		reader, writer := io.Pipe()
		req, err := http.NewRequest("POST", h.server.URL+"/agent/v1/push", reader)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+a.secret)
		req.Header.Set("Expect", "100-continue")
		status := make(chan int, 1)
		go func() {
			res, err := (&http.Client{Transport: &http.Transport{ExpectContinueTimeout: time.Minute, DisableKeepAlives: true}}).Do(req)
			if err != nil {
				t.Error(err)
				status <- 0
				return
			}
			res.Body.Close()
			status <- res.StatusCode
		}()
		data := encode(body)
		writer.Write(data[:1])
		h.remove(a.id)
		writer.Write(data[1:])
		writer.Close()
		if got := <-status; got != c.status {
			t.Fatalf("%s: status %d", name, got)
		}
		h.want(h.orphans(), "0|0|0")
	}
}

func TestH2_06_DeletingHostsWhileTheyPushLeavesNoOrphans(t *testing.T) {
	h := newHub(t)
	var agents []*agent
	for i := range 20 {
		agents = append(agents, h.enroll(fmt.Sprintf("app%d", i)))
	}
	var wg sync.WaitGroup
	for _, a := range agents {
		a.ip = h.freshIP()
		body := encode(a.body(0, a.batch(0, 5)...))
		for range 3 {
			wg.Go(func() {
				if res := a.send(body); res.status != 200 && res.status != 401 {
					t.Errorf("%d %s", res.status, res.raw)
				}
			})
		}
		wg.Go(func() { h.remove(a.id) })
	}
	wg.Wait()
	h.want(h.orphans(), "0|0|0")
}

func TestH2_07_AFullSampleQueueAnswers503AndRecovers(t *testing.T) {
	h := newHub(t)
	var agents []*agent
	var bodies [][]byte
	for i := range 60 {
		agents = append(agents, h.enroll(fmt.Sprintf("app%d", i)))
	}
	h.clock.Advance(time.Hour)
	for _, a := range agents {
		bodies = append(bodies, encode(a.body(0, a.batch(0, 40)...)))
	}
	release := hold(h.db.Metrics.Writer.Do)
	defer release()
	replies := make([]reply, len(agents))
	var full atomic.Int32
	var wg sync.WaitGroup
	for i, a := range agents {
		wg.Go(func() {
			replies[i] = a.send(bodies[i])
			if replies[i].status == 503 {
				full.Add(1)
			}
		})
	}
	for start := time.Now(); full.Load() < 4; time.Sleep(time.Millisecond) {
		if time.Since(start) > time.Minute {
			t.Fatalf("only %d requests were turned away", full.Load())
		}
	}
	release()
	wg.Wait()
	var turnedAway []int
	for i, res := range replies {
		switch {
		case res.status == 200 && res.num("accepted") == 40:
			h.want([]string{agents[i].sampleCount()}, "40")
		case res.status == 503 && res.header.Get("Retry-After") == "5" && res.code() == "unavailable":
			h.want([]string{agents[i].sampleCount()}, "0")
			turnedAway = append(turnedAway, i)
		default:
			t.Fatalf("%d %s", res.status, res.raw)
		}
	}
	h.clock.Advance(2 * time.Second)
	for _, i := range turnedAway {
		counts(h, agents[i].send(bodies[i]), 40, 0, 0)
	}
	h.want(h.metrics("SELECT count(*) FROM host_samples"), "2400")
}

func TestFR_METRIC_05_A503PushStillCountsAsSeen(t *testing.T) {
	h := newHub(t)
	var agents []*agent
	for i := range 60 {
		agents = append(agents, h.enroll(fmt.Sprintf("app%d", i)))
	}
	h.clock.Advance(time.Hour)
	release := hold(h.db.Metrics.Writer.Do)
	defer release()
	turnedAway := make(chan *agent, len(agents))
	var wg sync.WaitGroup
	for _, a := range agents {
		body := encode(a.body(0, a.batch(0, 40)...))
		wg.Go(func() {
			if a.send(body).status == 503 {
				turnedAway <- a
			}
		})
	}
	first := <-turnedAway
	release()
	wg.Wait()
	h.settle()
	h.restart()
	h.want([]string{first.lastSeen()}, fmt.Sprint(h.clock.Now().Unix()))
}

func TestFR_METRIC_02_ThousandSamplesFromThirtyHostsInTwoSeconds(t *testing.T) {
	h := newHub(t)
	var agents []*agent
	var bodies [][]byte
	for i := range 30 {
		a := h.enroll(fmt.Sprintf("app%d", i))
		agents = append(agents, a)
	}
	h.clock.Advance(time.Hour)
	for _, a := range agents {
		bodies = append(bodies, encode(a.body(0, a.batch(0, 34)...)))
	}
	start := time.Now()
	var wg sync.WaitGroup
	for i, a := range agents {
		wg.Go(func() {
			if res := a.send(bodies[i]); res.num("accepted") != 34 {
				t.Errorf("%d %s", res.status, res.raw)
			}
		})
	}
	wg.Wait()
	if took := time.Since(start); took > slowdown*2*time.Second {
		t.Fatalf("took %v", took)
	}
	h.want(h.metrics("SELECT count(*), count(DISTINCT host_id) FROM host_samples"), "1020|30")
}

func BenchmarkNFR_06_ThirtyHostsPush(b *testing.B) {
	h := newHub(b)
	var agents []*agent
	for i := range 30 {
		agents = append(agents, h.enroll(fmt.Sprintf("app%d", i)))
	}
	for b.Loop() {
		h.clock.Advance(15 * time.Second)
		var wg sync.WaitGroup
		for _, a := range agents {
			body := encode(a.body(0, sample(h.clock.Now())))
			wg.Go(func() {
				if res := a.send(body); res.status != 200 {
					b.Errorf("%d %s", res.status, res.raw)
				}
			})
		}
		wg.Wait()
	}
}

func (a *agent) padded(size int) []byte {
	body := a.body(0, sample(a.h.clock.Now()))
	body["pad"] = strings.Repeat("a", size)
	return encode(body)
}

func TestAC_SEC_11_UnfinishedBodiesAbove16KiBHoldAtMostSixteenSlots(t *testing.T) {
	h := newHub(t)
	var agents []*agent
	for i := range 40 {
		agents = append(agents, h.enroll(fmt.Sprintf("app%d", i)))
	}
	probe, small := h.enroll("probe"), h.enroll("small")
	var finish []func() int
	for _, a := range agents {
		body := a.padded(20 << 10)
		done := a.stall(body, len(body)-1)
		defer done()
		finish = append(finish, done)
	}
	time.Sleep(time.Second)
	var res reply
	for start := time.Now(); res.status != 503; {
		if time.Since(start) > time.Minute {
			t.Fatalf("a body above 16 KiB was never turned away: %d %s", res.status, res.raw)
		}
		h.clock.Advance(2 * time.Second)
		res = probe.send(probe.padded(20 << 10))
	}
	if res.code() != "unavailable" || res.header.Get("Retry-After") != "5" {
		t.Fatalf("%v %s", res.header, res.raw)
	}
	if res := small.push(0, sample(h.clock.Now())); res.status != 200 {
		t.Fatalf("a small push: %d %s", res.status, res.raw)
	}
	statuses := map[int]int{}
	for _, done := range finish {
		statuses[done()]++
	}
	if statuses[200] != 16 || statuses[503] != 24 {
		t.Fatalf("statuses: %v", statuses)
	}
	h.clock.Advance(2 * time.Second)
	if res := probe.send(probe.padded(20 << 10)); res.status != 200 {
		t.Fatalf("after the release: %d %s", res.status, res.raw)
	}
}

func TestAC_AGENT_13_ABodyThatMissesTheReadDeadlineIsAskedToRetry(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	h.clock.Advance(time.Minute)
	request := httptest.NewRequest("POST", "/agent/v1/push", iotest.ErrReader(os.ErrDeadlineExceeded))
	request.Header.Set("Authorization", "Bearer "+a.secret)
	response := httptest.NewRecorder()
	request, _, _ = h.agents.Authorize(response, request, "agent")
	h.agents.Handlers()["agentPush"].ServeHTTP(response, request)
	if response.Code != 503 || response.Header().Get("Retry-After") != "5" || !strings.Contains(response.Body.String(), `"unavailable"`) {
		t.Fatalf("%d %v %s", response.Code, response.Header(), response.Body)
	}
	h.want([]string{a.lastSeen()}, fmt.Sprint(h.clock.Now().Unix()))
}
