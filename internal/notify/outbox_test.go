package notify_test

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/ids"
	"github.com/18cygnus/hostwatch/internal/netguard"
	"github.com/18cygnus/hostwatch/internal/notify"
	"github.com/18cygnus/hostwatch/internal/secrets"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

var discard = slog.New(slog.DiscardHandler)

type wall struct {
	*clock.Fake
	mu    sync.Mutex
	shift time.Duration
}

func (w *wall) Now() time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.Fake.Now().Add(w.shift)
}

func (w *wall) jump(d time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.shift += d
}

type pushed struct {
	to, title, priority, body string
	at                        time.Duration
	status, life              int
}

type network struct {
	mu     sync.Mutex
	clock  *wall
	got    []pushed
	answer func(to string) (int, string)
	during func(to, title string)
	life   int
}

func (n *network) Do(r *http.Request, _ netguard.Options) (*http.Response, error) {
	body, _ := io.ReadAll(r.Body)
	to := strings.TrimPrefix(r.URL.Path, "/")
	n.mu.Lock()
	answer, during := n.answer, n.during
	n.mu.Unlock()
	title := strings.NewReplacer("=?utf-8?b?", "", "?=", "").Replace(r.Header.Get("Title"))
	if during != nil {
		during(to, title)
	}
	status, after := 200, ""
	if answer != nil {
		status, after = answer(to)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.got = append(n.got, pushed{to, title, r.Header.Get("Priority"), string(body), n.clock.Elapsed(), status, n.life})
	if status == 0 {
		return nil, &netguard.Error{Code: netguard.Timeout}
	}
	return &http.Response{StatusCode: status, Header: http.Header{"Retry-After": {after}}, Body: http.NoBody}, nil
}

func (n *network) answers(f func(to string) (int, string)) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.answer = f
}

func (n *network) status(code int) { n.answers(func(string) (int, string) { return code, "" }) }

func (n *network) received() []pushed {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.got)
}

func (n *network) times(to string) (out []time.Duration) {
	for _, p := range n.received() {
		if p.to == to {
			out = append(out, p.at)
		}
	}
	return out
}

type queueWorld struct {
	t      testing.TB
	ctx    context.Context
	db     *sqlitex.DB
	key    secrets.Key
	clock  *wall
	net    *network
	out    *notify.Outbox
	events []string
	mu     sync.Mutex
	made   time.Duration
}

func (w *queueWorld) newID(p ids.Prefix) string {
	w.made += time.Millisecond
	return ids.New(p, w.clock.Now().Add(w.made))
}

func testkitClock() *clock.Fake { return testkit.NewClock() }

func newQueueWorld(t testing.TB) *queueWorld {
	t.Helper()
	return openQueueWorld(t, t.TempDir())
}

func openQueueWorld(t testing.TB, dir string) *queueWorld {
	t.Helper()
	db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: dir, Readers: 2})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	key, err := secrets.Create(t.Context(), filepath.Join(dir, "key"))
	if err != nil {
		t.Fatal(err)
	}
	w := &queueWorld{t: t, ctx: context.Background(), db: db, key: key, clock: &wall{Fake: testkitClock()}}
	w.net = &network{clock: w.clock}
	w.restart()
	return w
}

func (w *queueWorld) restart() {
	w.out = notify.NewOutbox(w.db, w.key, w.net, w.publish, w.clock, discard)
	w.out.Recall(w.ctx, w.clock.Elapsed())
}

func (w *queueWorld) publish(event string, data any) {
	raw, err := json.Marshal(data)
	if err != nil {
		w.t.Fatal(err)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.events = append(w.events, event+" "+string(raw))
}

func (w *queueWorld) step() { w.out.Step(w.ctx, w.clock.Elapsed()) }

func (w *queueWorld) advance(d time.Duration) {
	w.clock.Advance(d)
	w.step()
}

func (w *queueWorld) run(span, every time.Duration) {
	w.step()
	for passed := time.Duration(0); passed < span; passed += every {
		w.advance(every)
	}
}

func (w *queueWorld) exec(file sqlitex.File, statement string, args ...any) {
	w.t.Helper()
	if err := file.Writer.Do(w.ctx, func(tx *sqlitex.Tx) error {
		_, err := tx.Exec(statement, args...)
		return err
	}); err != nil {
		w.t.Fatal(statement, err)
	}
}

func (w *queueWorld) config(statement string, args ...any) {
	w.exec(w.db.Hostwatch, statement, args...)
}

func (w *queueWorld) metrics(statement string, args ...any) { w.exec(w.db.Metrics, statement, args...) }

func (w *queueWorld) rows(file sqlitex.File, query string, args ...any) (out []string) {
	w.t.Helper()
	if err := file.Reader.Do(w.ctx, func(tx *sqlitex.Tx) error {
		rows, err := tx.Query(query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var row string
			if err := rows.Scan(&row); err != nil {
				return err
			}
			out = append(out, row)
		}
		return rows.Err()
	}); err != nil {
		w.t.Fatal(query, err)
	}
	return out
}

func (w *queueWorld) queue() []string {
	return w.rows(w.db.Metrics, "SELECT state || ' ' || attempts || ' ' || coalesce(last_error, '-') FROM notification_outbox ORDER BY id")
}

func (w *queueWorld) timeline(incident string) []string {
	return w.rows(w.db.Hostwatch, "SELECT type || ': ' || text FROM incident_events WHERE incident_id = ? ORDER BY ts, rowid", incident)
}

func (w *queueWorld) scalar(file sqlitex.File, query string, args ...any) string {
	w.t.Helper()
	got := w.rows(file, query, args...)
	if len(got) != 1 {
		w.t.Fatal(query, got)
	}
	return got[0]
}

func (w *queueWorld) channel(name string) string {
	w.t.Helper()
	id := w.newID(ids.Channel)
	w.save(id, name, name)
	return id
}

func (w *queueWorld) save(id, name, topic string) {
	w.t.Helper()
	c := storeconfig.Channel{ID: id, Name: name, Type: "ntfy", Enabled: true, KeyID: w.key.ID(),
		ConfigEnc: w.key.Seal(secrets.ChannelConfig(id), []byte(`{"base_url":"https://ntfy.example","topic":"`+topic+`","access_token":"tk_TESTTESTTEST"}`))}
	if err := w.db.Hostwatch.Writer.Do(w.ctx, func(tx *sqlitex.Tx) error {
		if err := storeconfig.SaveChannel(w.ctx, tx, c); err != nil {
			return err
		}
		_, err := storeconfig.BindUrgencies(w.ctx, tx, id, []string{"wake", "today", "log"}, 0)
		return err
	}); err != nil {
		w.t.Fatal(err)
	}
}

func (w *queueWorld) incident(urgency string) string {
	w.t.Helper()
	id := w.newID(ids.Incident)
	severity := map[bool]string{true: "crit", false: "warn"}[urgency == "wake"]
	w.config(`INSERT INTO incidents (id, rule_id, rule_name, rule_kind, urgency, severity, dedup_key, subject_type, title)
		VALUES (?1, 'rul_01JFSEED000000000000000001', 'Host offline', 'host_offline', ?2, ?3, ?1, 'hub', 'edge stopped reporting')`, id, urgency, severity)
	return id
}

func (w *queueWorld) resolve(incident string) {
	w.config("UPDATE incidents SET status = 'resolved', resolved_at = 1, resolve_reason = 'recovered', next_repeat_at = NULL WHERE id = ?", incident)
}

func (w *queueWorld) reopen(incident string) {
	w.config("UPDATE incidents SET status = 'open', acked_at = NULL, resolved_at = NULL, resolve_reason = NULL WHERE id = ?", incident)
}

func (w *queueWorld) ack(incident string) {
	w.config("UPDATE incidents SET status = 'ack', acked_at = 1, next_repeat_at = NULL, held_since = NULL WHERE id = ?", incident)
}

func (w *queueWorld) enqueue(channel, incident, kind string, wait time.Duration, edit ...func(*storemetrics.Notice)) {
	w.t.Helper()
	urgency := "today"
	if incident != "" {
		urgency = w.scalar(w.db.Hostwatch, "SELECT urgency FROM incidents WHERE id = ?", incident)
	}
	payload, err := json.Marshal(notify.Message{Event: notify.Event(kind), Urgency: urgency, Title: kind + " " + incident})
	if err != nil {
		w.t.Fatal(err)
	}
	now := w.clock.Now()
	n := storemetrics.Notice{Kind: kind, IncidentID: incident, ChannelID: channel, Payload: payload, Created: now, NotBefore: now.Add(wait)}
	for _, change := range edit {
		change(&n)
	}
	if err := w.db.Metrics.Writer.Do(w.ctx, func(tx *sqlitex.Tx) error { return storemetrics.Enqueue(w.ctx, tx, n) }); err != nil {
		w.t.Fatal(err)
	}
}

func (w *queueWorld) alert(channel string) string {
	w.t.Helper()
	incident := w.incident("wake")
	w.enqueue(channel, incident, "firing", 0)
	return incident
}

func seconds(list ...int) (out []time.Duration) {
	for _, s := range list {
		out = append(out, time.Duration(s)*time.Second)
	}
	return out
}

func want[T comparable](t testing.TB, what string, got, expected []T) {
	t.Helper()
	if !slices.Equal(got, expected) {
		t.Fatalf("%s:\n got %v\nwant %v", what, got, expected)
	}
}

func TestFR_NOTIF_04_1_L6_2_ThreeFailuresThenOneDelivery(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	failures := 3
	w.net.answers(func(string) (int, string) {
		if failures--; failures >= 0 {
			return 500, ""
		}
		return 200, ""
	})
	incident := w.alert(phone)
	w.run(5*time.Minute, time.Second)
	want(t, "sends", w.net.times("phone"), seconds(0, 10, 40, 160))
	want(t, "row", w.queue(), []string{"sent 4 -"})
	want(t, "timeline", w.timeline(incident), []string{
		"note: Alert to phone failed: the service had an error (HTTP 500). Trying again in 10s.",
		"note: Alert to phone failed: the service had an error (HTTP 500). Trying again in 30s.",
		"note: Alert to phone failed: the service had an error (HTTP 500). Trying again in 2m.",
		"notified: Alert sent to phone",
	})
	want(t, "incident", []string{w.scalar(w.db.Hostwatch, "SELECT notify_count || ' ' || (last_notified_at - ?1) || ' ' || (next_repeat_at - ?1) FROM incidents WHERE id = ?2",
		testkit.Epoch.Unix(), incident)}, []string{"1 160 14560"})
	want(t, "channel", []string{w.scalar(w.db.Hostwatch, "SELECT coalesce(last_error, '-') || ' ' || coalesce(last_error_at, '-') || ' ' || (last_success_at - ?) FROM notification_channels",
		testkit.Epoch.Unix())}, []string{"- - 160"})
	want(t, "event channel", w.rows(w.db.Hostwatch, "SELECT DISTINCT channel_id FROM incident_events"), []string{phone})
}

func TestFR_NOTIF_04_2_L6_2_GivesUpAfterTheLadder(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	w.net.status(500)
	incident := w.alert(phone)
	w.run(2*time.Hour, 5*time.Second)
	want(t, "sends", w.net.times("phone"), seconds(0, 10, 40, 160, 760, 2560))
	want(t, "row", w.queue(), []string{"failed 6 http_5xx (500)"})
	got := w.timeline(incident)
	if len(got) != 6 || got[5] != "notification_failed: Alert to phone failed: the service had an error (HTTP 500). Gave up." {
		t.Fatal(got)
	}
	want(t, "hot", w.rows(w.db.Hostwatch, "SELECT type FROM incident_events WHERE hot"), []string{"notification_failed"})
	want(t, "channel", []string{w.scalar(w.db.Hostwatch, "SELECT last_error || ' ' || (last_error_at - ?) || ' ' || coalesce(last_success_at, '-') FROM notification_channels",
		testkit.Epoch.Unix())}, []string{"http_5xx (500) 2560 -"})
	want(t, "incident", []string{w.scalar(w.db.Hostwatch, "SELECT notify_count || ' ' || coalesce(last_notified_at, '-') FROM incidents")}, []string{"0 -"})
}

func TestFR_NOTIF_04_3_N3_N4_ADeadChannelHoldsOnlyItsOwnLine(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	dead, phone := w.channel("dead"), w.channel("phone")
	down := true
	w.net.answers(func(to string) (int, string) {
		if to == "dead" && down {
			return 0, ""
		}
		return 200, ""
	})
	first, second := w.incident("wake"), w.incident("wake")
	w.enqueue(dead, first, "firing", 0)
	w.enqueue(phone, first, "firing", 0)
	w.enqueue(dead, second, "firing", 0)
	w.enqueue(phone, second, "firing", 0)
	w.run(30*time.Second, time.Second)
	want(t, "the live channel", w.net.times("phone"), seconds(0, 0))
	want(t, "the dead channel retries its head only", w.net.times("dead"), seconds(0, 10))
	down = false
	w.run(30*time.Second, time.Second)
	want(t, "the line goes on once the channel is back", w.queue(), []string{"sent 3 -", "sent 1 -", "sent 1 -", "sent 1 -"})
	var titles []string
	for _, p := range w.net.received() {
		if p.to == "dead" {
			titles = append(titles, p.title)
		}
	}
	want(t, "order", titles, []string{"firing " + first, "firing " + first, "firing " + first, "firing " + second})
}

func TestFR_ALERT_06_NOTIF_04_ARowNotYetDueHoldsNoOther(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	first, second, third := w.incident("wake"), w.incident("wake"), w.incident("wake")
	w.enqueue(phone, first, "firing", 5*time.Minute)
	w.enqueue(phone, second, "firing", 0)
	w.enqueue(phone, third, "firing", 0)
	w.run(5*time.Minute-time.Second, time.Second)
	want(t, "before its time", w.net.times("phone"), seconds(0, 0))
	w.advance(time.Second)
	got := w.net.received()
	if len(got) != 3 || got[0].title != "firing "+second || got[1].title != "firing "+third || got[2].title != "firing "+first {
		t.Fatal(got)
	}
}

func TestFR_ALERT_06_NOTIF_04_ADelayLongerThanAnHourIsKept(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	w.enqueue(phone, w.incident("wake"), "firing", 6*time.Hour)
	w.run(6*time.Hour-time.Minute, time.Minute)
	want(t, "before its time", w.net.times("phone"), nil)
	w.advance(time.Minute)
	want(t, "on time", w.net.times("phone"), []time.Duration{6 * time.Hour})
}

func TestFR_NOTIF_04_L6_7_AfterAClockSetBackARowNotYetTriedWaitsOnlyItsOwnDelay(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	w.enqueue(phone, w.incident("wake"), "firing", 30*time.Second)
	w.clock.jump(-48 * time.Hour)
	w.restart()
	w.run(29*time.Second, time.Second)
	want(t, "waiting", w.net.times("phone"), nil)
	w.advance(time.Second)
	want(t, "after its own delay", w.net.times("phone"), seconds(30))
}

func TestFR_NOTIF_04_N3_AfterABlockageTheRowDueFirstGoesFirst(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	w.net.status(500)
	head := w.alert(phone)
	w.step()
	delayed, ready := w.incident("wake"), w.incident("wake")
	w.enqueue(phone, delayed, "firing", 5*time.Second)
	w.enqueue(phone, ready, "firing", 0)
	w.net.status(200)
	w.run(10*time.Second, time.Second)
	var titles []string
	for _, p := range w.net.received()[1:] {
		titles = append(titles, p.title)
	}
	want(t, "due order", titles, []string{"firing " + head, "firing " + ready, "firing " + delayed})
}

func TestFR_NOTIF_04_L6_3_RetryAfterWinsWhenItIsLongerAndAHopelessAnswerEndsAtOnce(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		status int
		after  string
		next   time.Duration
	}{
		{429, "5", 10 * time.Second},
		{429, "600", 10 * time.Minute},
		{429, "7200", time.Hour},
		{503, "45", 45 * time.Second},
	} {
		w := newQueueWorld(t)
		w.net.answers(func(string) (int, string) { return c.status, c.after })
		w.alert(w.channel("phone"))
		w.run(c.next-time.Second, time.Second)
		want(t, "waiting "+c.after, w.net.times("phone"), seconds(0))
		w.advance(time.Second)
		want(t, "due "+c.after, w.net.times("phone"), []time.Duration{0, c.next})
	}
	for _, status := range []int{301, 401, 404} {
		w := newQueueWorld(t)
		w.net.status(status)
		incident := w.alert(w.channel("phone"))
		w.run(time.Hour, time.Minute)
		want(t, "one try", w.net.times("phone"), seconds(0))
		if got := w.timeline(incident); len(got) != 1 || !strings.HasPrefix(got[0], "notification_failed: ") {
			t.Fatal(status, got)
		}
		if got := w.queue(); !strings.HasPrefix(got[0], "failed 1 http_") {
			t.Fatal(status, got)
		}
	}
}

func TestFR_NOTIF_04_AMessageThatCannotBeReadFailsAndTheLineGoesOn(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	broken := w.incident("wake")
	w.enqueue(phone, broken, "firing", 0, func(n *storemetrics.Notice) { n.Payload = []byte(`[1]`) })
	w.alert(phone)
	w.step()
	want(t, "rows", w.queue(), []string{"failed 0 the message cannot be read", "sent 1 -"})
	want(t, "timeline", w.timeline(broken), []string{"notification_failed: Alert to phone failed: the message cannot be read. Gave up."})
	want(t, "channel", []string{w.scalar(w.db.Hostwatch, "SELECT coalesce(last_error, '-') FROM notification_channels")}, []string{"-"})
}

func flood(w *queueWorld, channel string, urgency string, count int) (incidents []string) {
	for range count {
		incident := w.incident(urgency)
		w.enqueue(channel, incident, "firing", 0)
		incidents = append(incidents, incident)
		w.advance(100 * time.Millisecond)
	}
	return incidents
}

func TestFR_NOTIF_08_1_2_N6_AStormIsThirtyMessagesAndOneSummary(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	incidents := flood(w, phone, "today", 99)
	last := w.incident("wake")
	w.enqueue(phone, last, "firing", 0)
	incidents = append(incidents, last)
	w.run(49*time.Second, time.Second)
	if got := len(w.net.received()); got != 30 {
		t.Fatal("in the first minute:", got)
	}
	w.run(10*time.Minute, time.Second)
	got := w.net.received()
	if len(got) != 32 || got[30].title != "firing "+last || got[30].priority != "5" || got[30].at-got[0].at < time.Minute || got[30].at-got[0].at > time.Minute+time.Second ||
		got[31].title != "69 more alerts, open the dashboard" || got[31].priority != "3" {
		t.Fatal(len(got), got[len(got)-1])
	}
	if got[0].priority != "3" {
		t.Fatal(got[0])
	}
	for i, incident := range incidents {
		expected := []string{"notified: Alert sent to phone"}
		if i >= 30 && incident != last {
			expected = []string{"notified: Alert included in a summary sent to phone"}
		}
		want(t, "trace of "+strconv.Itoa(i), w.timeline(incident), expected)
	}
	want(t, "counted", w.rows(w.db.Hostwatch, "SELECT DISTINCT notify_count || ' ' || (next_repeat_at IS NOT NULL) FROM incidents"), []string{"1 1"})
	want(t, "rows", w.rows(w.db.Metrics, "SELECT DISTINCT state FROM notification_outbox"), []string{"sent"})
}

func TestFR_NOTIF_08_TheSummaryLinksToTheDashboardAndWakesOnlyForAWakeAlert(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, urgency   string
		firing, over    int
		title, priority string
		wakeRecovered   bool
	}{
		{"today only, recoveries of wake alerts", "today", 2, 3, "2 more alerts, open the dashboard", "3", true},
		{"recoveries only", "today", 0, 3, "Recovered: 3 more alerts, open the dashboard", "3", true},
		{"one alert", "today", 1, 3, "1 more alert, open the dashboard", "3", false},
	} {
		w := newQueueWorld(t)
		linked := func(n *storemetrics.Notice) {
			n.Payload = append(n.Payload[:len(n.Payload)-1], `,"link":"https://hub.example/#/incidents/inc_1"}`...)
		}
		phone := w.channel("phone")
		var old []string
		for range c.over {
			recovering := w.incident(map[bool]string{true: "wake", false: c.urgency}[c.wakeRecovered])
			w.enqueue(phone, recovering, "firing", 0)
			old = append(old, recovering)
		}
		w.step()
		flood(w, phone, "today", 30-c.over)
		for _, incident := range old {
			w.resolve(incident)
			w.enqueue(phone, incident, "resolved", 0, linked)
		}
		for range c.firing {
			w.enqueue(phone, w.incident(c.urgency), "firing", 0, linked)
		}
		w.run(2*time.Minute, time.Second)
		got := w.net.received()
		summary := got[len(got)-1]
		if len(got) != 31 || summary.title != c.title || summary.priority != c.priority || !strings.HasSuffix(summary.body, "https://hub.example/#/incidents") {
			t.Fatal(c.name, len(got), summary)
		}
		want(t, c.name, w.timeline(old[0])[1:], []string{"notified: Recovery included in a summary sent to phone"})
	}
}

func TestFR_NOTIF_08_N1_AFailingSummaryTakesEveryRowWithIt(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	incidents := flood(w, phone, "wake", 33)
	w.net.status(500)
	w.run(90*time.Second, time.Second)
	if got := w.net.received(); len(got) < 31 || got[30].title != "3 more alerts, open the dashboard" {
		t.Fatal(got)
	}
	want(t, "nothing is recorded as sent", w.rows(w.db.Metrics, "SELECT DISTINCT state || ' ' || attempts FROM notification_outbox WHERE id > 30"), []string{"pending 2"})
	late := w.alert(phone)
	w.restart()
	w.run(2*time.Hour, 5*time.Second)
	want(t, "rows", w.rows(w.db.Metrics, "SELECT state || ' ' || attempts FROM notification_outbox WHERE id > 30"),
		[]string{"failed 6", "failed 6", "failed 6", "failed 6"})
	summaries := 0
	for _, p := range w.net.received() {
		if p.title == "3 more alerts, open the dashboard" {
			summaries++
		}
	}
	if summaries != 6 {
		t.Fatal("summaries:", summaries)
	}
	for _, incident := range incidents[30:] {
		got := w.timeline(incident)
		if len(got) != 6 || !strings.HasPrefix(got[5], "notification_failed: ") || w.scalar(w.db.Hostwatch, "SELECT notify_count FROM incidents WHERE id = ?", incident) != "0" {
			t.Fatal(got)
		}
	}
	if got := w.timeline(late); len(got) != 6 {
		t.Fatal("a row queued after the summary has its own six tries", got)
	}
}

func TestFR_NOTIF_08_N6_EveryMinuteHasAtMostThirtyAlsoAcrossARestart(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	flood(w, phone, "wake", 40)
	w.restart()
	w.run(55*time.Second, time.Second)
	if got := len(w.net.received()); got != 30 {
		t.Fatal(got)
	}
	w.run(10*time.Second, time.Second)
	if got := w.net.received(); len(got) < 31 || got[30].at-got[0].at < time.Minute {
		t.Fatal(len(got))
	}
}

func TestFR_NOTIF_08_N6_TheWindowOpensSixtySecondsAfterTheFirstMessage(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	var first string
	for i := range 33 {
		incident := w.alert(phone)
		if i == 30 {
			first = incident
		}
	}
	w.run(59*time.Second, time.Second)
	if got := len(w.net.received()); got != 30 {
		t.Fatal(got)
	}
	w.resolve(first)
	w.advance(time.Second)
	got := w.net.received()
	if len(got) != 31 || got[30].title != "2 more alerts, open the dashboard" {
		t.Fatal("what was held stays held when its head is gone:", got[30:])
	}
}

func TestFR_INC_05_NOTIF_04_AReminderIsRecordedAsRepeatedAndOpensTheWayForTheRecovery(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	incident := w.incident("wake")
	w.enqueue(phone, incident, "repeat", 0)
	w.step()
	want(t, "timeline", w.timeline(incident), []string{"repeated: Reminder sent to phone"})
	w.resolve(incident)
	w.enqueue(phone, incident, "resolved", 0)
	w.step()
	want(t, "rows", w.queue(), []string{"sent 1 -", "sent 1 -"})
}

func TestFR_NOTIF_08_N6_ARunningHubRemembersWhatItSentBeforeItStarted(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone, pager := w.channel("phone"), w.channel("pager")
	flood(w, phone, "wake", 30)
	w.alert(phone)
	w.alert(pager)
	out := notify.NewOutbox(w.db, w.key, w.net, w.publish, w.clock, discard)
	ctx, cancel := context.WithCancel(t.Context())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		out.Run(ctx, w.clock)
	}()
	eventually(t, "the other channel", func() bool { return len(w.net.times("pager")) == 1 })
	cancel()
	<-stopped
	if got := len(w.net.times("phone")); got != 30 {
		t.Fatal(got)
	}
}

func TestFR_NOTIF_08_OnlyWhatTheLimitHeldBackIsSummarized(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	incidents := flood(w, phone, "wake", 33)
	for _, incident := range incidents[30:] {
		w.resolve(incident)
	}
	w.run(2*time.Minute, time.Second)
	w.alert(phone)
	w.alert(phone)
	w.step()
	if got := w.net.received(); len(got) != 32 || strings.Contains(got[30].title+got[31].title, " more alert") {
		t.Fatal(len(got), got[30:])
	}
}

func TestFR_NOTIF_08_ARowThatArrivesWhileTheLimitHoldsJoinsTheSummary(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	flood(w, phone, "wake", 32)
	w.run(30*time.Second, time.Second)
	w.alert(phone)
	w.run(time.Minute, time.Second)
	if got := w.net.received(); len(got) != 31 || got[30].title != "3 more alerts, open the dashboard" || got[30].priority != "5" {
		t.Fatal(len(got), got[len(got)-1])
	}
}

func TestFR_NOTIF_08_RowNumbersUsedAgainAfterRetentionAreNotHeldBack(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	flood(w, phone, "wake", 40)
	w.run(2*time.Minute, time.Second)
	w.metrics("DELETE FROM notification_outbox")
	w.advance(time.Hour)
	w.alert(phone)
	w.alert(phone)
	w.step()
	if got := w.net.received(); len(got) != 33 || strings.Contains(got[31].title+got[32].title, " more alert") {
		t.Fatal(len(got), got[31:])
	}
}

func TestFR_NOTIF_04_N1_WhenTheChannelsCannotBeReadNothingIsDropped(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	w.alert(phone)
	w.config("UPDATE notification_channels SET default_urgencies = '[1]'")
	w.run(time.Minute, time.Second)
	want(t, "waiting", w.queue(), []string{"pending 0 -"})
	w.config("UPDATE notification_channels SET default_urgencies = '[]'")
	w.step()
	want(t, "sent", w.queue(), []string{"sent 1 -"})
}

func (w *queueWorld) titles(after int) (out []string) {
	for _, p := range w.net.received()[after:] {
		out = append(out, p.title)
	}
	return out
}

func (w *queueWorld) urgency(incident, urgency string) {
	w.config("UPDATE incidents SET urgency = ?1, severity = iif(?1 = 'wake', 'crit', 'warn') WHERE id = ?2", urgency, incident)
}

func TestFR_ALERT_12_NOTIF_04_AWakeAlertDoesNotWaitForAMessageOfToday(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	w.net.status(503)
	today := flood(w, phone, "today", 5)
	w.run(13*time.Minute, time.Second)
	w.net.status(200)
	wake, before := w.alert(phone), len(w.net.received())
	w.step()
	if got := w.net.received()[before:]; len(got) != 1 || got[0].title != "firing "+wake || got[0].priority != "5" {
		t.Fatal(got)
	}
	w.run(time.Hour, time.Second)
	got := w.titles(before + 1)
	want(t, "the messages of today keep their own order", got, []string{"firing " + today[0], "firing " + today[1], "firing " + today[2], "firing " + today[3], "firing " + today[4]})
}

func TestFR_NOTIF_04_08_TwoMessagesThatFailedApartAreNotASummary(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	w.net.status(503)
	wake, today := w.incident("wake"), w.incident("today")
	w.enqueue(phone, today, "firing", 0)
	w.enqueue(phone, wake, "firing", 0)
	w.step()
	w.net.status(200)
	before := len(w.net.received())
	w.run(10*time.Second, time.Second)
	want(t, "one message each", w.titles(before), []string{"firing " + wake, "firing " + today})
}

func TestFR_NOTIF_04_N3_N5_AnAlertThatChangesUrgencyNeverFiresAfterItsRecovery(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	w.net.status(503)
	incident := w.incident("today")
	w.enqueue(phone, incident, "firing", 0)
	w.step()
	w.urgency(incident, "wake")
	w.net.status(200)
	before := len(w.net.received())
	w.enqueue(phone, incident, "repeat", 0)
	w.step()
	w.resolve(incident)
	w.enqueue(phone, incident, "resolved", 0)
	w.run(time.Hour, time.Second)
	want(t, "the reminder overtakes, the old alert is gone with the incident", w.titles(before),
		[]string{"Still firing: repeat " + incident, "Recovered: resolved " + incident})
	want(t, "rows", w.queue(), []string{"dropped 1 the incident was already resolved", "sent 1 -", "sent 1 -"})
}

func TestFR_NOTIF_04_N3_N5_AReopenedAlertOvertakesTheRecoveryThatIsThenDropped(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	incident := w.incident("today")
	w.enqueue(phone, incident, "firing", 0)
	w.step()
	w.net.status(503)
	w.resolve(incident)
	w.enqueue(phone, incident, "resolved", 0)
	w.step()
	w.reopen(incident)
	w.urgency(incident, "wake")
	w.net.status(200)
	before := len(w.net.received())
	w.enqueue(phone, incident, "firing", 0)
	w.run(time.Hour, time.Second)
	want(t, "only the new alert", w.titles(before), []string{"firing " + incident})
	want(t, "rows", w.queue(), []string{"sent 1 -", "dropped 1 the incident was reopened", "sent 1 -"})
}

func TestFR_NOTIF_04_N5_ARecoveryBehindAWaitingAlertDoesNotLetItArriveLate(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	incident := w.incident("wake")
	w.enqueue(phone, incident, "firing", 0)
	w.step()
	w.net.status(503)
	w.enqueue(phone, incident, "repeat", 0)
	w.step()
	w.net.status(200)
	before := len(w.net.received())
	w.resolve(incident)
	w.enqueue(phone, incident, "resolved", 0)
	w.run(time.Hour, time.Second)
	want(t, "no reminder after the recovery", w.titles(before), []string{"Recovered: resolved " + incident})
}

func TestFR_NOTIF_04_N5_ARecoveryOfAReopenedIncidentIsNotSent(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	incident := w.alert(phone)
	w.step()
	w.net.status(500)
	w.resolve(incident)
	w.enqueue(phone, incident, "resolved", 0)
	w.step()
	w.reopen(incident)
	w.net.status(200)
	w.run(time.Minute, time.Second)
	want(t, "row", w.queue(), []string{"sent 1 -", "dropped 1 the incident was reopened"})
}

func TestFR_NOTIF_08_N6_ARestartStillCountsWhatWasSentAlmostAMinuteAgo(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	for range 30 {
		w.alert(phone)
	}
	w.step()
	w.clock.Advance(50 * time.Second)
	w.restart()
	w.alert(phone)
	w.step()
	if got := len(w.net.received()); got != 30 {
		t.Fatal(got)
	}
}

func TestFR_NOTIF_08_N1_AnUnreadableRowTakesNoOtherOutOfTheSummary(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	flood(w, phone, "wake", 33)
	w.metrics("UPDATE notification_outbox SET payload_json = '[]' WHERE id = 32")
	w.run(2*time.Minute, time.Second)
	want(t, "states", w.rows(w.db.Metrics, "SELECT state || ' ' || (sent_at IS NOT NULL) FROM notification_outbox WHERE id > 30 ORDER BY id"),
		[]string{"sent 1", "failed 0", "sent 1"})
}

func TestD_B23_ARowThatBreaksTheSchemaIsAnError(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	if err := w.db.Metrics.Writer.Do(w.ctx, func(tx *sqlitex.Tx) error {
		return storemetrics.Enqueue(w.ctx, tx, storemetrics.Notice{Kind: "mute_expired", IncidentID: "inc_x", ChannelID: "chn_x", Payload: []byte("{}")})
	}); err == nil {
		t.Fatal("a mute_expired row without held_since was swallowed")
	}
}

func TestFR_NOTIF_02_N5_L6_4_WhatCannotOrMustNotBeSentIsDroppedWithATrace(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, kind, why string
		change          func(w *queueWorld, channel, incident string)
	}{
		{"deleted channel", "firing", "Alert not sent: its channel was deleted", func(w *queueWorld, channel, _ string) {
			w.config("DELETE FROM notification_channels WHERE id = ?", channel)
		}},
		{"disabled channel", "firing", "Alert not sent to phone: the channel is turned off", func(w *queueWorld, channel, _ string) {
			w.config("UPDATE notification_channels SET enabled = 0 WHERE id = ?", channel)
		}},
		{"secrets lost", "firing", "Alert not sent to phone: the channel needs its settings entered again", func(w *queueWorld, channel, _ string) {
			w.config("UPDATE notification_channels SET needs_reentry = 1, config_enc = NULL WHERE id = ?", channel)
		}},
		{"marked for reentry", "firing", "Alert not sent to phone: the channel needs its settings entered again", func(w *queueWorld, channel, _ string) {
			w.config("UPDATE notification_channels SET needs_reentry = 1 WHERE id = ?", channel)
		}},
		{"unreadable config", "firing", "Alert not sent to phone: the channel needs its settings entered again", func(w *queueWorld, channel, _ string) {
			w.config("UPDATE notification_channels SET config_enc = x'00' WHERE id = ?", channel)
		}},
		{"firing after recovery", "firing", "Alert not sent to phone: the incident was already resolved", func(w *queueWorld, _, incident string) { w.resolve(incident) }},
		{"reminder after recovery", "repeat", "Reminder not sent to phone: the incident was already resolved", func(w *queueWorld, _, incident string) { w.resolve(incident) }},
		{"mute ended after recovery", "mute_expired", "Mute ended message not sent to phone: the incident was already resolved", func(w *queueWorld, _, incident string) { w.resolve(incident) }},
		{"reminder after ack", "repeat", "Reminder not sent to phone: the incident was acknowledged", func(w *queueWorld, _, incident string) {
			w.ack(incident)
		}},
		{"recovery of an alert never heard", "resolved", "Recovery not sent to phone: no earlier message about this incident reached the channel", func(w *queueWorld, _, incident string) { w.resolve(incident) }},
	} {
		w := newQueueWorld(t)
		phone := w.channel("phone")
		incident := w.incident("wake")
		w.enqueue(phone, incident, c.kind, time.Hour, func(n *storemetrics.Notice) {
			if c.kind == "mute_expired" {
				n.HeldSince = 5
			}
		})
		c.change(w, phone, incident)
		w.step()
		want(t, c.name+" timeline", w.timeline(incident), []string{"note: " + c.why})
		_, reason, _ := strings.Cut(c.why, ": ")
		want(t, c.name+" row", w.queue(), []string{"dropped 0 " + reason})
		if got := w.net.received(); len(got) != 0 {
			t.Fatal(c.name, got)
		}
	}
}

func TestFR_NOTIF_04_N5_RecoveryOfAnAcknowledgedAlertFollowsOnlyWhereTheAlertArrived(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone, pager := w.channel("phone"), w.channel("pager")
	incident := w.incident("wake")
	w.enqueue(phone, incident, "firing", 0)
	w.step()
	w.ack(incident)
	w.resolve(incident)
	w.enqueue(phone, incident, "resolved", 0)
	w.enqueue(pager, incident, "resolved", 0)
	w.step()
	want(t, "phone", w.net.times("phone"), seconds(0, 0))
	want(t, "pager", w.net.times("pager"), nil)
	want(t, "count", []string{w.scalar(w.db.Hostwatch, "SELECT notify_count || ' ' || coalesce(next_repeat_at, '-') FROM incidents")}, []string{"2 -"})
}

func TestFR_NOTIF_04_ADigestNeedsNoIncidentAndAHeldRowWaits(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	later := func(n *storemetrics.Notice) { n.HoldUntil = w.clock.Now().Add(time.Hour) }
	w.enqueue(phone, "", "digest", 0, later)
	quiet := w.incident("today")
	w.enqueue(phone, quiet, "firing", 0, later)
	w.resolve(quiet)
	w.enqueue(phone, "", "digest", 0)
	w.run(2*time.Hour, time.Minute)
	want(t, "rows", w.queue(), []string{"held 0 -", "held 0 -", "sent 1 -"})
	w.config("DELETE FROM notification_channels WHERE id = ?", phone)
	w.step()
	want(t, "rows", w.queue(), []string{"dropped 0 its channel was deleted", "dropped 0 its channel was deleted", "sent 1 -"})
	want(t, "timeline", w.timeline(quiet), []string{"note: Alert not sent to phone: its channel was deleted"})
}

func TestFR_ALERT_08_TheSameMuteReleaseIsQueuedOnce(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	incident := w.incident("wake")
	for range 2 {
		w.enqueue(phone, incident, "mute_expired", 0, func(n *storemetrics.Notice) { n.HeldSince = 7 })
	}
	w.step()
	want(t, "rows", w.queue(), []string{"sent 1 -"})
}

func TestFR_NOTIF_02_L6_4_AWaitingMessageUsesTheNewDestination(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	w.net.status(500)
	w.alert(phone)
	w.step()
	w.save(phone, "phone", "moved")
	want(t, "the old result is gone", []string{w.scalar(w.db.Hostwatch, "SELECT coalesce(last_error, '-') || coalesce(last_error_at, '-') FROM notification_channels")}, []string{"--"})
	w.net.status(200)
	w.run(10*time.Second, time.Second)
	want(t, "new destination", w.net.times("moved"), seconds(10))
}

func TestFR_NOTIF_09_L6_4_AResultOfTheOldSettingsIsNotRecordedOnTheNewOnes(t *testing.T) {
	t.Parallel()
	for _, status := range []int{200, 401} {
		w := newQueueWorld(t)
		phone := w.channel("phone")
		incident := w.alert(phone)
		w.net.status(status)
		w.net.during = func(to, _ string) {
			if to == "phone" {
				w.save(phone, "phone", "moved")
			}
		}
		w.out.Pass(w.ctx, w.clock.Elapsed())
		w.out.Finish(w.ctx, w.clock.Elapsed())
		want(t, "channel "+strconv.Itoa(status), []string{w.scalar(w.db.Hostwatch,
			"SELECT coalesce(last_error, '-') || coalesce(last_success_at, '-') FROM notification_channels")}, []string{"--"})
		if status == 200 {
			want(t, "delivered to the old address", w.queue(), []string{"sent 1 -"})
			continue
		}
		want(t, "not counted", w.queue(), []string{"pending 0 -"})
		want(t, "no trace of the old failure", w.timeline(incident), nil)
		w.net.status(200)
		w.step()
		want(t, "the new address at once", w.net.times("moved"), seconds(0))
		want(t, "sent", w.queue(), []string{"sent 1 -"})
	}
}

func TestFR_NOTIF_04_AChannelDeletedWhileItsMessageIsOutStillLeavesATrace(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	incident := w.alert(phone)
	w.net.during = func(string, string) { w.config("DELETE FROM notification_channels WHERE id = ?", phone) }
	w.step()
	want(t, "row", w.queue(), []string{"sent 1 -"})
	want(t, "timeline", w.timeline(incident), []string{"notified: Alert sent to phone"})
	want(t, "count", []string{w.scalar(w.db.Hostwatch, "SELECT notify_count FROM incidents")}, []string{"1"})
}

func TestFR_NOTIF_04_L6_6_ASleepingHubSendsOnceAndNoVolley(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	w.net.status(0)
	w.alert(phone)
	w.alert(phone)
	w.step()
	w.net.status(200)
	w.clock.jump(8 * time.Hour)
	w.run(time.Hour, time.Second)
	want(t, "sends", w.net.times("phone"), seconds(0, 0, 0))
}

func TestFR_NOTIF_04_L6_7_AClockSetBackDoesNotHoldMessages(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	w.net.status(500)
	w.alert(phone)
	w.enqueue(w.channel("pager"), w.incident("wake"), "firing", 30*time.Second)
	w.step()
	w.clock.jump(-2 * time.Hour)
	w.run(40*time.Second, time.Second)
	want(t, "the ladder keeps its pace", w.net.times("phone"), seconds(0, 10, 40))
	want(t, "group_wait keeps its length", w.net.times("pager"), seconds(30, 40))
	w.clock.jump(2 * time.Hour)
	w.clock.jump(2 * time.Hour)
	w.step()
	want(t, "a clock set ahead sends early", w.net.times("phone"), seconds(0, 10, 40, 40))
}

func TestFR_NOTIF_04_L6_7_AfterARestartNoMessageWaitsForHours(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	w.net.status(500)
	w.alert(phone)
	w.step()
	w.clock.jump(-48 * time.Hour)
	w.restart()
	w.run(time.Hour-time.Second, time.Second)
	want(t, "waiting", w.net.times("phone"), seconds(0))
	w.advance(time.Second)
	want(t, "due after at most an hour", w.net.times("phone")[:2], seconds(0, 3600))
}

func TestFR_NOTIF_04_L6_7_WhatWasSentBeforeTheClockWentBackDoesNotCountAsJustSent(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	flood(w, phone, "wake", 30)
	w.clock.jump(-2 * time.Hour)
	w.restart()
	w.alert(phone)
	w.step()
	if got := len(w.net.received()); got != 31 {
		t.Fatal(got)
	}
}

func TestFR_NOTIF_04_L6_5_ARestartSendsNothingTwiceAndAFullQueueDoesNotFlood(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	w.alert(phone)
	w.step()
	w.restart()
	w.run(time.Hour, time.Minute)
	want(t, "once", w.net.times("phone"), seconds(0))
	for range 500 {
		w.alert(phone)
	}
	w.restart()
	w.run(5*time.Minute, time.Second)
	got := w.net.received()
	if len(got) != 32 || got[31].title != "470 more alerts, open the dashboard" {
		t.Fatal(len(got), got[len(got)-1])
	}
}

func TestN2_AHubThatDiesBeforeItRecordsSendsAgain(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	incident := w.alert(phone)
	w.out.SendAndForget(w.ctx, w.clock.Elapsed())
	w.restart()
	w.run(time.Minute, time.Second)
	want(t, "twice", w.net.times("phone"), seconds(0, 0))
	want(t, "row", w.queue(), []string{"sent 1 -"})
	want(t, "timeline", w.timeline(incident), []string{"notified: Alert sent to phone"})
}

func refuse(table string) string {
	return "CREATE TRIGGER refused BEFORE " + table + " BEGIN SELECT RAISE(ABORT, 'disk full'); END"
}

func TestNFR_10_N2_AResultThatCannotBeWrittenIsKeptAndNotSentAgain(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		file    func(*queueWorld) sqlitex.File
		table   string
		written []string
	}{
		{"hostwatch.db refuses", func(w *queueWorld) sqlitex.File { return w.db.Hostwatch }, "INSERT ON incident_events", nil},
		{"metrics.db refuses", func(w *queueWorld) sqlitex.File { return w.db.Metrics }, "UPDATE ON notification_outbox", []string{"notified: Alert sent to phone"}},
	} {
		w := newQueueWorld(t)
		phone := w.channel("phone")
		incident := w.alert(phone)
		w.enqueue(phone, w.incident("wake"), "firing", 0)
		w.exec(c.file(w), refuse(c.table))
		w.run(time.Minute, time.Second)
		want(t, c.name+": one send, the line waits", w.net.times("phone"), seconds(0))
		want(t, c.name+": the row", w.queue(), []string{"pending 0 -", "pending 0 -"})
		want(t, c.name+": the timeline", w.timeline(incident), c.written)
		w.exec(c.file(w), "DROP TRIGGER refused")
		w.advance(time.Second)
		want(t, c.name+": settled", w.queue(), []string{"sent 1 -", "sent 1 -"})
		want(t, c.name+": once", w.timeline(incident), []string{"notified: Alert sent to phone"})
		want(t, c.name+": count", w.rows(w.db.Hostwatch, "SELECT notify_count FROM incidents"), []string{"1", "1"})
	}
}

func TestFR_NOTIF_04_L6_7_ARetryDueInTheSameSecondAsTheAttemptBeforeItStillWaits(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	w.alert(w.channel("phone"))
	w.net.status(500)
	w.net.during = func(string, string) {
		w.net.during = nil
		w.clock.jump(-10 * time.Second)
	}
	w.run(39*time.Second, time.Second)
	want(t, "sends", w.net.times("phone"), seconds(0, 10))
}

func TestFR_INC_05_AFailureRecordedLateNamesNoTimeInThePast(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	incident := w.alert(w.channel("phone"))
	w.net.status(500)
	w.metrics(refuse("UPDATE ON notification_outbox"))
	w.config(refuse("INSERT ON incident_events"))
	w.run(time.Minute, time.Second)
	w.config("DROP TRIGGER refused")
	w.advance(time.Second)
	want(t, "timeline", w.timeline(incident), []string{"note: Alert to phone failed: the service had an error (HTTP 500). Trying again in 0s."})
}

func TestNFR_10_N4_OneChannelThatCannotBeRecordedHoldsNoOther(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	var channels []string
	for i := range 30 {
		channels = append(channels, w.channel("phone"+strconv.Itoa(i)))
	}
	w.config("CREATE TRIGGER refused BEFORE INSERT ON incident_events WHEN NEW.channel_id = '" + channels[7] + "' BEGIN SELECT RAISE(ABORT, 'broken'); END")
	for _, channel := range channels {
		w.alert(channel)
		w.alert(channel)
	}
	w.run(time.Minute, time.Second)
	want(t, "rows", w.rows(w.db.Metrics, "SELECT state || ' ' || count(*) FROM notification_outbox GROUP BY state"), []string{"pending 2", "sent 58"})
	want(t, "the broken one", w.net.times("phone7"), seconds(0))
}

func TestFR_NOTIF_04_ExtremeRowsNeitherStallNorOverflow(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	w.net.status(500)
	for _, c := range []struct{ attempts, next int64 }{{math.MaxInt32, math.MinInt64}, {-5, math.MinInt64}} {
		w.alert(phone)
		w.metrics("UPDATE notification_outbox SET attempts = ?, next_attempt_at = ? WHERE state = 'pending'", c.attempts, c.next)
		w.run(2*time.Hour, time.Minute)
	}
	want(t, "rows", w.rows(w.db.Metrics, "SELECT state FROM notification_outbox"), []string{"failed", "failed"})
	w.alert(phone)
	w.metrics("UPDATE notification_outbox SET next_attempt_at = ? WHERE state = 'pending'", int64(math.MaxInt64))
	before := len(w.net.received())
	w.run(24*time.Hour, time.Hour)
	if len(w.net.received()) == before {
		t.Fatal("a time far in the future holds the message for more than a day")
	}
}

func TestNFR_10_ADropThatCannotBeWrittenDoesNotSpin(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	incident := w.alert(phone)
	w.resolve(incident)
	w.metrics(refuse("UPDATE ON notification_outbox"))
	w.run(time.Minute, time.Second)
	want(t, "one trace", w.timeline(incident), []string{"note: Alert not sent to phone: the incident was already resolved"})
}

func TestFR_NOTIF_09_HUB_07_ScreensAreToldAfterEveryResult(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	incident := w.alert(phone)
	w.net.status(500)
	w.step()
	changed := `incident.changed {"incident_id":"` + incident + `","change":"updated","status":"open","severity":"crit","host_id":null,"check_id":null}`
	want(t, "events", w.events, []string{"hub.status_changed {}", changed})
	w.events = nil
	w.resolve(incident)
	w.step()
	want(t, "a drop changes the timeline only", w.events, []string{strings.Replace(changed, `"open"`, `"resolved"`, 1)})
}

func TestFR_NOTIF_05_AC_SEC_22_ASecretNeverReachesTheTimelineOrTheChannelError(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	incident := w.alert(phone)
	w.out = notify.NewOutbox(w.db, w.key, netguard.PermitLoopback(), w.publish, w.clock, discard)
	sealed := w.key.Seal(secrets.ChannelConfig(phone), []byte(`{"base_url":"http://127.0.0.1:1","topic":"TOPICVALUE","access_token":"tk_TOKENVALUE"}`))
	w.config("UPDATE notification_channels SET config_enc = ?", sealed)
	w.step()
	all := strings.Join(slices.Concat(w.queue(), w.timeline(incident), w.events,
		w.rows(w.db.Hostwatch, "SELECT last_error FROM notification_channels")), "\n")
	if !strings.Contains(all, "connect_failed") || strings.Contains(all, "VALUE") || strings.Contains(all, "127.0.0.1") {
		t.Fatal(all)
	}
}

type stuck struct {
	*network
	entered chan string
	release chan struct{}
}

func (s *stuck) Do(r *http.Request, o netguard.Options) (*http.Response, error) {
	if strings.HasPrefix(r.URL.Path, "/slow") {
		s.entered <- r.URL.Path
		select {
		case <-s.release:
		case <-r.Context().Done():
			return nil, errors.New("cancelled")
		}
	}
	return s.network.Do(r, o)
}

func eventually(t *testing.T, what string, done func() bool) {
	t.Helper()
	for range 2000 {
		if done() {
			return
		}
		<-time.After(5 * time.Millisecond)
	}
	t.Fatal(what)
}

func TestFR_NOTIF_04_N4_L6_5_L6_8_ASlowReceiverHoldsNeitherTheWritersNorTheOthersNorTheStop(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	slow := &stuck{w.net, make(chan string, 10), make(chan struct{})}
	out := notify.NewOutbox(w.db, w.key, slow, w.publish, w.clock, discard)
	for i := range 5 {
		w.alert(w.channel("slow" + strconv.Itoa(i)))
	}
	phone := w.channel("phone")
	ctx, cancel := context.WithCancel(t.Context())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		out.Run(ctx, w.clock)
	}()
	for range 5 {
		<-slow.entered
	}
	w.alert(phone)
	out.Wake()
	eventually(t, "a wake sends without waiting for the tick", func() bool { return len(w.net.times("phone")) == 1 })
	w.alert(phone)
	eventually(t, "the tick finds a row nobody announced", func() bool {
		w.clock.Advance(time.Second)
		return len(w.net.times("phone")) == 2
	})
	cancel()
	select {
	case <-stopped:
		t.Fatal("stopped with five messages still out")
	case <-time.After(100 * time.Millisecond):
	}
	close(slow.release)
	<-stopped
	want(t, "everything out is recorded", w.rows(w.db.Metrics, "SELECT state || ' ' || count(*) FROM notification_outbox GROUP BY state"), []string{"sent 7"})
}

func TestFR_NOTIF_04_AFailedReadIsNotASend(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	w.alert(w.channel("phone"))
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	w.out.Step(gone, w.clock.Elapsed())
	want(t, "rows", w.queue(), []string{"pending 0 -"})
}

func ExampleOutbox_Wake() {
	out := notify.NewOutbox(nil, secrets.Key{}, nil, nil, clock.Real{}, slog.Default())
	out.Wake()
	out.Wake()
	fmt.Println("a wake never blocks")
}

func TestFR_NOTIF_04_N3_ANewWakeAlertTriesTheWaitingOneAtOnce(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	w.net.status(500)
	first := w.alert(phone)
	w.run(800*time.Second, time.Second)
	want(t, "the ladder", w.net.times("phone"), seconds(0, 10, 40, 160, 760))
	w.net.status(200)
	second := w.alert(phone)
	w.step()
	want(t, "sends", w.net.times("phone")[5:], seconds(800, 800))
	got := w.net.received()[5:]
	want(t, "order", []string{got[0].title, got[1].title}, []string{"firing " + first, "firing " + second})
}

func TestFR_NOTIF_04_N3_ATodayMessageThatLeavesFirstDoesNotSpendTheAttemptOfANewWakeAlert(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	w.net.status(500)
	w.alert(phone)
	w.run(765*time.Second, time.Second)
	w.net.status(200)
	w.alert(phone)
	w.enqueue(phone, w.incident("today"), "firing", 0)
	w.run(10*time.Second, time.Second)
	want(t, "sends", w.net.times("phone")[5:], seconds(765, 770, 770))
}

func TestFR_NOTIF_04_AnAttemptBroughtForwardIsNotCountedAndKeepsTenSecondsApart(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	w.net.status(500)
	w.alert(phone)
	w.run(800*time.Second, time.Second)
	w.alert(phone)
	w.run(100*time.Second, time.Second)
	w.alert(phone)
	w.run(5*time.Second, time.Second)
	w.alert(phone)
	w.run(1500*time.Second, time.Second)
	want(t, "one attempt for each new alert", w.net.times("phone"), seconds(0, 10, 40, 160, 760, 800, 900, 910))
	want(t, "the ladder is untouched", w.queue()[:1], []string{"pending 5 http_5xx (500)"})
	w.net.status(200)
	w.run(200*time.Second, time.Second)
	want(t, "its own time", w.net.times("phone")[8:], seconds(2560, 2560, 2560, 2560))
}

func TestFR_NOTIF_04_N3_TheRetryAfterAnAttemptBroughtForwardIsTenSecondsAwayToo(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	w.net.status(500)
	w.alert(phone)
	w.run(2557*time.Second, time.Second)
	w.alert(phone)
	w.run(20*time.Second, time.Second)
	want(t, "sends", w.net.times("phone")[5:7], seconds(2557, 2567))
}

func TestFR_NOTIF_04_L6_3_ANewWakeAlertWaitsOutARetryAfter(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	w.net.answers(func(string) (int, string) { return 429, "600" })
	w.alert(phone)
	w.run(100*time.Second, time.Second)
	w.alert(phone)
	w.run(400*time.Second, time.Second)
	w.net.status(200)
	w.run(200*time.Second, time.Second)
	want(t, "sends", w.net.times("phone"), seconds(0, 600, 600))
}

func TestFR_NOTIF_04_L6_3_ARetryAfterOnAnAttemptBroughtForwardPutsTheRetryOff(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	w.net.status(500)
	w.alert(phone)
	w.run(800*time.Second, time.Second)
	w.net.answers(func(string) (int, string) { return 429, "3600" })
	w.alert(phone)
	w.run(100*time.Second, time.Second)
	w.alert(phone)
	w.run(3400*time.Second, time.Second)
	want(t, "before", w.net.times("phone")[5:], seconds(800))
	w.net.status(200)
	w.run(200*time.Second, time.Second)
	want(t, "after", w.net.times("phone")[6:], seconds(4400, 4400, 4400))
}

func TestFR_NOTIF_04_N3_ATodayRetryIsNotBroughtForwardByAWakeAlert(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	w.net.status(500)
	w.enqueue(phone, w.incident("today"), "firing", 0)
	w.run(50*time.Second, time.Second)
	w.net.status(200)
	w.alert(phone)
	w.run(3*time.Minute, time.Second)
	want(t, "sends", w.net.times("phone"), seconds(0, 10, 40, 50, 160))
}

func TestFR_NOTIF_04_L7_9_AGoodSendTestEndsTheRetryAfterTheChannelAskedFor(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	phone := w.channel("phone")
	w.net.answers(func(string) (int, string) { return 429, "3600" })
	w.alert(phone)
	w.run(20*time.Second, time.Second)
	w.net.status(500)
	w.config("UPDATE notification_channels SET last_test_at = ?, last_test_ok = 1 WHERE id = ?", w.clock.Now().Unix(), phone)
	w.metrics("UPDATE notification_outbox SET next_attempt_at = ?", w.clock.Now().Unix())
	w.run(15*time.Second, time.Second)
	want(t, "the test sends it, and it waits again", w.net.times("phone"), seconds(0, 20))
	w.alert(phone)
	w.step()
	want(t, "a new alert has it tried at once", w.net.times("phone"), seconds(0, 20, 35))
}
