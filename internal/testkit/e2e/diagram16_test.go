package e2e

import (
	"encoding/json/v2"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/agent/creds"
	"github.com/18cygnus/hostwatch/internal/agent/run"
)

func TestDiagramA16_AgentLifeCycle(t *testing.T) {
	w := newWorld(t)
	w.start()
	b := w.admin()
	token := b.token()
	file := filepath.Join(w.dir, "flags", "credentials.json")

	w.step(t, "AG with an http:// hub and no --allow-insecure-http exits 78", func(t *testing.T) {
		code, _, stderr := command("agent", "run", "--hub", w.url, "--token", token, "--creds-file", file)
		if code != 78 || !strings.Contains(stderr, "--allow-insecure-http") {
			t.Fatal(code, stderr)
		}
	})
	w.step(t, "AG with --interval outside 10 to 60 seconds exits 78", func(t *testing.T) {
		for _, interval := range []string{"9", "61"} {
			code, _, stderr := command("agent", "run", "--hub", w.url, "--token", token, "--allow-insecure-http", "--interval", interval, "--creds-file", file)
			if code != 78 || !strings.Contains(stderr, "10 to 60") {
				t.Fatal(interval, code, stderr)
			}
		}
		if _, err := os.Stat(file); err == nil {
			t.Fatal("something was written")
		}
	})

	a := w.agent("app", token)
	status := func() (int, string) {
		options := a.options
		a.out.mu.Lock()
		a.out.b.Reset()
		a.out.mu.Unlock()
		code, err := run.Status(t.Context(), options, 0)
		if err != nil {
			t.Fatal(err)
		}
		return code, a.out.String()
	}
	w.step(t, "hw agent status before enrollment exits 4", func(t *testing.T) {
		if code, out := status(); code != 4 || !strings.Contains(out, "not enrolled") {
			t.Fatal(code, out)
		}
	})
	a.start()
	w.step(t, "AG with HW_TOKEN and no credentials enrolls and gets 201", func(t *testing.T) {
		w.eventually("enrolled", func() bool { return len(a.wire.seen()) > 0 })
		if got := a.wire.seen()[0]; got.path != "/agent/v1/enroll" || got.status != 201 {
			t.Fatal(got.path, got.status)
		}
	})
	a.reports(time.Minute)
	w.step(t, "AG writes credentials.json and state.json", func(t *testing.T) {
		for _, path := range []string{a.creds, creds.StatePath(a.creds)} {
			if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
				t.Fatal(path, info, err)
			}
			if _, err := os.Stat(path + ".tmp"); err == nil {
				t.Fatal("left behind", path)
			}
		}
	})
	w.step(t, "AG with credentials skips enrollment, ignores the token and repairs an open mode with a WARN", func(t *testing.T) {
		a.stop()
		if err := os.Chmod(a.creds, 0o644); err != nil {
			t.Fatal(err)
		}
		a.options.Token = "hwe_TESTTESTTESTanothertoken"
		a.start()
		a.reports(time.Minute)
		info, err := os.Stat(a.creds)
		if err != nil || info.Mode().Perm() != 0o600 || a.warnings("credentials file was open to other users") != 1 {
			t.Fatal(info, err)
		}
		if enrolls := len(a.wire.seen()) - len(a.wire.pushes()); enrolls != 1 {
			t.Fatal(enrolls, "enrollments")
		}
	})
	w.step(t, "AG reads CPU, available memory, swap, load, real disks, network rates and uptime", func(t *testing.T) {
		w.pass(time.Minute)
		pushes := a.wire.pushes()
		s := pushes[len(pushes)-1].request.Samples[0]
		if s.CPUPct == nil || s.MemAvailableBytes == nil || s.MemTotalBytes == nil || s.SwapTotalBytes == nil || s.SwapUsedBytes == nil ||
			s.Load1 == nil || s.Load5 == nil || s.Load15 == nil || len(s.Disks) == 0 || s.NetRxBps == nil || s.NetTxBps == nil || s.UptimeSeconds == nil {
			t.Fatalf("%+v", s)
		}
		for _, d := range s.Disks {
			if d.Mount == "/proc" || d.Mount == "/dev/shm" || d.Mount == "/sys" || d.TotalBytes <= 0 {
				t.Fatal(d.Mount)
			}
		}
	})
	w.step(t, "AG POST push carries protocol_version, agent_version, sent_at and samples with the bearer secret", func(t *testing.T) {
		e := a.wire.pushes()[len(a.wire.pushes())-1]
		if e.bearer != a.credentials().AgentSecret || e.request.ProtocolVersion != 1 || e.request.AgentVersion == "" || e.request.SentAt.IsZero() || len(e.request.Samples) == 0 {
			t.Fatalf("%+v", e.request)
		}
	})
	w.step(t, "HTTP answers 200 with accepted, interval_seconds and min_agent_version", func(t *testing.T) {
		e := a.wire.pushes()[len(a.wire.pushes())-1]
		if e.status != 200 || e.response.Accepted != 1 || e.response.Hints.IntervalSeconds != 15 || e.response.Hints.MinAgentVersion == "" {
			t.Fatal(e.raw)
		}
	})
	w.step(t, "AG takes the interval of the hint", func(t *testing.T) {
		b.want(200, "PATCH", "/api/v1/hub/settings", `{"agent_interval_seconds":30}`)
		w.pass(3 * time.Minute)
		pushes := a.wire.pushes()
		if got := gaps(pushes[len(pushes)-3:]); got[0] < 30*time.Second || got[1] < 30*time.Second || pushes[len(pushes)-1].request.IntervalSeconds != 30 {
			t.Fatal(got)
		}
	})
	w.step(t, "AG ignores a hint outside its own range and fields it does not know, commands included", func(t *testing.T) {
		a.wire.answering(func(_ *http.Response, body []byte) []byte {
			var reply map[string]any
			if err := json.Unmarshal(body, &reply); err != nil {
				return body
			}
			reply["hints"].(map[string]any)["interval_seconds"] = 1
			reply["command"], reply["fetch_url"] = "rm -rf /", "http://evil.example"
			out, err := json.Marshal(reply)
			if err != nil {
				return body
			}
			return out
		})
		defer a.wire.answering(nil)
		before := len(a.wire.pushes())
		w.pass(2 * time.Minute)
		after := a.wire.pushes()[before:]
		if len(after) < 3 || len(after) > 5 || after[len(after)-1].request.IntervalSeconds != 30 || a.state().State != "online" {
			t.Fatal(len(after), a.state())
		}
	})
	w.step(t, "AG writes status, last_ok_at, buffered and dropped to state.json", func(t *testing.T) {
		got := a.state()
		if got.State != "online" || got.LastOKAt.IsZero() || w.clock.Now().Sub(got.LastOKAt) > time.Minute || got.Buffered != 0 || got.Dropped != 0 {
			t.Fatalf("%+v", got)
		}
		if code, out := status(); code != 0 || !strings.Contains(out, "state: online") || strings.Contains(out, a.credentials().AgentSecret) {
			t.Fatal(code, out)
		}
	})
	for _, c := range []struct {
		name, state string
		code, http  int
	}{
		{"hw agent status exits 1 while retrying", "retrying", 1, 500},
		{"hw agent status exits 2 when unauthorized", "unauthorized", 2, 401},
		{"hw agent status exits 3 when incompatible", "incompatible", 3, 426},
	} {
		w.step(t, c.name, func(t *testing.T) {
			a.wire.answering(func(res *http.Response, body []byte) []byte {
				res.StatusCode = c.http
				return []byte(`{}`)
			})
			defer func() {
				a.wire.answering(nil)
				w.until("online again", 7*time.Minute, func() bool { return a.state().State == "online" })
			}()
			w.until(c.state, 2*time.Minute, func() bool { return a.state().State == c.state })
			if code, out := status(); code != c.code {
				t.Fatal(code, out)
			}
		})
	}
	w.step(t, "SIGTERM makes AG push one last time and end", func(t *testing.T) {
		w.pass(10 * time.Second)
		before := len(a.wire.pushes())
		a.stop()
		last := a.wire.pushes()[before:]
		if len(last) != 1 || last[0].status != 200 {
			t.Fatal(len(last))
		}
	})
}
