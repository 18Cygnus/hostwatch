package e2e

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/agent/creds"
	"github.com/18cygnus/hostwatch/internal/agent/run"
)

func running(t *testing.T) (*world, *browser, *agent) {
	t.Helper()
	w := newWorld(t)
	w.start()
	b := w.admin()
	a := w.agent("app", b.token()).start()
	a.reports(time.Minute)
	w.pass(time.Minute)
	return w, b, a
}

func gaps(exchanges []exchange) (out []time.Duration) {
	for i := 1; i < len(exchanges); i++ {
		out = append(out, exchanges[i].at-exchanges[i-1].at)
	}
	return out
}

func (a *agent) warnings(message string) (n int) {
	for line := range strings.Lines(a.log.String()) {
		if strings.Contains(line, "level=WARN") && strings.Contains(line, message) {
			n++
		}
	}
	return n
}

func TestDiagram8a_HubDownForAWhile(t *testing.T) {
	w, _, a := running(t)
	w.kill()
	down := len(a.wire.pushes())

	w.step(t, "AG keeps sampling every interval and holds at most 20 samples, the oldest dropped", func(t *testing.T) {
		w.pass(8 * time.Minute)
		if got := a.state(); got.Buffered != 20 || got.Dropped == 0 || got.State != "retrying" {
			t.Fatalf("%+v", got)
		}
	})
	w.step(t, "AG waits 1, 2, 4 and so on up to 60 seconds with 20 percent jitter between failed pushes", func(t *testing.T) {
		failed := a.wire.pushes()[down:]
		if len(failed) < 9 {
			t.Fatal(len(failed))
		}
		base := time.Second
		for i, gap := range gaps(failed) {
			if failed[i].err == nil {
				t.Fatal("a push reached a killed hub", failed[i].status)
			}
			if low, high := base*8/10, base*12/10+2*time.Second; gap < low || gap > high {
				t.Fatalf("gap %d is %v, want %v to %v", i, gap, low, high)
			}
			base = min(2*base, time.Minute)
		}
	})
	w.step(t, "a hub that is starting answers 503 with Retry-After and AG waits at least that long", func(t *testing.T) {
		key := filepath.Join(w.config, "master.key")
		if err := os.Rename(key, key+".aside"); err != nil {
			t.Fatal(err)
		}
		held, err := os.Open(w.config)
		if err != nil {
			t.Fatal(err)
		}
		defer held.Close()
		if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX); err != nil {
			t.Fatal(err)
		}
		w.spawn()
		refused := func() []exchange {
			return slices.DeleteFunc(a.wire.pushes(), func(e exchange) bool { return e.status != 503 })
		}
		w.until("two pushes to a starting hub", 3*time.Minute, func() bool { return len(refused()) >= 2 })
		if got := refused(); got[1].at-got[0].at < 5*time.Second || !strings.Contains(got[0].raw, `"code":"unavailable"`) {
			t.Fatal(gaps(got), got[0].raw)
		}
		if err := os.Rename(key+".aside", key); err != nil {
			t.Fatal(err)
		}
	})
	w.ready()

	var caught exchange
	w.step(t, "AG sends the held samples with their own times, oldest first, in one push", func(t *testing.T) {
		before := a.wire.accepted()
		w.until("the backlog arrives", 2*time.Minute, func() bool { return a.wire.accepted() > before })
		pushes := a.wire.pushes()
		caught = pushes[slices.IndexFunc(pushes, func(e exchange) bool { return e.status == 200 && len(e.request.Samples) > 1 })]
		times := []int64{}
		for _, s := range caught.request.Samples {
			times = append(times, s.TS.Unix())
		}
		if len(times) != 20 || !slices.IsSorted(times) || times[len(times)-1]-times[0] < 19*15 || caught.request.SentAt.Unix()-times[19] > 15 {
			t.Fatal(times, caught.request.SentAt)
		}
	})
	w.step(t, "HTTP answers 200 with accepted, duplicate, too_old, clock_skew_ms and ts_replaced", func(t *testing.T) {
		r := caught.response
		if r.Accepted != 20 || r.Duplicate != 0 || r.TooOld != 0 || r.ClockSkewMS < -1000 || r.ClockSkewMS > 0 || r.TSReplaced || !strings.Contains(caught.raw, `"ts_replaced":false`) {
			t.Fatal(caught.raw)
		}
	})
	w.step(t, "AG empties the buffer and returns to the normal schedule", func(t *testing.T) {
		before := len(a.wire.pushes())
		w.pass(time.Minute)
		after := a.wire.pushes()[before:]
		if got := a.state(); got.Buffered != 0 || got.State != "online" || len(after) < 3 {
			t.Fatalf("%+v %d", got, len(after))
		}
		for _, e := range after {
			if len(e.request.Samples) != 1 || e.status != 200 {
				t.Fatal(e.status, len(e.request.Samples))
			}
		}
	})
	w.step(t, "429 rate_limited makes AG wait at least Retry-After", func(t *testing.T) {
		secret := a.credentials().AgentSecret
		burn := true
		a.wire.beforeEach(func() {
			if !burn {
				return
			}
			burn = false
			client := w.browser()
			for range 6 {
				client.call("POST", "/agent/v1/push", "{}", map[string]string{"Authorization": "Bearer " + secret})
			}
		})
		defer a.wire.beforeEach(nil)
		asked := ""
		a.wire.answering(func(res *http.Response, body []byte) []byte {
			if res.StatusCode == 429 {
				asked = res.Header.Get("Retry-After")
				res.Header.Set("Retry-After", "20")
			}
			return body
		})
		defer a.wire.answering(nil)
		before := len(a.wire.pushes())
		w.until("a limited push and the next one", time.Minute, func() bool { return len(a.wire.pushes()) >= before+2 })
		got := a.wire.pushes()[before:]
		if got[0].status != 429 || got[1].status != 200 || asked == "" || got[1].at-got[0].at < 20*time.Second {
			t.Fatal(got[0].status, got[1].status, asked, gaps(got[:2]))
		}
	})
	w.step(t, "MW has every acknowledged sample exactly once, and the late ones are in the rollups", func(t *testing.T) {
		a.stop()
		w.terminate()
		stored(t, w, a)
		w.rolledUp()
	})
}

func stored(t *testing.T, w *world, agents ...*agent) (total int) {
	t.Helper()
	have := map[string]bool{}
	for _, row := range strings.Split(w.database(true, "SELECT host_id, agent_ts FROM host_samples"), "\n") {
		if have[row] {
			t.Fatal("stored twice:", row)
		}
		have[row] = true
	}
	for _, a := range agents {
		for _, e := range a.wire.pushes() {
			if e.status != 200 {
				continue
			}
			for _, s := range e.request.Samples {
				if row := e.response.HostID + "|" + strconv.FormatInt(s.TS.Unix(), 10); !have[row] {
					t.Fatalf("acknowledged and lost: %s", row)
				}
				total++
			}
		}
	}
	return total
}

func copyFolder(t *testing.T, from, to string) {
	t.Helper()
	if err := os.RemoveAll(to); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(to, os.DirFS(from)); err != nil {
		t.Fatal(err)
	}
	found, err := os.ReadDir(to)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range found {
		if err := os.Chmod(filepath.Join(to, f.Name()), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDiagram8b_HubMovesToAnotherMachine(t *testing.T) {
	w, b, a := running(t)
	host := a.credentials().HostID

	w.step(t, "a new machine with the copied data behind the same name takes the push with the old secret", func(t *testing.T) {
		w.terminate()
		copyFolder(t, w.data, filepath.Join(w.dir, "new", "data"))
		copyFolder(t, w.config, filepath.Join(w.dir, "new", "config"))
		w.data, w.config = filepath.Join(w.dir, "new", "data"), filepath.Join(w.dir, "new", "config")
		w.start()
		a.reports(2 * time.Minute)
		if last := a.wire.pushes()[len(a.wire.pushes())-1]; last.response.HostID != host {
			t.Fatal(last.raw)
		}
	})
	w.step(t, "a certificate that is not trusted keeps AG retrying", func(t *testing.T) {
		target, err := url.Parse(w.url)
		if err != nil {
			t.Fatal(err)
		}
		proxy := httptest.NewUnstartedServer(httputil.NewSingleHostReverseProxy(target))
		proxy.Config.ErrorLog = log.New(io.Discard, "", 0)
		proxy.StartTLS()
		defer proxy.Close()
		moved := a.credentials()
		moved.HubURL = proxy.URL
		a.stop()
		if err := creds.Save(a.creds, moved); err != nil {
			t.Fatal(err)
		}
		before := a.wire.accepted()
		a.options.HubURL = ""
		a.start()
		w.pass(5 * time.Minute)
		last := a.wire.pushes()[len(a.wire.pushes())-1]
		if last.err == nil || !strings.Contains(last.err.Error(), "certificate") || a.wire.accepted() != before || a.state().State != "retrying" {
			t.Fatal(last.err, a.state())
		}
	})
	w.step(t, "an admin edits hub_url in credentials.json, restarts AG and it reports again", func(t *testing.T) {
		moved := a.credentials()
		a.stop()
		moved.HubURL = strings.Replace(w.url, "127.0.0.1", "localhost", 1)
		if err := creds.Save(a.creds, moved); err != nil {
			t.Fatal(err)
		}
		a.start()
		a.reports(2 * time.Minute)
	})
	w.step(t, "another hints.public_url is warned about once an hour and AG stays where it is", func(t *testing.T) {
		b.want(200, "PATCH", "/api/v1/hub/settings", `{"public_url":"http://hub.example.test"}`)
		w.pass(10 * time.Minute)
		first := a.warnings("another public URL")
		w.advance(time.Hour)
		w.pass(time.Minute)
		last := a.wire.pushes()[len(a.wire.pushes())-1]
		if last.status != 200 || last.response.Hints.PublicURL != "http://hub.example.test" || first != 1 || a.warnings("another public URL") != 2 ||
			!strings.Contains(a.credentials().HubURL, "localhost") {
			t.Fatal(last.raw, first, a.warnings("another public URL"), a.credentials().HubURL)
		}
	})
}

func TestDiagram8c_CredentialRejectedThenEnrolledAgain(t *testing.T) {
	w, b, a := running(t)
	old := a.credentials()

	w.step(t, "a deleted host gets 401 invalid_credentials", func(t *testing.T) {
		b.want(204, "DELETE", "/api/v1/hosts/"+old.HostID, "")
		before := len(a.wire.pushes())
		w.until("the next push", time.Minute, func() bool { return len(a.wire.pushes()) > before })
		if got := a.wire.pushes()[before]; got.status != 401 || !strings.Contains(got.raw, "invalid_credentials") {
			t.Fatal(got.status, got.raw)
		}
	})
	w.step(t, "AG goes UNAUTHORIZED, logs ERROR with the way out, and keeps sampling", func(t *testing.T) {
		w.pass(time.Minute)
		if got := a.state(); got.State != "unauthorized" || got.Buffered == 0 || !strings.Contains(a.log.String(), "level=ERROR") ||
			!strings.Contains(a.log.String(), "credential rejected by hub") || !strings.Contains(a.log.String(), "--force") {
			t.Fatalf("%+v %s", got, a.log)
		}
	})
	w.step(t, "AG neither exits nor enrolls by itself and waits up to 300 seconds", func(t *testing.T) {
		before := len(a.wire.pushes())
		w.pass(30 * time.Minute)
		rejected := a.wire.pushes()[before:]
		longest := slices.Max(gaps(rejected))
		enrolls := len(a.wire.seen()) - len(a.wire.pushes())
		if longest < 4*time.Minute || longest > 6*time.Minute+2*time.Second || enrolls != 1 {
			t.Fatal(longest, enrolls, gaps(rejected))
		}
		select {
		case err := <-a.done:
			t.Fatal("the agent ended", err)
		default:
		}
	})
	forced := func(t *testing.T) {
		t.Helper()
		options := a.options
		options.Token = b.want(201, "POST", "/api/v1/enrollment-tokens", `{}`).text("secret")
		options.HubURL = w.url
		if err := run.Enroll(context.Background(), options, true); err != nil {
			t.Fatal(err)
		}
	}
	w.step(t, "ADM makes a token and hw agent enroll --force makes a new host and replaces the credentials", func(t *testing.T) {
		forced(t)
		if got := a.credentials(); got.HostID == old.HostID || got.AgentSecret == old.AgentSecret || got.Name != "app" {
			t.Fatal(got)
		}
	})
	w.step(t, "the running AG takes the new credentials, drops the old buffer and reports", func(t *testing.T) {
		a.reports(7 * time.Minute)
		last := a.wire.pushes()[len(a.wire.pushes())-1]
		if last.response.HostID != a.credentials().HostID || len(last.request.Samples) > 1 || a.warnings("buffer of the old host discarded") != 1 {
			t.Fatal(last.raw, len(last.request.Samples))
		}
	})
	w.step(t, "a name still in use gets -2, and ADM DELETE of the old row is 204 and audited", func(t *testing.T) {
		kept := a.credentials()
		forced(t)
		if got := a.credentials(); got.Name != "app-2" {
			t.Fatal(got.Name)
		}
		b.want(204, "DELETE", "/api/v1/hosts/"+kept.HostID, "")
		a.reports(time.Minute)
		a.stop()
		w.terminate()
		if got := w.database(false, "SELECT (SELECT count(*) FROM hosts), (SELECT count(*) FROM audit_events WHERE action = 'host.delete')"); got != "1|2" {
			t.Fatal(got)
		}
	})
}
