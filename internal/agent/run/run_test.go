package run

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/18cygnus/hostwatch/internal/agent/creds"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/proto"
)

const (
	hubURL    = "https://example.com"
	token     = "hwe_TESTTESTTESTTESTTESTTESTTESTTESTTESTTESTTES"
	oldSecret = "hwa_OLDOLDOLDOLDOLDOLDOLDOLDOLDOLDOLDOLDOLDOLD"
	newSecret = "hwa_NEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEW"
)

type reply struct {
	status     int
	retryAfter string
	code       string
	hints      int
	lose       bool
	hang       bool
}

type attempt struct {
	at     time.Time
	secret string
	req    proto.PushRequest
}

type hub struct {
	mu       sync.Mutex
	push     func(proto.PushRequest) reply
	enroll   func() reply
	pushes   []attempt
	enrolls  []proto.EnrollRequest
	stored   map[time.Time]int
	accepted map[string]bool
}

func up(proto.PushRequest) reply { return reply{status: 200} }

func down(proto.PushRequest) reply { return reply{lose: true} }

func answer(status int) func(proto.PushRequest) reply {
	return func(proto.PushRequest) reply { return reply{status: status} }
}

func (h *hub) set(push func(proto.PushRequest) reply) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.push = push
}

func (h *hub) attempts() []attempt {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.pushes)
}

func (h *hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	secret := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	var out reply
	var body any
	switch r.URL.Path {
	case "/agent/v1/enroll":
		var req proto.EnrollRequest
		if err := proto.Decode(r.Body, r.Header.Get("Content-Encoding"), &req); err != nil {
			w.WriteHeader(400)
			return
		}
		h.mu.Lock()
		h.enrolls = append(h.enrolls, req)
		out = h.enroll()
		n := len(h.enrolls)
		h.accepted = map[string]bool{newSecret: true}
		h.mu.Unlock()
		body = proto.EnrollResponse{HostID: "hst_NEW" + strconv.Itoa(n), Name: "app-2", Group: proto.GroupRef{Name: "Ungrouped"}, AgentSecret: newSecret}
	case "/agent/v1/push":
		var req proto.PushRequest
		if err := proto.Decode(r.Body, r.Header.Get("Content-Encoding"), &req); err != nil || req.Validate() != nil {
			w.WriteHeader(422)
			return
		}
		h.mu.Lock()
		h.pushes = append(h.pushes, attempt{time.Now(), secret, req})
		out = h.push(req)
		if !h.accepted[secret] {
			out = reply{status: 401, code: "invalid_credentials"}
		}
		if out.status == 200 {
			for _, s := range req.Samples {
				h.stored[s.TS]++
			}
		}
		h.mu.Unlock()
		hostID := "hst_OLD"
		if secret == newSecret {
			hostID = "hst_NEW1"
		}
		body = proto.PushResponse{ServerTime: time.Now().UTC(), HostID: hostID, Accepted: len(req.Samples), Hints: proto.Hints{IntervalSeconds: out.hints, MinAgentVersion: "0.1.0"}}
	}
	if out.hang {
		<-r.Context().Done()
		panic(http.ErrAbortHandler)
	}
	if out.lose {
		panic(http.ErrAbortHandler)
	}
	if out.retryAfter != "" {
		w.Header().Set("Retry-After", out.retryAfter)
	}
	w.WriteHeader(out.status)
	if out.status < 300 {
		writeJSON(w, body)
	} else {
		io.WriteString(w, `{"code":"`+out.code+`","request_id":"req_TEST"}`)
	}
}

type source struct {
	mu    sync.Mutex
	stuck bool
	last  time.Time
}

func (s *source) Collect(ctx context.Context) proto.Sample {
	s.mu.Lock()
	stuck := s.stuck
	s.mu.Unlock()
	if stuck {
		<-ctx.Done()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ts := time.Now().UTC().Truncate(time.Second)
	if !ts.After(s.last) {
		ts = s.last.Add(time.Second)
	}
	s.last = ts
	return proto.Sample{TS: ts}
}

func (s *source) Host(proto.Sample) proto.HostInfo {
	var ram int64
	return proto.HostInfo{Hostname: "app", Cores: 1, RAMTotalBytes: &ram}
}

type logs struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logs) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

type rig struct {
	*testing.T
	hub    *hub
	source *source
	logs   *logs
	out    *logs
	opts   Options
	cancel context.CancelFunc
	done   chan error
}

func newRig(t *testing.T) *rig {
	h := &hub{push: up, enroll: func() reply { return reply{status: 201} }, stored: map[time.Time]int{}, accepted: map[string]bool{oldSecret: true}}
	server := httptest.NewTestServer(t, h)
	l, out := &logs{}, &logs{}
	src := &source{}
	return &rig{T: t, hub: h, source: src, logs: l, out: out, opts: Options{
		CredsFile: filepath.Join(t.TempDir(), "state", "credentials.json"),
		Source:    src,
		Clock:     clock.Real{},
		Log:       slog.New(slog.NewTextHandler(l, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Out:       out,
		Transport: server.Client().Transport,
	}}
}

func enrolled(t *testing.T) *rig {
	r := newRig(t)
	err := creds.Save(r.opts.CredsFile, creds.Credentials{Version: 1, HubURL: hubURL, HostID: "hst_OLD", AgentSecret: oldSecret, Name: "app"})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *rig) start() {
	ctx, cancel := context.WithCancel(r.Context())
	r.cancel, r.done = cancel, make(chan error, 1)
	r.Cleanup(cancel)
	go func() { r.done <- Run(ctx, r.opts) }()
	synctest.Wait()
}

func (r *rig) stop() {
	r.Helper()
	r.cancel()
	if err := <-r.done; err != nil {
		r.Fatal(err)
	}
}

func (r *rig) sleep(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

func (r *rig) state() creds.State {
	r.Helper()
	s, err := creds.ReadState(creds.StatePath(r.opts.CredsFile))
	if err != nil {
		r.Fatal(err)
	}
	return s
}

func (r *rig) status() (int, string) {
	r.Helper()
	before := r.out.String()
	code, err := Status(r.Context(), r.opts, 0)
	if err != nil {
		r.Fatal(err)
	}
	return code, strings.TrimPrefix(r.out.String(), before)
}

func gaps(attempts []attempt) []time.Duration {
	var out []time.Duration
	for i := 1; i < len(attempts); i++ {
		out = append(out, attempts[i].at.Sub(attempts[i-1].at))
	}
	return out
}

func timestamps(req proto.PushRequest) []time.Time {
	var out []time.Time
	for _, s := range req.Samples {
		out = append(out, s.TS)
	}
	return out
}

func exit(t *testing.T, err error, code int) {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) || e.Code != code {
		t.Fatalf("error %v, want exit %d", err, code)
	}
}

func TestFR_AGENT_05_OnePushPerIntervalCarriesTheNewSample(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := enrolled(t)
		r.start()
		r.sleep(time.Minute)
		got := r.hub.attempts()
		if len(got) != 5 {
			t.Fatalf("%d pushes", len(got))
		}
		for i, a := range got {
			if len(a.req.Samples) != 1 || a.req.IntervalSeconds != 15 || !a.req.SentAt.Equal(a.at.UTC()) || (i > 0 && a.at.Sub(got[i-1].at) != 15*time.Second) {
				t.Fatalf("push %d: %+v", i, a)
			}
		}
		if code, text := r.status(); code != 0 || !strings.Contains(text, "state: online") || !strings.Contains(text, "secret: hwa_OLDO…\n") ||
			!strings.Contains(text, hubURL) || strings.Contains(text, oldSecret) {
			t.Fatalf("%d %q", code, text)
		}
		r.stop()
	})
}

func TestAC_AGENT_17_AHubOutageIsCaughtUpInOneBatch(t *testing.T) {
	for _, outage := range []time.Duration{3 * time.Minute, 5 * time.Minute, 6 * time.Minute} {
		synctest.Test(t, func(t *testing.T) {
			r := enrolled(t)
			r.hub.set(down)
			r.start()
			r.sleep(outage - time.Second)
			r.hub.set(up)
			before := len(r.hub.attempts())
			r.sleep(73 * time.Second)
			batch := r.hub.attempts()[before].req
			full := len(batch.Samples) == 20
			if !slices.IsSortedFunc(timestamps(batch), time.Time.Compare) || full != (outage >= 5*time.Minute) {
				t.Fatalf("%v: first batch after the outage has %d samples", outage, len(batch.Samples))
			}
			if dropped := batch.Stats.DroppedSamples; full != (dropped > 0) {
				t.Fatalf("%v: dropped_samples %d", outage, dropped)
			}
			taken := int(batch.SentAt.Sub(r.hub.attempts()[0].at)/(15*time.Second)) + 2
			if got := len(batch.Samples) + batch.Stats.DroppedSamples; got < taken-1 || got > taken {
				t.Fatalf("%v: %d sent or dropped of about %d taken", outage, got, taken)
			}
			for ts, times := range r.hub.stored {
				if times != 1 {
					t.Fatalf("%v stored %d times", ts, times)
				}
			}
			r.stop()
		})
	}
}

func TestAC_AGENT_18_RetriesBackOffWhileTheHubIsDown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := enrolled(t)
		r.hub.set(down)
		r.start()
		r.sleep(5 * time.Minute)
		delays := gaps(r.hub.attempts())
		for i, want := range []float64{1, 2, 4, 8, 16, 32, 60, 60} {
			if got := delays[i].Seconds(); math.Abs(got-want) > 0.2*want+1e-6 {
				t.Fatalf("delay %d is %.2fs, want %vs within 20%%: %v", i, got, want, delays)
			}
		}
		r.hub.set(up)
		r.sleep(2 * time.Minute)
		r.hub.set(down)
		before := len(r.hub.attempts())
		r.sleep(time.Minute)
		if got := gaps(r.hub.attempts()[before:])[0]; got > 1200*time.Millisecond {
			t.Fatalf("after a success the first delay is %v", got)
		}
		r.stop()
	})
}

func TestAC_AGENT_19_RetryAfterIsHonoured(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := enrolled(t)
		r.hub.set(func(proto.PushRequest) reply { return reply{status: 429, retryAfter: "30", code: "rate_limited"} })
		r.start()
		r.sleep(3 * time.Minute)
		for _, gap := range gaps(r.hub.attempts()) {
			if gap < 30*time.Second {
				t.Fatalf("gaps %v", gaps(r.hub.attempts()))
			}
		}
		r.stop()
	})
}

func TestAC_AGENT_20_AC_AGENT_21_UnauthorizedKeepsRunningUntilForcedEnrollment(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := enrolled(t)
		r.hub.accepted = map[string]bool{}
		r.start()
		r.sleep(time.Hour)
		delays := gaps(r.hub.attempts())
		if longest := slices.Max(delays); longest < 240*time.Second || longest > 360*time.Second || len(delays) < 15 {
			t.Fatalf("delays %v", delays)
		}
		text := r.logs.String()
		if n := strings.Count(text, "level=ERROR"); n != 4 || !strings.Contains(text, "restored") || !strings.Contains(text, "re-enroll") {
			t.Fatalf("%d errors: %s", n, text)
		}
		if code, out := r.status(); code != 2 || !strings.Contains(out, "state: unauthorized since 2000-01-01T00:00:00Z") {
			t.Fatalf("%d %q", code, out)
		}
		select {
		case err := <-r.done:
			t.Fatalf("the agent stopped: %v", err)
		default:
		}
		if len(r.hub.enrolls) != 0 {
			t.Fatal("the agent enrolled on its own")
		}

		forced := r.opts
		forced.HubURL, forced.Token = hubURL, token
		enrolledAt := time.Now()
		if err := Enroll(t.Context(), forced, true); err != nil {
			t.Fatal(err)
		}
		r.sleep(7 * time.Minute)
		var first *attempt
		for _, a := range r.hub.attempts() {
			if a.secret == newSecret {
				first = &a
				break
			}
		}
		if first == nil || first.req.Stats.DroppedSamples != 0 {
			t.Fatalf("first push of the new host %+v", first)
		}
		for _, s := range first.req.Samples {
			if s.TS.Before(enrolledAt.Add(-15 * time.Second)) {
				t.Fatalf("a sample of the old host was sent for the new one: %v", s.TS)
			}
		}
		if code, _ := r.status(); code != 0 {
			t.Fatalf("status %d", code)
		}
		r.stop()
	})
}

func TestFR_AGENT_09_IncompatibleKeepsRunning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := enrolled(t)
		r.hub.set(answer(426))
		r.start()
		r.sleep(20 * time.Minute)
		if code, _ := r.status(); code != 3 || !strings.Contains(r.logs.String(), "Update the agent.") {
			t.Fatalf("%d %s", code, r.logs)
		}
		r.stop()
	})
}

func TestFR_AGENT_05_ALostReplyResendsTheSameSamplesWithAFreshSentAt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := enrolled(t)
		calls := 0
		r.hub.set(func(req proto.PushRequest) reply {
			if calls++; calls == 1 {
				for _, s := range req.Samples {
					r.hub.stored[s.TS]++
				}
				return reply{lose: true}
			}
			return reply{status: 200}
		})
		r.start()
		r.sleep(3 * time.Second)
		got := r.hub.attempts()
		if len(got) != 2 || !slices.Equal(timestamps(got[0].req), timestamps(got[1].req)) || !got[1].req.SentAt.After(got[0].req.SentAt) ||
			got[1].req.Stats.ConsecutiveFailures != 1 || r.state().Buffered != 0 {
			t.Fatalf("%+v", got)
		}
		r.stop()
	})
}

func TestFR_AGENT_05_TooLargeIsSplitAndTheLastSampleDroppedWithAWarning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := enrolled(t)
		r.hub.set(down)
		r.start()
		r.sleep(100 * time.Second)
		r.hub.set(answer(413))
		r.sleep(75 * time.Second)
		if text := r.logs.String(); !strings.Contains(text, "sample too large for the hub, dropped") {
			t.Fatal(text)
		}
		r.hub.set(up)
		r.sleep(75 * time.Second)
		if s := r.state(); s.Buffered != 0 || s.State != "online" {
			t.Fatalf("%+v", s)
		}
		r.stop()
	})
}

func TestFR_AGENT_05_RejectedBatchesAreDroppedWithCodeAndRequestID(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := enrolled(t)
		r.hub.set(func(proto.PushRequest) reply { return reply{status: 400, code: "invalid_timestamp"} })
		r.start()
		r.sleep(time.Minute)
		for _, a := range r.hub.attempts() {
			if len(a.req.Samples) != 1 {
				t.Fatalf("%d samples", len(a.req.Samples))
			}
		}
		if text := r.logs.String(); len(r.hub.attempts()) != 5 || !strings.Contains(text, "code=invalid_timestamp request_id=req_TEST samples=1") {
			t.Fatalf("%d %s", len(r.hub.attempts()), text)
		}
		if code, _ := r.status(); code != 1 {
			t.Fatal(code)
		}
		r.stop()
	})
}

func TestFR_AGENT_01_HintsMoveTheIntervalOnlyWithinBoundsAndWhenNotSet(t *testing.T) {
	for _, c := range []struct {
		set  time.Duration
		hint int
		want time.Duration
	}{{0, 30, 30 * time.Second}, {0, 5, 15 * time.Second}, {0, 600, 15 * time.Second}, {20 * time.Second, 30, 20 * time.Second}} {
		synctest.Test(t, func(t *testing.T) {
			r := enrolled(t)
			r.opts.Interval = c.set
			r.hub.set(func(proto.PushRequest) reply { return reply{status: 200, hints: c.hint} })
			r.start()
			r.sleep(5 * time.Minute)
			got := gaps(r.hub.attempts())
			if last := got[len(got)-1]; last != c.want || r.hub.attempts()[len(got)].req.IntervalSeconds != int(c.want/time.Second) {
				t.Fatalf("%+v: %v", c, got)
			}
			r.stop()
		})
	}
}

type jumping struct{ offset time.Duration }

func (j *jumping) Now() time.Time {
	j.offset = -j.offset
	return time.Now().Add(j.offset).Round(0)
}

func TestFR_AGENT_12_WallClockJumpsDoNotChangeThePace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := enrolled(t)
		r.opts.Clock = &jumping{time.Hour}
		r.start()
		r.sleep(10 * time.Minute)
		for _, gap := range gaps(r.hub.attempts()) {
			if gap != 15*time.Second {
				t.Fatalf("gaps %v", gaps(r.hub.attempts()))
			}
		}
		if n := strings.Count(r.logs.String(), "Your clock differs from the hub"); n != 1 {
			t.Fatalf("%d clock warnings", n)
		}
		r.stop()
	})
}

func TestFR_AGENT_05_ShutdownSendsOneLastPushAndExits(t *testing.T) {
	cases := map[string]func(*rig){
		"waiting in backoff": func(r *rig) {
			r.hub.set(down)
			r.sleep(3 * time.Minute)
			r.hub.set(up)
		},
		"push in flight": func(r *rig) {
			r.hub.set(func(proto.PushRequest) reply { return reply{hang: true} })
			r.sleep(16 * time.Second)
			r.hub.set(up)
		},
		"collector stuck": func(r *rig) {
			r.source.mu.Lock()
			r.source.stuck = true
			r.source.mu.Unlock()
			r.sleep(2 * time.Minute)
			last := r.hub.attempts()[len(r.hub.attempts())-1]
			if len(last.req.Samples) != 0 || r.state().State != "online" {
				r.Fatalf("no accepted heartbeat: %+v %+v", last.req, r.state())
			}
		},
		"hub hangs on the last push": func(r *rig) {
			r.hub.set(func(proto.PushRequest) reply { return reply{hang: true} })
		},
	}
	for name, arrange := range cases {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := enrolled(t)
				r.start()
				arrange(r)
				before, stopped := len(r.hub.attempts()), time.Now()
				r.stop()
				if took := time.Since(stopped); took > 5*time.Second {
					t.Fatalf("shutdown took %v", took)
				}
				if got := len(r.hub.attempts()) - before; got != 1 {
					t.Fatalf("%d pushes during shutdown", got)
				}
			})
		})
	}
}

func TestFR_AGENT_05_AHungHubStillLetsSamplingContinue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := enrolled(t)
		r.hub.set(func(proto.PushRequest) reply { return reply{hang: true} })
		r.start()
		r.sleep(3 * time.Minute)
		r.hub.set(up)
		r.sleep(2 * time.Minute)
		if len(r.hub.stored) < 20 || r.state().Buffered != 0 {
			t.Fatalf("%d stored, %+v", len(r.hub.stored), r.state())
		}
		r.stop()
	})
}

func TestFR_AGENT_06_ADayOfOutagesStaysBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := enrolled(t)
		r.opts.Log = slog.New(slog.NewTextHandler(r.logs, nil))
		r.start()
		modes := []func(proto.PushRequest) reply{down, up, answer(401), up, answer(503), up, answer(301), up}
		var goroutines, lines []int
		for i := range 24 * 12 {
			r.hub.set(modes[i%len(modes)])
			r.sleep(5 * time.Minute)
			if i%12 == 11 {
				goroutines = append(goroutines, runtime.NumGoroutine())
				lines = append(lines, strings.Count(r.logs.String(), "\n"))
			}
		}
		if slices.Max(goroutines) > goroutines[0]+4 {
			t.Fatalf("goroutines grow: %v", goroutines)
		}
		for i := 1; i < len(lines); i++ {
			if lines[i]-lines[i-1] > 40 {
				t.Fatalf("%d log lines in hour %d: %s", lines[i]-lines[i-1], i, r.logs)
			}
		}
		if r.state().Buffered > 20 {
			t.Fatal(r.state())
		}
		r.stop()
	})
}

func TestAC_AGENT_23_PlainHTTPRefusesToStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.opts.HubURL, r.opts.Token = "http://example.com", token
		exit(t, Run(t.Context(), r.opts), ExitConfig)
		if len(r.hub.enrolls) != 0 {
			t.Fatal("enrolled over plain HTTP")
		}
		r.opts.AllowInsecureHTTP = true
		r.start()
		r.sleep(90 * time.Minute)
		if n := strings.Count(r.logs.String(), "over plain HTTP"); n != 2 {
			t.Fatalf("%d warnings", n)
		}
		r.stop()
		r.opts.AllowInsecureHTTP, r.opts.HubURL = false, ""
		exit(t, Run(t.Context(), r.opts), ExitConfig)
	})
}

func TestFR_AGENT_01_BadIntervalAndMissingEnrollmentRefuseToStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := enrolled(t)
		for _, d := range []time.Duration{9 * time.Second, 61 * time.Second, -time.Second} {
			r.opts.Interval = d
			exit(t, Run(t.Context(), r.opts), ExitConfig)
		}
		fresh := newRig(t)
		exit(t, Run(t.Context(), fresh.opts), ExitConfig)
		if code, text := fresh.status(); code != ExitNotEnrolled || text != "state: not enrolled\n" {
			t.Fatal(code, text)
		}
		if err := os.WriteFile(r.opts.CredsFile, []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		r.opts.Interval = 0
		exit(t, Run(t.Context(), r.opts), ExitConfig)
		_, err := Status(t.Context(), r.opts, 0)
		exit(t, err, ExitConfig)
	})
}

func TestFR_AGENT_06_AnUnwritableStateNeverStopsTheAgent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := enrolled(t)
		if err := os.Mkdir(creds.StatePath(r.opts.CredsFile), 0o700); err != nil {
			t.Fatal(err)
		}
		r.start()
		r.sleep(150 * time.Minute)
		r.stop()
		if n := strings.Count(r.logs.String(), "cannot write the agent state"); n != 3 || len(r.hub.stored) < 500 {
			t.Fatalf("%d warnings, %d samples stored", n, len(r.hub.stored))
		}
	})
}

func TestFR_AGENT_03_AnUnwritableStateDoesNotUndoAnEnrollment(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.opts.HubURL, r.opts.Token = hubURL, token
		if err := os.MkdirAll(creds.StatePath(r.opts.CredsFile), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := Enroll(t.Context(), r.opts, false); err != nil {
			t.Fatal(err)
		}
		if _, err := creds.Read(r.opts.CredsFile); err != nil || !strings.Contains(r.logs.String(), "level=WARN") {
			t.Fatal(err, r.logs)
		}
	})
}

func TestFR_AGENT_02_EnrollWritesAFreshState(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := enrolled(t)
		if err := creds.SaveState(creds.StatePath(r.opts.CredsFile), creds.State{Version: 1, State: "online", LastOKAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
		r.opts.HubURL, r.opts.Token = hubURL, token
		if err := Enroll(t.Context(), r.opts, true); err != nil {
			t.Fatal(err)
		}
		if s := r.state(); s.State != "retrying" || !s.LastOKAt.IsZero() {
			t.Fatalf("%+v", s)
		}
	})
}

func TestFR_AGENT_02_AC_AGENT_27_RunEnrollsOnceThenIgnoresTheToken(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.opts.HubURL, r.opts.Token = hubURL, token
		r.opts.Name, r.opts.Group, r.opts.Provider, r.opts.Region = "app", "production", "Oracle", "Jakarta"
		r.start()
		r.sleep(20 * time.Second)
		r.stop()
		r.start()
		r.sleep(20 * time.Second)
		r.stop()
		if len(r.hub.enrolls) != 1 || len(r.hub.stored) < 2 {
			t.Fatalf("%d enrollments, %d samples", len(r.hub.enrolls), len(r.hub.stored))
		}
		req := r.hub.enrolls[0]
		if *req.Name != "app" || *req.Group != "production" || *req.Provider != "Oracle" || *req.Region != "Jakarta" || req.Host.Hostname != "app" {
			t.Fatalf("%+v", req)
		}
		for path, want := range map[string]fs.FileMode{
			filepath.Dir(r.opts.CredsFile): 0o700, r.opts.CredsFile: 0o600, creds.StatePath(r.opts.CredsFile): 0o600,
		} {
			info, err := os.Stat(path)
			if err != nil || info.Mode().Perm() != want {
				t.Fatal(path, info, err)
			}
			data, _ := os.ReadFile(path)
			if strings.Contains(string(data), "hwe_") {
				t.Fatal("the enrollment token is on disk: " + path)
			}
		}
		err := Enroll(t.Context(), r.opts, false)
		exit(t, err, 1)
		if len(r.hub.enrolls) != 1 {
			t.Fatal("enrolled twice without --force")
		}
	})
}

func TestAC_AGENT_28_AC_SEC_13_LogsAndStatusNeverCarryASecret(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.opts.HubURL, r.opts.Token = hubURL, token
		r.start()
		for _, mode := range []func(proto.PushRequest) reply{up, down, answer(401), answer(403), answer(400), answer(413), answer(426), answer(503), up} {
			r.hub.set(mode)
			r.sleep(10 * time.Minute)
		}
		r.status()
		r.stop()
		text := r.logs.String() + r.out.String()
		if !strings.Contains(text, "level=DEBUG") || strings.Contains(text, token) || strings.Contains(text, newSecret) {
			t.Fatal(text)
		}
	})
}

func TestFR_AGENT_02_EnrollRetriesThenGivesUp(t *testing.T) {
	for _, c := range []struct {
		reply    reply
		attempts int
		code     int
		message  string
	}{
		{reply{status: 503}, 6, ExitUnavailable, "not available"},
		{reply{lose: true}, 6, ExitUnavailable, "not available"},
		{reply{status: 301}, 1, 1, "final URL"},
		{reply{status: 429, retryAfter: "20"}, 4, 1, "status 429"},
		{reply{status: 401, code: "invalid_credentials"}, 1, 1, "Token not recognised. Create a new one in Add host."},
		{reply{status: 401, code: "enrollment_token_expired"}, 1, 1, "Token expired."},
		{reply{status: 401, code: "enrollment_token_revoked"}, 1, 1, "Token was revoked."},
		{reply{status: 409, code: "max_hosts_reached"}, 1, 1, "host limit"},
		{reply{status: 422, code: "group_not_found"}, 1, 1, "Group staging does not exist."},
		{reply{status: 426, code: "unsupported_protocol"}, 1, 1, "Update it."},
		{reply{status: 400, code: "bad_request"}, 1, 1, "400 bad_request"},
		{reply{status: 413, code: "payload_too_large"}, 1, 1, "413 payload_too_large"},
		{reply{status: 200}, 1, 0, ""},
	} {
		synctest.Test(t, func(t *testing.T) {
			r := newRig(t)
			r.opts.HubURL, r.opts.Token, r.opts.Group = hubURL, token, "staging"
			r.hub.enroll = func() reply { return c.reply }
			start := time.Now()
			err := Enroll(t.Context(), r.opts, false)
			if len(r.hub.enrolls) != c.attempts {
				t.Fatalf("%+v: %d attempts, %v", c.reply, len(r.hub.enrolls), err)
			}
			if c.code == 0 {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			exit(t, err, c.code)
			if !strings.Contains(err.Error(), c.message) || strings.Contains(err.Error(), "hwe_") {
				t.Fatalf("%+v: %v", c.reply, err)
			}
			if c.reply.status == 429 && time.Since(start) < 60*time.Second {
				t.Fatalf("Retry-After ignored: %v", time.Since(start))
			}
			if _, err := os.Stat(r.opts.CredsFile); !errors.Is(err, fs.ErrNotExist) {
				t.Fatal(err)
			}
		})
	}
}

func TestFR_AGENT_03_AFailedCredentialWriteNamesTheCreatedHost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.opts.HubURL, r.opts.Token = hubURL, token
		r.hub.enroll = func() reply {
			if err := os.Mkdir(r.opts.CredsFile, 0o700); err != nil {
				t.Error(err)
			}
			return reply{status: 201}
		}
		err := Enroll(t.Context(), r.opts, false)
		exit(t, err, ExitWrite)
		for _, want := range []string{"app-2", "hst_NEW1", "Delete the host", "--force"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("%q lacks %q", err, want)
			}
		}
		if strings.Contains(err.Error(), "hwa_") {
			t.Fatal(err)
		}
	})
}

func TestFR_AGENT_02_NoHostIsCreatedWhenTheCredentialCannotBeStored(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.opts.HubURL, r.opts.Token = hubURL, token
		file := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		r.opts.CredsFile = filepath.Join(file, "credentials.json")
		exit(t, Enroll(t.Context(), r.opts, true), ExitWrite)
		if len(r.hub.enrolls) != 0 {
			t.Fatal("a host was created")
		}
	})
}

func TestFR_AGENT_01_StatusWaitsForTheFirstAcknowledgedPush(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := enrolled(t)
		r.hub.set(down)
		r.start()
		start := time.Now()
		if code, err := Status(t.Context(), r.opts, 10*time.Second); code != 1 || err != nil || time.Since(start) != 10*time.Second {
			t.Fatal(code, err, time.Since(start))
		}
		r.hub.set(up)
		start = time.Now()
		if code, err := Status(t.Context(), r.opts, time.Minute); code != 0 || err != nil || time.Since(start) >= time.Minute {
			t.Fatal(code, err, time.Since(start))
		}
		r.stop()
	})
}

func TestFR_AGENT_09_OlderVersionComparison(t *testing.T) {
	for _, c := range []struct {
		have, want string
		older      bool
	}{{"0.1.0", "0.2.0", true}, {"0.10.0", "0.9.0", false}, {"v1.0.0-rc1", "1.0.1", true}, {"1.0.0", "1.0.0", false}, {"dev", "9.0.0", false}, {"1.0.0", "", false}} {
		if got := older(c.have, c.want); got != c.older {
			t.Errorf("older(%q, %q) = %v", c.have, c.want, got)
		}
	}
}

func writeJSON(w io.Writer, v any) { _ = json.MarshalWrite(w, v) }
