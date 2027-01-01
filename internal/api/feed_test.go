package api

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/httpx"
	"github.com/18cygnus/hostwatch/internal/ids"
	"github.com/18cygnus/hostwatch/internal/secrets"
	"github.com/18cygnus/hostwatch/internal/store/readmodel"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

type hubWorld struct {
	*world
	feed *Feed
	key  secrets.Key
	held *atomic.Value
}

func newHubWorld(t *testing.T) *hubWorld {
	t.Helper()
	w := newWorld(t, hubURL)
	key, err := secrets.Create(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(lockedWriter{w.logs, make(chan struct{}, 1)}, nil))
	feed := NewFeed(w.db, w.auth, w.clock, clock.RealTimers(), log)
	feed.observe, feed.keepalive = 10*time.Millisecond, time.Hour
	held := &atomic.Value{}
	held.Store("")
	handlers := HubHandlers(w.db, w.auth, key, testkit.Guard(), func() string { return held.Load().(string) }, func() bool { return false }, w.clock, log)
	for id, h := range AccountHandlers(w.auth, w.clock, log) {
		handlers[id] = h
	}
	handlers["getStream"] = httpx.Stream(context.Background(), feed)
	production := maps.Clone(classes)
	for name, class := range production {
		class.burst = 1 << 20
		classes[name] = class
	}
	w.handler = w.serve(log, handlers)
	maps.Copy(classes, production)
	return &hubWorld{w, feed, key, held}
}

func (w *hubWorld) metrics(t *testing.T, query string, args ...any) {
	t.Helper()
	err := w.db.Metrics.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
		_, err := tx.Exec(query, args...)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func (w *hubWorld) addHost(t *testing.T, name string) string {
	t.Helper()
	id := ids.New(ids.Host, w.clock.Now())
	w.exec(t, "INSERT INTO hosts (id, name, agent_secret_hash) VALUES (?, ?, ?)", id, name, fmt.Sprintf("%064x", []byte(name))[:64])
	return id
}

func (w *hubWorld) report(t *testing.T, host string, cpu float64) {
	t.Helper()
	now := w.clock.Now().Unix()
	w.metrics(t, `INSERT INTO host_presence (host_id, first_seen_at, last_seen_at, last_sample_ts) VALUES (?1, ?2, ?2, ?2)
		ON CONFLICT(host_id) DO UPDATE SET first_seen_at = coalesce(first_seen_at, ?2), last_seen_at = ?2, last_sample_ts = ?2`, host, now)
	w.metrics(t, `INSERT OR REPLACE INTO host_samples (host_id, ts, agent_ts, cpu_pct, mem_total_bytes, mem_available_bytes, disk_used_pct,
		disk_used_bytes, disk_total_bytes, disk_worst_mount) VALUES (?1, ?2, ?2, ?3, 1000, 250, 50, 5, 10, '/')`, host, now, cpu)
	w.metrics(t, "INSERT OR IGNORE INTO host_disks_1m (host_id, mount, ts, used_bytes, total_bytes) VALUES (?1, '/', ?2 - ?2 % 60, 5, 10)", host, now)
}

type sse struct {
	id, event, data, retry string
}

type reader struct {
	res    *http.Response
	frames chan sse
	stop   context.CancelFunc
}

func subscribe(t *testing.T, client *http.Client, url string, as cred, lastID string) *reader {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, "GET", url+"/api/v1/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	if as.cookie != "" {
		req.AddCookie(&http.Cookie{Name: "hw_session", Value: as.cookie})
	}
	if as.bearer != "" {
		req.Header.Set("Authorization", "Bearer "+as.bearer)
	}
	if lastID != "" {
		req.Header.Set("Last-Event-ID", lastID)
	}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	r := &reader{res: res, frames: make(chan sse, 4096), stop: cancel}
	t.Cleanup(r.close)
	if res.StatusCode != 200 {
		close(r.frames)
		return r
	}
	go scan(res.Body, r.frames)
	return r
}

func scan(body io.Reader, out chan<- sse) {
	defer close(out)
	lines := bufio.NewScanner(body)
	lines.Buffer(nil, 1<<20)
	var frame sse
	for lines.Scan() {
		name, value, _ := strings.Cut(lines.Text(), ": ")
		switch {
		case lines.Text() == "":
			if frame != (sse{}) {
				out <- frame
			}
			frame = sse{}
		case lines.Text() == ":keepalive":
			frame.event = ":keepalive"
		case name == "id":
			frame.id = value
		case name == "event":
			frame.event = value
		case name == "data":
			frame.data = value
		case name == "retry":
			frame.retry = value
		}
	}
}

func (r *reader) close() {
	r.stop()
	r.res.Body.Close()
}

func (r *reader) next(t *testing.T) sse {
	t.Helper()
	select {
	case frame, ok := <-r.frames:
		if !ok {
			t.Fatal("the stream ended")
		}
		return frame
	case <-time.After(5 * time.Second):
		t.Fatal("no frame within 5 s")
		return sse{}
	}
}

func (r *reader) opened(t *testing.T) (hello sse) {
	t.Helper()
	if first := r.next(t); first != (sse{retry: "1000"}) {
		t.Fatalf("the stream starts with %+v, want retry: 1000", first)
	}
	if hello = r.next(t); hello.event != "hello" {
		t.Fatalf("got %+v, want hello", hello)
	}
	return hello
}

func (r *reader) ends(t *testing.T) (rest []sse) {
	t.Helper()
	for {
		select {
		case frame, ok := <-r.frames:
			if !ok {
				return rest
			}
			rest = append(rest, frame)
		case <-time.After(5 * time.Second):
			t.Fatal("the stream did not end")
		}
	}
}

func (w *hubWorld) listen(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewUnstartedServer(w.handler)
	srv.Start()
	t.Cleanup(func() {
		srv.CloseClientConnections()
		srv.Close()
	})
	return srv
}

func (w *hubWorld) start(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	run, err := w.feed.Start(ctx)
	if err != nil {
		t.Fatal(err)
	}
	go run()
}

func payload(t *testing.T, frame sse) (out map[string]any) {
	t.Helper()
	if err := json.Unmarshal([]byte(frame.data), &out); err != nil {
		t.Fatal(frame, err)
	}
	return out
}

func eventID(t *testing.T, id string) int64 {
	t.Helper()
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		t.Fatalf("event id %q: %v", id, err)
	}
	return n
}

func matches(t *testing.T, name, data string) {
	t.Helper()
	events := contract.Paths.Value("/api/v1/stream").Get.Extensions["x-hw-events"].(map[string]any)
	ref, ok := events[name].(map[string]any)["$ref"].(string)
	if !ok {
		t.Fatal(name, events[name])
	}
	var value any
	if err := json.Unmarshal([]byte(data), &value); err != nil {
		t.Fatal(err)
	}
	schema := contract.Components.Schemas[ref[strings.LastIndex(ref, "/")+1:]].Value
	if err := schema.VisitJSON(value); err != nil {
		t.Errorf("%s breaks the contract: %s: %v", name, data, err)
	}
	if extra := testkit.Unwritten(value, schema); len(extra) > 0 {
		t.Errorf("%s: fields the contract does not name %q: %s", name, extra, data)
	}
}

func TestAC_API_19_FR_HUB_07_1_3_H5_05_TwoStreamsGetTheSameEventWithin2s(t *testing.T) {
	w := newHubWorld(t)
	admin, viewer := w.people(t)
	srv := w.listen(t)
	a, b := subscribe(t, srv.Client(), srv.URL, admin, ""), subscribe(t, srv.Client(), srv.URL, viewer, "")
	hello := a.opened(t)
	matches(t, "hello", hello.data)
	b.opened(t)
	if a.res.Header.Get("Content-Type") != "text/event-stream" || a.res.Header.Get("Cache-Control") != "no-store" {
		t.Error(a.res.Header)
	}
	change := map[string]any{"incident_id": ids.New(ids.Incident, w.clock.Now()), "change": "opened", "status": "open", "severity": "crit"}
	sent := time.Now()
	w.feed.Publish("incident.changed", change)
	first, second := a.next(t), b.next(t)
	if time.Since(sent) > 2*time.Second || first != second || first.event != "incident.changed" || eventID(t, first.id) <= eventID(t, hello.id) {
		t.Fatal(time.Since(sent), first, second)
	}
	matches(t, first.event, first.data)
}

func TestFR_HUB_07_H5_05_HostEventsFollowCommittedStateAndCarryNoSecret(t *testing.T) {
	w := newHubWorld(t)
	_, viewer := w.people(t)
	w.exec(t, "UPDATE alert_rules SET enabled = 0 WHERE urgency = 'wake'")
	w.start(t)
	srv := w.listen(t)
	r := subscribe(t, srv.Client(), srv.URL, viewer, "")
	r.opened(t)

	id := w.addHost(t, "edge-sg-02")
	created := r.next(t)
	matches(t, created.event, created.data)
	if got := payload(t, created); created.event != "host.created" || got["host_id"] != id || got["name"] != "edge-sg-02" || got["status"] != "pending" {
		t.Fatal(created)
	}

	w.exec(t, "UPDATE hosts SET paused_at = 1 WHERE id = ?", id)
	paused := r.next(t)
	matches(t, paused.event, paused.data)
	if got := payload(t, paused); paused.event != "host.updated" || got["status"] != "paused" || got["latest"] != nil || got["presence_state"] != "never_seen" ||
		got["edited"] != true {
		t.Fatal(paused)
	}
	w.exec(t, "UPDATE hosts SET paused_at = NULL WHERE id = ?", id)
	if got := payload(t, r.next(t)); got["status"] != "pending" || got["status_reason"] != "Waiting for first heartbeat" {
		t.Fatal(got)
	}

	w.report(t, id, 12.5)
	updated := r.next(t)
	matches(t, updated.event, updated.data)
	got := payload(t, updated)
	latest := got["latest"].(map[string]any)
	if _, edited := got["edited"]; edited {
		t.Fatal("a report is not an edit: ", updated)
	}
	if updated.event != "host.updated" || got["status"] != "ok" || got["status_reason"] != nil || got["presence_state"] != "online" ||
		latest["cpu_pct"] != 12.5 || latest["mem_used_pct"] != 75.0 || len(latest["disks"].([]any)) != 1 {
		t.Fatal(updated)
	}
	if _, sent := latest["disks"].([]any)[0].(map[string]any)["free_bytes"]; sent {
		t.Fatal("total minus used is not free space, some blocks are reserved: ", updated.data)
	}
	for _, secret := range []string{"secret", "hash", "token", fmt.Sprintf("%064x", []byte("edge-sg-02"))[:64]} {
		if strings.Contains(created.data+updated.data, secret) {
			t.Error("a secret is in an event: ", secret)
		}
	}

	w.clock.Advance(time.Minute)
	gone := r.next(t)
	matches(t, gone.event, gone.data)
	if got := payload(t, gone); got["status"] != "crit" || got["presence_state"] != "offline" || !strings.HasPrefix(got["status_reason"].(string), "No heartbeat since ") {
		t.Fatal("a host that only ran out of time did not change: ", gone)
	}

	w.exec(t, "DELETE FROM hosts WHERE id = ?", id)
	deleted := r.next(t)
	matches(t, deleted.event, deleted.data)
	if deleted.event != "host.deleted" || payload(t, deleted)["host_id"] != id {
		t.Fatal(deleted)
	}
}

func TestFR_HUB_07_H5_06_NothingIsSentBeforeACommitAndAFailedCommitSendsNothing(t *testing.T) {
	w := newHubWorld(t)
	w.exec(t, "UPDATE alert_rules SET enabled = 0 WHERE urgency = 'wake'")
	ctx := context.Background()
	before, _, err := w.feed.look(ctx, observed{})
	if err != nil {
		t.Fatal(err)
	}
	seen := func() (names []string) {
		_, events, err := w.feed.look(ctx, before)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range events {
			names = append(names, e.name)
		}
		return names
	}
	insert := func(tx *sqlitex.Tx) error {
		_, err := tx.Exec("INSERT INTO hosts (id, name, agent_secret_hash) VALUES (?, 'a', ?)", ids.New(ids.Host, w.clock.Now()), strings.Repeat("a", 64))
		return err
	}
	rolled := errors.New("rolled back")
	if err := w.db.Hostwatch.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		if err := insert(tx); err != nil {
			return err
		}
		if got := seen(); got != nil {
			t.Error("an open transaction already made events: ", got)
		}
		return rolled
	}); !errors.Is(err, rolled) {
		t.Fatal(err)
	}
	if got := seen(); got != nil {
		t.Fatal("a rolled back write made events: ", got)
	}
	if err := w.db.Hostwatch.Writer.Do(ctx, insert); err != nil {
		t.Fatal(err)
	}
	if got := seen(); !slices.Equal(got, []string{"host.created"}) {
		t.Fatal(got)
	}
}

func TestFR_HUB_07_H5_06_AHostIsUpdatedAtMostOncePerObservation(t *testing.T) {
	w := newHubWorld(t)
	id := w.addHost(t, "a")
	w.report(t, id, 1)
	before, _, err := w.feed.look(context.Background(), observed{})
	if err != nil {
		t.Fatal(err)
	}
	for cpu := range 5 {
		w.clock.Advance(time.Second)
		w.report(t, id, float64(cpu))
	}
	now, events, err := w.feed.look(context.Background(), before)
	if err != nil || len(events) != 1 || events[0].name != "host.updated" {
		t.Fatal(events, err)
	}
	if _, events, _ = w.feed.look(context.Background(), now); len(events) != 0 {
		t.Fatal("an unchanged host was sent again: ", events)
	}
	if observeEvery != 2*time.Second {
		t.Fatal("host.updated is coalesced over 2 s (03 section 8.1)")
	}
}

func (w *hubWorld) publish(n int) {
	for i := range n {
		w.feed.Publish("check.updated", map[string]any{"n": i})
	}
}

func TestFR_HUB_07_2_6_H5_02_LastEventIDReplaysWithoutGapOrResyncs(t *testing.T) {
	w := newHubWorld(t)
	admin, _ := w.people(t)
	srv := w.listen(t)
	open := func(last string) *reader { return subscribe(t, srv.Client(), srv.URL, admin, last) }

	r := open("")
	start := r.opened(t).id
	w.publish(3)
	first := r.next(t)
	second, third := r.next(t), r.next(t)
	r.close()

	again := open(first.id)
	if hello := again.opened(t); hello.id != first.id {
		t.Fatal(hello)
	}
	if got := []sse{again.next(t), again.next(t)}; got[0] != second || got[1] != third {
		t.Fatal(got)
	}
	again.close()

	wantResync := func(name, last, reason string) {
		t.Helper()
		r := open(last)
		defer r.close()
		if hello := r.opened(t); hello.id != "0" {
			t.Fatal(name, "a client cut here would think it is current: ", hello)
		}
		got := r.next(t)
		matches(t, "resync", got.data)
		if got.event != "resync" || got.id != third.id || payload(t, got)["reason"] != reason {
			t.Fatal(name, got)
		}
	}
	wantResync("before the restart", fmt.Sprint(eventID(t, start)-1), "server_restart")
	wantResync("never sent", fmt.Sprint(eventID(t, third.id)+1), "replay_unavailable")
	wantResync("not a number", "12abc", "replay_unavailable")
	wantResync("lost cut hello", "0", "server_restart")

	quiet := open(third.id)
	quiet.opened(t)
	quiet.close()

	w.clock.Advance(121 * time.Second)
	wantResync("older than 120 s", first.id, "replay_unavailable")
	if got := open(third.id); got.opened(t).id != third.id {
		t.Fatal("nothing was missed, so there is nothing to resync")
	}

	w.publish(ringSize + 1)
	if n := len(w.feed.ring); n != ringSize {
		t.Fatal("the ring holds ", n)
	}
	r = open("")
	r.opened(t)
	wantLast := w.feed.ring[len(w.feed.ring)-1].id
	over := open(third.id)
	over.opened(t)
	if got := over.next(t); got.event != "resync" || eventID(t, got.id) != wantLast {
		t.Fatal("more than 500 events were missed: ", got)
	}
	edge := open(fmt.Sprint(wantLast - ringSize))
	edge.opened(t)
	for i := range ringSize {
		if got := edge.next(t); eventID(t, got.id) != wantLast-ringSize+int64(i)+1 {
			t.Fatal(i, got)
		}
	}
}

func TestFR_HUB_07_6_H5_03_CutConnectionsLoseNoEvent(t *testing.T) {
	w := newHubWorld(t)
	admin, _ := w.people(t)
	srv := w.listen(t)
	const total = 400
	r := subscribe(t, srv.Client(), srv.URL, admin, "")
	last := r.opened(t).id
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range total {
			w.feed.Publish("check.updated", map[string]any{"n": i})
			time.Sleep(time.Millisecond)
		}
	}()
	seen, cuts := []float64{}, 0
	cut, overall := time.After(20*time.Millisecond), time.After(20*time.Second)
	for len(seen) < total {
		select {
		case <-cut:
			srv.CloseClientConnections()
			cut = time.After(20 * time.Millisecond)
		case frame, ok := <-r.frames:
			switch {
			case !ok:
				cuts++
				r = subscribe(t, srv.Client(), srv.URL, admin, last)
			case frame.event == "resync":
				t.Fatal("resync inside the ring: ", frame)
			case frame.event == "check.updated":
				last = frame.id
				seen = append(seen, payload(t, frame)["n"].(float64))
			case frame.id != "":
				last = frame.id
			}
		case <-overall:
			t.Fatal("stuck after ", len(seen), " with last ", last, " and ", cuts, " cuts")
		}
	}
	<-done
	for i, n := range seen {
		if n != float64(i) {
			t.Fatal("gap or repeat at ", i, seen[max(0, i-3):i+1])
		}
	}
	if cuts < 3 {
		t.Fatal("only ", cuts, " cuts")
	}
}

func TestFR_HUB_07_H5_04_RevokedDemotedAndDisabledStreamsGetByeAndNothingElse(t *testing.T) {
	for name, revoke := range map[string]func(w *hubWorld, t *testing.T, c cred){
		"session revoked": func(w *hubWorld, t *testing.T, c cred) { w.exec(t, "UPDATE sessions SET revoked_at = 1") },
		"role lowered": func(w *hubWorld, t *testing.T, c cred) {
			w.exec(t, "UPDATE users SET role = 'viewer' WHERE email = 'ada@example.test'")
		},
		"user disabled": func(w *hubWorld, t *testing.T, c cred) {
			w.exec(t, "UPDATE users SET disabled_at = 1 WHERE email = 'ada@example.test'")
		},
		"token revoked": func(w *hubWorld, t *testing.T, c cred) { w.exec(t, "UPDATE api_tokens SET revoked_at = 1") },
		"session expired": func(w *hubWorld, t *testing.T, c cred) {
			w.clock.Advance(31 * 24 * time.Hour)
		},
		"token expired": func(w *hubWorld, t *testing.T, c cred) { w.exec(t, "UPDATE api_tokens SET expires_at = 1") },
		"token of a disabled user": func(w *hubWorld, t *testing.T, c cred) {
			w.exec(t, "UPDATE users SET disabled_at = 1 WHERE email = 'ada@example.test'")
		},
		"token of a demoted user": func(w *hubWorld, t *testing.T, c cred) {
			w.exec(t, "UPDATE users SET role = 'viewer' WHERE email = 'ada@example.test'")
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newHubWorld(t)
			admin, _ := w.people(t)
			w.addUser(t, "root@example.test", "admin")
			as := admin
			if strings.HasPrefix(name, "token") {
				as = w.tokenFor(t, admin, "read")
			}
			if name == "session expired" {
				w.feed.keepalive = 20 * time.Millisecond
			}
			w.start(t)
			srv := w.listen(t)
			r := subscribe(t, srv.Client(), srv.URL, as, "")
			r.opened(t)
			w.publish(1)
			for r.next(t).event != "check.updated" {
			}
			revoke(w, t, as)
			w.publish(1)
			var rest []string
			for _, frame := range r.ends(t) {
				if frame.event != ":keepalive" {
					rest = append(rest, frame.event)
				}
			}
			if !slices.Equal(rest, []string{"bye"}) {
				t.Fatal("after the change: ", rest)
			}
		})
	}
}

func TestFR_HUB_07_H5_04_NoEventFollowsAnExpiry(t *testing.T) {
	for name, expire := range map[string]string{
		"session ends": "UPDATE sessions SET expires_at = ?1 + 5",
		"session idle": "UPDATE sessions SET last_seen_at = ?1 + 5 - (SELECT session_idle_hours FROM hub_settings) * 3600",
		"token ends":   "UPDATE api_tokens SET expires_at = ?1 + 5",
	} {
		t.Run(name, func(t *testing.T) {
			w := newHubWorld(t)
			as, _ := w.people(t)
			if name == "token ends" {
				as = w.tokenFor(t, as, "read")
			}
			srv := w.listen(t)
			r := subscribe(t, srv.Client(), srv.URL, as, "")
			r.opened(t)
			w.exec(t, expire, w.clock.Now().Unix())
			w.clock.Advance(4 * time.Second)
			w.publish(1)
			if got := r.next(t); got.event != "check.updated" {
				t.Fatal(got)
			}
			w.clock.Advance(time.Second)
			w.publish(1)
			if got := r.next(t); got.event != "bye" {
				t.Fatal("after the expiry: ", got)
			}
		})
	}
}

func TestFR_HUB_07_H5_04_OtherWritesKeepTheStreamOpen(t *testing.T) {
	w := newHubWorld(t)
	admin, _ := w.people(t)
	w.start(t)
	srv := w.listen(t)
	r := subscribe(t, srv.Client(), srv.URL, admin, "")
	r.opened(t)
	w.exec(t, "UPDATE hub_settings SET on_call_label = 'x'")
	time.Sleep(50 * time.Millisecond)
	w.publish(1)
	if got := r.next(t); got.event != "check.updated" {
		t.Fatal(got)
	}
}

func TestFR_UI_03_FR_HUB_07_2_AKeepaliveComesWhenNothingHappens(t *testing.T) {
	w := newHubWorld(t)
	admin, _ := w.people(t)
	w.feed.keepalive = 20 * time.Millisecond
	srv := w.listen(t)
	r := subscribe(t, srv.Client(), srv.URL, admin, "")
	r.opened(t)
	for range 3 {
		if got := r.next(t); got.event != ":keepalive" {
			t.Fatal(got)
		}
	}
	if keepaliveEvery != 15*time.Second {
		t.Fatal(keepaliveEvery)
	}
}

func TestFR_HUB_07_H5_01_TenStreamsPerPrincipal(t *testing.T) {
	w := newHubWorld(t)
	admin, viewer := w.people(t)
	srv := w.listen(t)
	var open []*reader
	for range streamsPerOwner {
		open = append(open, subscribe(t, srv.Client(), srv.URL, admin, ""))
	}
	for _, r := range open {
		r.opened(t)
	}
	if r := subscribe(t, srv.Client(), srv.URL, admin, ""); r.res.StatusCode != 429 {
		t.Fatal(r.res.Status)
	}
	subscribe(t, srv.Client(), srv.URL, viewer, "").opened(t)
	open[0].close()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if r := subscribe(t, srv.Client(), srv.URL, admin, ""); r.res.StatusCode == 200 {
			break
		} else if time.Now().After(end) {
			t.Fatal("a closed stream still counts")
		}
	}
}

func TestFR_HUB_07_H5_01_FiftyStreamsAndOneThatStopsReading(t *testing.T) {
	w := newHubWorld(t)
	var people []cred
	for i := range 5 {
		email := fmt.Sprintf("u%d@example.test", i)
		w.addUser(t, email, "viewer")
		people = append(people, w.sessionFor(t, email, "viewer"))
	}
	var hosts []string
	for i := range 30 {
		hosts = append(hosts, w.addHost(t, fmt.Sprintf("host-%02d", i)))
	}
	w.start(t)
	srv := w.listen(t)
	before := runtime.NumGoroutine()

	stuck, err := net.Dial("tcp", strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer stuck.Close()
	stuck.(*net.TCPConn).SetReadBuffer(1 << 10)
	fmt.Fprintf(stuck, "GET /api/v1/stream HTTP/1.1\r\nHost: hub.example.test\r\nCookie: hw_session=%s\r\n\r\n", people[0].cookie)

	var readers []*reader
	for i := range 49 {
		readers = append(readers, subscribe(t, srv.Client(), srv.URL, people[(i+1)%5], ""))
	}
	for _, r := range readers {
		r.opened(t)
	}
	for _, id := range hosts {
		w.report(t, id, 1)
	}
	filler := strings.Repeat("x", 16<<10)
	var wait sync.WaitGroup
	slowest := make([]time.Duration, len(readers))
	start := time.Now()
	for i, r := range readers {
		wait.Go(func() {
			updated, checks := map[string]bool{}, 0
			for len(updated) < len(hosts) || checks < 400 {
				select {
				case frame, ok := <-r.frames:
					switch {
					case !ok:
						t.Error("reader ", i, " was cut")
						return
					case frame.event == "host.updated":
						updated[payload(t, frame)["host_id"].(string)] = true
					case frame.event == "check.updated":
						checks++
					}
				case <-time.After(5 * time.Second):
					t.Error("reader ", i, " waited 5 s with ", len(updated), " hosts and ", checks, " events")
					return
				}
			}
			slowest[i] = time.Since(start)
		})
	}
	for i := range 400 {
		w.feed.Publish("check.updated", map[string]any{"n": i, "filler": filler})
		if i%20 == 19 {
			time.Sleep(20 * time.Millisecond)
		}
	}
	wait.Wait()
	if worst := slices.Max(slowest); worst > 8*time.Second {
		t.Fatal("a reader that stopped delayed the others: ", worst)
	}
	if len(w.feed.ring) > ringSize {
		t.Fatal(len(w.feed.ring))
	}
	for _, r := range readers {
		r.close()
	}
	for end := time.Now().Add(writeLimit + 5*time.Second); ; time.Sleep(100 * time.Millisecond) {
		w.feed.mu.Lock()
		open := len(w.feed.open)
		w.feed.mu.Unlock()
		srv.Client().CloseIdleConnections()
		if open == 0 && runtime.NumGoroutine() <= before+2 {
			break
		}
		if time.Now().After(end) {
			t.Fatal(open, " owners still hold streams; goroutines ", runtime.NumGoroutine(), ", before ", before)
		}
	}
}

type tap struct {
	header   http.Header
	onWrite  func(written string)
	mu       sync.Mutex
	out      strings.Builder
	deadline time.Time
}

func (p *tap) Header() http.Header { return p.header }
func (p *tap) WriteHeader(int)     {}
func (p *tap) Flush()              {}

func (p *tap) Write(data []byte) (int, error) {
	p.mu.Lock()
	p.out.Write(data)
	p.mu.Unlock()
	if p.onWrite != nil {
		p.onWrite(string(data))
	}
	return len(data), nil
}

func (p *tap) SetWriteDeadline(at time.Time) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.deadline = at
	return nil
}

func (p *tap) text() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.out.String()
}

func (p *tap) events() (out []sse) {
	frames := make(chan sse, 4096)
	scan(strings.NewReader(p.text()), frames)
	for frame := range frames {
		if frame.event != "" && frame.event != "hello" && frame.event != ":keepalive" {
			out = append(out, frame)
		}
	}
	return out
}

func (w *hubWorld) direct(t *testing.T, as cred, lastID string, p *tap) (stop context.CancelFunc, done chan struct{}) {
	t.Helper()
	principal, err := w.auth.Session(t.Context(), as.cookie)
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.WithValue(t.Context(), principalKey{}, principal))
	t.Cleanup(stop)
	p.header = http.Header{}
	done = make(chan struct{})
	go func() {
		defer close(done)
		req := httptest.NewRequestWithContext(ctx, "GET", "/api/v1/stream", nil)
		req.Header.Set("Last-Event-ID", lastID)
		w.feed.ServeHTTP(p, req)
	}()
	return stop, done
}

func ended(t *testing.T, done chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the handler did not return")
	}
}

func TestFR_HUB_07_H5_04_NoQueuedEventFollowsARevocationOrAShutdown(t *testing.T) {
	for name, c := range map[string]struct {
		act  func(w *hubWorld, t *testing.T, stop context.CancelFunc)
		byes int
	}{
		"revoked": {func(w *hubWorld, t *testing.T, _ context.CancelFunc) { w.exec(t, "UPDATE sessions SET revoked_at = 1") }, 1},
		"stopped": {func(_ *hubWorld, _ *testing.T, stop context.CancelFunc) { stop() }, 0},
	} {
		t.Run(name, func(t *testing.T) {
			w := newHubWorld(t)
			admin, _ := w.people(t)
			from := fmt.Sprint(w.feed.last)
			w.publish(50)
			var stop context.CancelFunc
			var done chan struct{}
			ready, sent := make(chan struct{}), 0
			p := &tap{onWrite: func(written string) {
				<-ready
				if strings.Contains(written, "event: check.updated") {
					if sent++; sent == 10 {
						c.act(w, t, stop)
					}
				}
			}}
			stop, done = w.direct(t, admin, from, p)
			close(ready)
			ended(t, done)
			got := p.events()
			if len(got) != 10+c.byes {
				t.Fatal(len(got), " events, want ", 10+c.byes)
			}
			if c.byes == 1 && (got[10].event != "bye" || got[10].id != got[9].id) {
				t.Fatal(got[10], " after ", got[9])
			}
		})
	}
}

type checkClock struct {
	clock.Clock
	feed   *Feed
	during func()
}

func (c *checkClock) Now() time.Time {
	if act := c.during; act != nil && c.feed.mu.TryLock() {
		c.feed.mu.Unlock()
		c.during = nil
		act()
	}
	return c.Clock.Now()
}

func TestFR_HUB_07_H5_04_ARevocationDuringACheckHoldsBackTheNextEvent(t *testing.T) {
	w := newHubWorld(t)
	admin, _ := w.people(t)
	from := fmt.Sprint(w.feed.last)
	w.publish(1)
	c := &checkClock{Clock: w.clock, feed: w.feed}
	w.feed.clock = c
	p := &tap{onWrite: func(written string) {
		if strings.Contains(written, "event: check.updated") {
			c.during = func() {
				w.exec(t, "UPDATE sessions SET revoked_at = 1")
				w.publish(1)
			}
		}
	}}
	_, done := w.direct(t, admin, from, p)
	ended(t, done)
	if got := p.events(); len(got) != 2 || got[0].event != "check.updated" || got[1].event != "bye" {
		t.Fatal(got)
	}
}

func TestFR_HUB_07_6_H5_02_AStreamThatFallsBehindTheRingIsToldToResync(t *testing.T) {
	w := newHubWorld(t)
	admin, _ := w.people(t)
	from := fmt.Sprint(w.feed.last)
	w.publish(1)
	var stop context.CancelFunc
	ready := make(chan struct{})
	p := &tap{onWrite: func(written string) {
		<-ready
		switch {
		case strings.Contains(written, "event: check.updated"):
			w.publish(ringSize + 1)
		case strings.Contains(written, "event: resync"):
			stop()
		}
	}}
	var done chan struct{}
	stop, done = w.direct(t, admin, from, p)
	close(ready)
	ended(t, done)
	got := p.events()
	if len(got) != 2 || got[1].event != "resync" || got[1].id != fmt.Sprint(w.feed.last) || payload(t, got[1])["reason"] != "buffer_overflow" {
		t.Fatal(got)
	}
}

func TestFR_HUB_07_H5_04_AnUnreadableDatabaseClosesTheStreamWithoutBye(t *testing.T) {
	w := newHubWorld(t)
	admin, _ := w.people(t)
	from := fmt.Sprint(w.feed.last)
	w.publish(1)
	ready := make(chan struct{})
	p := &tap{onWrite: func(written string) {
		<-ready
		if strings.Contains(written, "event: check.updated") {
			w.exec(t, "ALTER TABLE sessions RENAME TO gone")
			w.publish(1)
		}
	}}
	_, done := w.direct(t, admin, from, p)
	close(ready)
	ended(t, done)
	if got := p.events(); len(got) != 1 || got[0].event != "check.updated" {
		t.Fatal("bye means the session was revoked: ", got)
	}
}

func TestFR_HUB_07_TheClosingChunkHasAFreshWriteDeadline(t *testing.T) {
	w := newHubWorld(t)
	admin, _ := w.people(t)
	p := &tap{}
	stop, done := w.direct(t, admin, "", p)
	for end := time.Now().Add(5 * time.Second); p.text() == ""; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("no hello")
		}
	}
	time.Sleep(50 * time.Millisecond)
	stopped := time.Now()
	stop()
	ended(t, done)
	if p.deadline.Before(stopped.Add(writeLimit)) {
		t.Fatal("an idle stream would end with a truncated body: ", p.deadline.Sub(stopped))
	}
}

func TestFR_HUB_07_HeadReturnsAtOnceAndLeavesTheConnectionUsable(t *testing.T) {
	w := newHubWorld(t)
	_, viewer := w.people(t)
	srv := w.listen(t)
	conn, err := net.Dial("tcp", strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	in := bufio.NewReader(conn)
	ask := func(method, path string) *http.Response {
		t.Helper()
		fmt.Fprintf(conn, "%s %s HTTP/1.1\r\nHost: hub.example.test\r\nCookie: hw_session=%s\r\n\r\n", method, path, viewer.cookie)
		res, err := http.ReadResponse(in, &http.Request{Method: method})
		if err != nil {
			t.Fatal(method, " ", path, ": ", err)
		}
		io.Copy(io.Discard, res.Body)
		res.Body.Close()
		return res
	}
	if res := ask("HEAD", "/api/v1/stream"); res.StatusCode != 200 || res.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatal(res.Status, res.Header)
	}
	if res := ask("GET", "/api/v1/me"); res.StatusCode != 200 {
		t.Fatal(res.Status)
	}
	w.feed.mu.Lock()
	defer w.feed.mu.Unlock()
	if len(w.feed.open) != 0 {
		t.Fatal("HEAD holds a stream: ", w.feed.open)
	}
}

type lockedText struct {
	mu   sync.Mutex
	text strings.Builder
}

func (l *lockedText) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.Write(p)
}

func (l *lockedText) count(part string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Count(l.text.String(), part)
}

func TestFR_HUB_07_H5_06_FailedReadsWarnOnceAMinuteAndLoseNoChange(t *testing.T) {
	w := newHubWorld(t)
	logs := &lockedText{}
	w.feed.log = slog.New(slog.NewTextHandler(logs, nil))
	w.addHost(t, "before")
	w.start(t)
	from := w.feed.first
	w.exec(t, "ALTER TABLE incidents RENAME TO gone")
	w.addHost(t, "during")
	const warning = `level=WARN msg="live updates were not read"`
	until := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("never ", what)
			}
		}
	}
	until("warned", func() bool { return logs.count(warning) == 1 })
	time.Sleep(100 * time.Millisecond)
	if n := logs.count(warning); n != 1 {
		t.Fatal(n, " warnings within a minute")
	}
	w.clock.Advance(time.Minute)
	until("warned again", func() bool { return logs.count(warning) == 2 })
	w.exec(t, "ALTER TABLE gone RENAME TO incidents")
	created := func() (names []string) {
		for cursor := from; ; {
			next, lost, _ := w.feed.after(cursor)
			if lost || next.data == nil {
				return names
			}
			cursor = next.id
			if _, data, ok := strings.Cut(string(next.data), "event: host.created\ndata: "); ok {
				names = append(names, data)
			}
		}
	}
	until("sent the host", func() bool { return len(created()) > 0 })
	time.Sleep(50 * time.Millisecond)
	if got := created(); len(got) != 1 || !strings.Contains(got[0], `"name":"during"`) {
		t.Fatal(got)
	}
}

func (w *hubWorld) updates(t *testing.T, before observed) (observed, map[string]hostUpdated) {
	t.Helper()
	now, events, err := w.feed.look(context.Background(), before)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]hostUpdated{}
	for _, e := range events {
		if updated, ok := e.data.(hostUpdated); ok {
			out[updated.HostID] = updated
		} else {
			t.Fatal("unexpected ", e.name)
		}
	}
	return now, out
}

func TestFR_HUB_07_H5_05_LatestBecomesNullWithAgeAsInGETHosts(t *testing.T) {
	w := newHubWorld(t)
	id := w.addHost(t, "a")
	w.report(t, id, 1)
	before, _, err := w.feed.look(context.Background(), observed{})
	if err != nil {
		t.Fatal(err)
	}
	stillHeard := func() { w.metrics(t, "UPDATE host_presence SET last_seen_at = ?", w.clock.Now().Unix()) }
	w.clock.Advance(10 * time.Minute)
	stillHeard()
	before, got := w.updates(t, before)
	if len(got) != 0 {
		t.Fatal("a sample 10 minutes old is still latest: ", got)
	}
	w.clock.Advance(time.Second)
	stillHeard()
	_, got = w.updates(t, before)
	if u := got[id]; len(got) != 1 || u.Latest != nil || u.Status != readmodel.StatusOK || u.Presence != readmodel.Online || u.Edited {
		t.Fatalf("a host whose pushes are refused keeps showing old numbers: %+v", got)
	}
}

func TestFR_HUB_07_EditedMarksHostsWhoseDataChanged(t *testing.T) {
	w := newHubWorld(t)
	a, b, c := w.addHost(t, "a"), w.addHost(t, "b"), w.addHost(t, "c")
	group, tag := ids.New(ids.Group, w.clock.Now()), ids.New(ids.Tag, w.clock.Now())
	w.exec(t, "INSERT INTO groups (id, name) VALUES (?, 'Edge')", group)
	w.exec(t, "INSERT INTO tags (id, name) VALUES (?, 'db')", tag)
	w.exec(t, "UPDATE hosts SET group_id = ? WHERE id IN (?, ?)", group, a, b)
	w.exec(t, "INSERT INTO host_tags (host_id, tag_id) VALUES (?, ?)", c, tag)
	w.report(t, a, 1)
	before, _, err := w.feed.look(context.Background(), observed{})
	if err != nil {
		t.Fatal(err)
	}
	marks := func(change string, hosts []string, args ...any) {
		t.Helper()
		w.exec(t, change, args...)
		now, got := w.updates(t, before)
		before = now
		var marked []string
		for id, u := range got {
			if !u.Edited {
				t.Error(change, ": not marked edited")
			}
			marked = append(marked, id)
		}
		slices.Sort(marked)
		slices.Sort(hosts)
		if !slices.Equal(marked, hosts) {
			t.Error(change, ": marked ", marked, ", want ", hosts)
		}
	}
	for _, column := range []string{"name", "role", "provider", "region", "address", "notes"} {
		marks("UPDATE hosts SET "+column+" = 'x' WHERE id = ?", []string{b}, b)
	}
	marks("UPDATE groups SET name = 'Core' WHERE id = ?", []string{a, b}, group)
	marks("UPDATE tags SET name = 'sql' WHERE id = ?", []string{c}, tag)
	marks("INSERT INTO host_tags (host_id, tag_id) VALUES (?, ?)", []string{b}, b, tag)
	marks("DELETE FROM tags WHERE id = ?", []string{b, c}, tag)
	marks("INSERT INTO groups (id, name) VALUES (?, 'Empty')", nil, ids.New(ids.Group, w.clock.Now()))
	marks("UPDATE hosts SET updated_at = updated_at + 1", nil)

	w.clock.Advance(15 * time.Second)
	w.report(t, a, 2)
	w.metrics(t, "UPDATE host_presence SET clock_skew_ms = 7")
	if _, got := w.updates(t, before); len(got) != 1 || got[a].Edited || got[a].Latest == nil {
		t.Fatalf("a report is not an edit: %+v", got)
	}
}

func TestFR_HUB_07_V3_StatusChangedAndByeAreInTheContract(t *testing.T) {
	w := newHubWorld(t)
	admin, _ := w.people(t)
	w.start(t)
	srv := w.listen(t)
	r := subscribe(t, srv.Client(), srv.URL, admin, "")
	r.opened(t)
	want := func(event string) {
		t.Helper()
		got := r.next(t)
		if got.event != event {
			t.Fatal(got, ", want ", event)
		}
		matches(t, got.event, got.data)
	}
	w.exec(t, "UPDATE hub_settings SET public_url = 'http://hub.example.test', max_hosts = 0 + 1")
	w.exec(t, "UPDATE backup_settings SET s3_needs_reentry = 1")
	want("hub.status_changed")
	w.exec(t, "UPDATE sessions SET revoked_at = 1")
	want("bye")
}
