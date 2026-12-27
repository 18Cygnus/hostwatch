package hub

import (
	"context"
	"net/http"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

var paced = []string{
	"github.com/18cygnus/hostwatch/internal/alert.(*Engine).Run",
	"github.com/18cygnus/hostwatch/internal/api.(*Feed).run",
	"github.com/18cygnus/hostwatch/internal/hub.(*jobs).run",
}

type lockstep struct {
	*clock.Fake
	mu    sync.Mutex
	due   map[string]time.Duration
	armed chan struct{}
}

func (l *lockstep) After(d time.Duration) <-chan time.Time {
	caller, _, _, _ := runtime.Caller(1)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.due[runtime.FuncForPC(caller).Name()] = l.Elapsed() + d
	fire := l.Fake.After(d)
	select {
	case l.armed <- struct{}{}:
	default:
	}
	return fire
}

func (l *lockstep) waiting() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return !slices.ContainsFunc(paced, func(loop string) bool { return l.due[loop] <= l.Elapsed() })
}

func (l *lockstep) advance(t *testing.T, d time.Duration) {
	t.Helper()
	l.Advance(d)
	for hung := time.After(30 * time.Second); !l.waiting(); {
		select {
		case <-l.armed:
		case <-hung:
			t.Fatal("a loop of the hub did not come back to its timer")
		}
	}
}

func TestFR_METRIC_08_L8_TheWiredHubForecastsInTheBackgroundAndShowsIt(t *testing.T) {
	o, logs := options(t)
	fake := clock.NewFake(testkit.Epoch)
	timers := &lockstep{Fake: fake, due: map[string]time.Duration{}, armed: make(chan struct{}, 1)}
	o.Clock, o.Timers = fake, timers
	seedToken(t, o.Config.DataDir)
	db := openAt(t, o.Config.DataDir)
	statements(t, db.Hostwatch.Writer, "UPDATE enrollment_tokens SET expires_at = expires_at + 1000000000")
	db.Close()
	var held *sqlitex.DB
	r := boot(t, o, func(ctx context.Context, db *sqlitex.DB, o Options) (http.Handler, error) {
		held = db
		return wireHTTP(ctx, db, o)
	})
	await(t, r.url+"/healthz", http.StatusOK)
	admin := setUp(t, r, logs, r.url)
	stream := openStream(t, r, admin, "")
	stream.until(t, "event: hello", time.Second)
	status, enrolled := call(t, r.url+"/agent/v1/enroll", testToken, map[string]any{
		"protocol_version": 1, "agent_version": "0.1.0", "host": map[string]any{"hostname": "app", "cores": 1, "ram_total_bytes": 1},
	})
	if status != http.StatusCreated {
		t.Fatalf("%d %v", status, enrolled)
	}
	now := testkit.Epoch.Unix()
	statements(t, held.Metrics.Writer, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 360)
		INSERT INTO host_disks_1m (host_id, mount, ts, used_bytes, total_bytes)
		SELECT '`+enrolled["host_id"].(string)+`', '/', `+strconv.FormatInt(now, 10)+` - i * 60, 8000 - i * 10, 10000 FROM n`)
	beat := func() {
		t.Helper()
		used := 8000 + 10*int(fake.Now().Sub(testkit.Epoch)/time.Minute)
		push := pushOf(fake.Now(), 1)
		push["sent_at"] = fake.Now().UTC().Format(time.RFC3339)
		push["samples"] = []map[string]any{{"ts": fake.Now().UTC().Format(time.RFC3339), "disks": []map[string]any{{"mount": "/", "total_bytes": 10000, "used_bytes": used}}}}
		if status, answer := call(t, r.url+"/agent/v1/push", enrolled["agent_secret"].(string), push); status != http.StatusOK {
			t.Fatalf("%d %v\n%s", status, answer, logs)
		}
		timers.advance(t, 15*time.Second)
	}
	timers.advance(t, 0)
	for beats := 0; len(dump(t, held.Hostwatch.Reader, "SELECT id FROM incidents WHERE rule_kind = 'disk_forecast'")) != 1; beats++ {
		if beats == 40 {
			t.Fatalf("no incident from the forecast\n%s", logs)
		}
		beat()
	}
	got := send(t, r, "GET", "/api/v1/hosts", "", admin.header())
	if got.status != 200 || !strings.Contains(got.raw, `"full_in_seconds":`) || strings.Contains(got.raw, `"full_in_seconds":null`) {
		t.Fatal(got.status, got.raw)
	}
	beat()
	for late := time.After(20 * time.Second); ; {
		select {
		case line := <-stream.lines:
			if strings.Contains(line, `"full_in_seconds":`) && !strings.Contains(line, `"full_in_seconds":null`) {
				r.stop()
				if err := r.wait(t); err != nil {
					t.Fatal(err)
				}
				return
			}
		case <-late:
			t.Fatal("the stream never said when the disk is full")
		}
	}
}
