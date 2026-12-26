package alert

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/ids"
	"github.com/18cygnus/hostwatch/internal/proto"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

type simHost struct {
	id, name       string
	up             bool
	every          time.Duration
	due            time.Duration
	cpu, disk, mem float64
	booted         time.Duration
	behind         time.Duration
	reserved       float64
	noFree, hung   bool
	extra          map[string]float64
}

type simCheck struct {
	id            string
	failing, runs bool
	due           time.Duration
	fails, passes int
}

type world struct {
	t       testing.TB
	db      *sqlitex.DB
	clock   *clock.Fake
	engine  *Engine
	hosts   map[string]*simHost
	checks  map[string]*simCheck
	events  []string
	mu      sync.Mutex
	nextRun time.Duration
	nextFit time.Duration
	fitting bool
}

func oneGoroutine(t *testing.T) {
	t.Helper()
	if raceBuild {
		t.Skip("one goroutine per database, so it runs once, without the race detector")
	}
}

func memoryDB(t testing.TB) *sqlitex.DB {
	t.Helper()
	dir, err := os.MkdirTemp("/dev/shm", "hw-alert-")
	if err != nil {
		dir = t.TempDir()
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	db, err := sqlitex.Open(context.Background(), sqlitex.Options{Dir: dir, Readers: 2})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func newWorld(t testing.TB) *world {
	t.Helper()
	w := &world{t: t, db: memoryDB(t), clock: clock.NewFake(testkit.Epoch), hosts: map[string]*simHost{}, checks: map[string]*simCheck{}}
	w.exec("UPDATE hub_settings SET created_at = ?", testkit.Epoch.Unix())
	w.exec("UPDATE backup_settings SET last_success_at = ?", testkit.Epoch.Unix())
	w.restart()
	return w
}

func (w *world) publish(name string, data any) {
	body, err := json.Marshal(data)
	if err != nil {
		w.t.Error(err)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.events = append(w.events, name+" "+string(body))
}

func (w *world) published() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := w.events
	w.events = nil
	return out
}

func (w *world) restart() {
	w.engine = New(w.db, w.clock, w.clock, w.publish, slog.New(slog.NewTextHandler(testLog{w.t}, nil)))
	w.nextRun, w.nextFit = w.clock.Elapsed(), w.clock.Elapsed()
}

type testLog struct{ t testing.TB }

func (l testLog) Write(p []byte) (int, error) {
	l.t.Log(string(p))
	return len(p), nil
}

func (w *world) exec(query string, args ...any) {
	w.t.Helper()
	w.execOn(w.db.Hostwatch.Writer, query, args...)
}

func (w *world) metric(query string, args ...any) {
	w.t.Helper()
	w.execOn(w.db.Metrics.Writer, query, args...)
}

func (w *world) execOn(db *sqlitex.Writer, query string, args ...any) {
	w.t.Helper()
	if err := db.Do(context.Background(), func(tx *sqlitex.Tx) error {
		_, err := tx.Exec(query, args...)
		return err
	}); err != nil {
		w.t.Fatal(query, err)
	}
}

func (w *world) column(query string, args ...any) (out []string) {
	w.t.Helper()
	if err := w.db.Hostwatch.Reader.Do(context.Background(), func(tx *sqlitex.Tx) error {
		rows, err := tx.Query(query, args...)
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
		w.t.Fatal(query, err)
	}
	return out
}

func (w *world) host(name string) *simHost {
	if h := w.hosts[name]; h != nil {
		return h
	}
	id := testkit.HostID(len(w.hosts) + 1)
	h := &simHost{id: id, name: name, every: 15 * time.Second, cpu: 10, disk: 20, mem: 60, booted: -100 * time.Hour, extra: map[string]float64{}}
	w.hosts[name] = h
	w.exec("INSERT INTO hosts (id, name, agent_secret_hash, created_at) VALUES (?, ?, ?, ?)", id, name,
		fmt.Sprintf("%064d", len(w.hosts)), w.clock.Now().Unix())
	w.metric("INSERT INTO host_presence (host_id, last_seen_at) VALUES (?, ?)", id, w.clock.Now().Unix())
	return h
}

func (w *world) check(name, host string) *simCheck {
	id := "chk_" + fmt.Sprintf("%026d", len(w.checks)+1)
	c := &simCheck{id: id}
	w.checks[name] = c
	var bound any
	if host != "" {
		bound = w.host(host).id
	}
	w.exec("INSERT INTO checks (id, name, type, target, host_id) VALUES (?, ?, 'icmp', 'example.test', ?)", id, name, bound)
	return c
}

func (w *world) push(h *simHost) {
	w.t.Helper()
	newest := w.sample(h)
	if h.behind > sampleMaxAge {
		newest = nil
	}
	w.engine.Poke(h.id, newest)
	w.evaluate(false)
}

func (h *simHost) volume(mount string, pct float64) proto.Disk {
	used := int64(pct * 100)
	d := proto.Disk{Mount: mount, TotalBytes: 10000, UsedBytes: &used}
	if !h.noFree {
		free := max(10000-used-int64(h.reserved*100), 0)
		d.FreeBytes = &free
	}
	return d
}

func (w *world) reading(h *simHost) *proto.Sample {
	total, available := int64(1000), int64(h.mem*10)
	uptime, cpu := int64((w.clock.Elapsed()-h.booted)/time.Second), h.cpu
	disks := []proto.Disk{h.volume("/var", h.disk)}
	for _, mount := range slices.Sorted(maps.Keys(h.extra)) {
		disks = append(disks, h.volume(mount, h.extra[mount]))
	}
	if h.hung {
		disks = nil
	}
	return &proto.Sample{TS: w.clock.Now().Add(-h.behind).Truncate(time.Second), CPUPct: &cpu, MemTotalBytes: &total, MemAvailableBytes: &available,
		UptimeSeconds: &uptime, Disks: disks}
}

func (w *world) sample(h *simHost) *proto.Sample {
	w.t.Helper()
	s := w.reading(h)
	if err := w.db.Metrics.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
		if _, err := storemetrics.InsertSample(context.Background(), tx, h.id, s.TS.Unix(), s); err != nil {
			return err
		}
		return storemetrics.InsertDisks(context.Background(), tx, h.id, s.TS.Unix(), s.Disks)
	}); err != nil {
		w.t.Fatal(err)
	}
	now := w.clock.Now().Unix()
	w.metric(`INSERT INTO host_presence (host_id, first_seen_at, last_seen_at, reported_interval_seconds) VALUES (?1, ?2, ?2, ?3)
		ON CONFLICT (host_id) DO UPDATE SET first_seen_at = coalesce(first_seen_at, ?2), last_seen_at = ?2, reported_interval_seconds = ?3`,
		h.id, now, int(h.every/time.Second))
	return s
}

func (w *world) probe(c *simCheck) {
	if c.failing {
		c.fails, c.passes = c.fails+1, 0
	} else {
		c.fails, c.passes = 0, c.passes+1
	}
	w.storeCheck(c)
}

func (w *world) storeCheck(c *simCheck) {
	w.metric(`INSERT INTO check_state (check_id, state_since, consecutive_failures, consecutive_successes, last_result_at) VALUES (?1, ?2, ?3, ?4, ?2)
		ON CONFLICT (check_id) DO UPDATE SET consecutive_failures = ?3, consecutive_successes = ?4, last_result_at = ?2`,
		c.id, w.clock.Now().Unix(), c.fails, c.passes)
}

func (w *world) evaluate(tick bool) {
	w.t.Helper()
	if err := w.engine.Evaluate(context.Background(), tick); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) forecast() {
	w.t.Helper()
	if err := w.engine.Forecast(context.Background()); err != nil {
		w.t.Fatal(err)
	}
}

func sorted[T any](m map[string]*T) (out []*T) {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		out = append(out, m[name])
	}
	return out
}

func (w *world) wait(d time.Duration) {
	w.t.Helper()
	for end := w.clock.Elapsed() + d; w.clock.Elapsed() < end; {
		w.clock.Advance(time.Second)
		now := w.clock.Elapsed()
		for _, c := range sorted(w.checks) {
			if c.runs && now >= c.due {
				w.probe(c)
				c.due = now + 30*time.Second
			}
		}
		for _, h := range sorted(w.hosts) {
			if w.fitting {
				h.every = time.Minute
			}
			if h.up && now >= h.due {
				h.due = now + h.every
				w.push(h)
			}
		}
		if w.fitting && now >= w.nextFit {
			w.nextFit = now + time.Minute
			w.forecast()
		}
		if now >= w.nextRun {
			w.nextRun = now + 15*time.Second
			if w.fitting {
				w.nextRun = now + gapLimit
			}
			w.evaluate(true)
		}
	}
}

func (w *world) group(name string) string {
	w.t.Helper()
	id := "grp_" + strings.Repeat("0", 26-len(name)) + name
	w.exec("INSERT INTO groups (id, name) VALUES (?, ?) ON CONFLICT DO NOTHING", id, name)
	return id
}

func (w *world) rule(preset string) string {
	w.t.Helper()
	found := w.column("SELECT id FROM alert_rules WHERE preset_key = ?1 OR id = ?1", preset)
	if len(found) != 1 {
		w.t.Fatal("no rule", preset)
	}
	return found[0]
}

func (w *world) only(presets ...string) {
	w.t.Helper()
	w.exec("UPDATE alert_rules SET enabled = 0")
	for _, p := range presets {
		w.exec("UPDATE alert_rules SET enabled = 1 WHERE id = ?", w.rule(p))
	}
}

func (w *world) newRule(kind, urgency, params string, forSeconds int) string {
	id := ids.New(ids.Rule, w.clock.Now())
	scope := "all"
	if kind == "backup_stale" {
		scope = "hub"
	}
	w.exec("INSERT INTO alert_rules (id, name, kind, urgency, scope_type, params_json, for_seconds) VALUES (?, ?, ?, ?, ?, ?, ?)",
		id, kind+" "+urgency, kind, urgency, scope, params, forSeconds)
	return id
}

func (w *world) closing(reason, event string) storeconfig.Closing {
	return storeconfig.Closing{Reason: reason, Event: event, Text: "closed by the admin", ActorLabel: "admin", At: w.clock.Now()}
}

func (w *world) admin(fn func(tx *sqlitex.Tx) ([]storeconfig.IncidentRef, error)) {
	w.t.Helper()
	var closed []storeconfig.IncidentRef
	if err := w.db.Hostwatch.Writer.Do(context.Background(), func(tx *sqlitex.Tx) (err error) {
		closed, err = fn(tx)
		return err
	}); err != nil {
		w.t.Fatal(err)
	}
	w.engine.Closed(context.Background(), closed)
}

func (w *world) pause(name string) {
	h := w.host(name)
	w.admin(func(tx *sqlitex.Tx) ([]storeconfig.IncidentRef, error) {
		if _, err := tx.Exec("UPDATE hosts SET paused_at = ? WHERE id = ?", w.clock.Now().Unix(), h.id); err != nil {
			return nil, err
		}
		defer w.engine.Reset(h.id)
		return storeconfig.CloseHostIncidents(context.Background(), tx, h.id, w.closing("host_paused", "resolved"))
	})
}

func (w *world) resume(name string) {
	h := w.host(name)
	w.admin(func(tx *sqlitex.Tx) ([]storeconfig.IncidentRef, error) {
		defer w.engine.Resume(h.id)
		_, err := tx.Exec("UPDATE hosts SET paused_at = NULL WHERE id = ?", h.id)
		return nil, err
	})
}

func (w *world) deleteHost(name string) {
	h := w.host(name)
	w.admin(func(tx *sqlitex.Tx) ([]storeconfig.IncidentRef, error) {
		closed, err := storeconfig.CloseHostIncidents(context.Background(), tx, h.id, w.closing("host_deleted", "host_deleted"))
		if err != nil {
			return nil, err
		}
		defer w.engine.Reset(h.id)
		_, err = tx.Exec("DELETE FROM hosts WHERE id = ?", h.id)
		return closed, err
	})
	delete(w.hosts, name)
}

func (w *world) enable(preset string, on bool) {
	id := w.rule(preset)
	w.admin(func(tx *sqlitex.Tx) ([]storeconfig.IncidentRef, error) {
		var closed []storeconfig.IncidentRef
		var err error
		if !on {
			if closed, err = storeconfig.CloseRuleIncidents(context.Background(), tx, id, w.closing("rule_disabled", "resolved")); err != nil {
				return nil, err
			}
		}
		defer w.engine.Reset(id)
		_, err = tx.Exec("UPDATE alert_rules SET enabled = ? WHERE id = ?", on, id)
		return closed, err
	})
}

func (w *world) subject(name string) string {
	switch {
	case w.hosts[name] != nil:
		return "host:" + w.hosts[name].id
	case w.checks[name] != nil:
		return "check:" + w.checks[name].id
	}
	return name
}

func (w *world) key(preset, subject string) string { return w.rule(preset) + "|" + w.subject(subject) }

func (w *world) resolve(preset, subject string) {
	w.t.Helper()
	w.exec(`UPDATE incidents SET status = 'resolved', resolved_at = ?, resolve_reason = 'manual', manual_latch = 1
		WHERE ? IN (dedup_key, substr(dedup_key, 1, instr(dedup_key, '|mount:') - 1)) AND status IN ('open', 'ack')`, w.clock.Now().Unix(), w.key(preset, subject))
}

func (w *world) reopen(preset, subject string) {
	w.t.Helper()
	w.exec(`UPDATE incidents SET status = 'open', resolved_at = NULL, resolve_reason = NULL, manual_latch = 0
		WHERE id = (SELECT id FROM incidents WHERE ? IN (dedup_key, substr(dedup_key, 1, instr(dedup_key, '|mount:') - 1)) ORDER BY opened_at DESC, id DESC LIMIT 1)`, w.key(preset, subject))
}

func (w *world) incidents(preset, subject string) []string {
	w.t.Helper()
	return w.column(`SELECT status || coalesce(' ' || resolve_reason, '') FROM incidents WHERE ? IN (dedup_key, substr(dedup_key, 1, instr(dedup_key, '|mount:') - 1)) ORDER BY opened_at, id`,
		w.key(preset, subject))
}

func (w *world) timeline(preset, subject string) string {
	w.t.Helper()
	return strings.Join(w.column(`SELECT e.type FROM incident_events e JOIN incidents i ON i.id = e.incident_id WHERE ? IN (i.dedup_key, substr(i.dedup_key, 1, instr(i.dedup_key, '|mount:') - 1))
		ORDER BY e.ts, e.type <> 'opened', e.id`, w.key(preset, subject)), ",")
}

func (w *world) summary() []string {
	w.t.Helper()
	return w.column(`SELECT rule_kind || ' ' || coalesce(host_name, '-') || ' ' || coalesce(check_name, '-') || ' ' || status || ' ' ||
		coalesce(resolve_reason, '-') || ' ' || (SELECT coalesce(group_concat(type || coalesce(meta_json ->> 'rule_name', ''), ',' ORDER BY type, meta_json ->> 'check_id', meta_json ->> 'rule_id'), '') FROM incident_events WHERE incident_id = i.id)
		FROM incidents i ORDER BY 1`)
}

func (w *world) state(preset string) string {
	w.t.Helper()
	id := w.rule(preset)
	pending, noData := w.engine.Condition(id)
	out := "ok"
	switch {
	case len(w.column("SELECT id FROM incidents WHERE rule_id = ? AND status IN ('open', 'ack')", id)) > 0:
		out = "firing"
	case pending:
		out = "pending"
	}
	if noData {
		out += " no_data"
	}
	return out
}

func number(t testing.TB, s string) float64 {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func duration(t testing.TB, s string) time.Duration {
	d, err := time.ParseDuration(s)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func (w *world) step(line string, check bool) {
	w.t.Helper()
	f := strings.Fields(line)
	switch f[0] {
	case "only":
		w.only(f[1:]...)
	case "host":
		w.host(f[1])
	case "check":
		c := w.check(f[1], f[2])
		c.runs = true
	case "up":
		h := w.host(f[1])
		h.up, h.due = true, w.clock.Elapsed()
	case "down":
		w.host(f[1]).up = false
	case "cpu":
		w.host(f[1]).cpu = number(w.t, f[2])
	case "disk":
		w.host(f[1]).disk = number(w.t, f[2])
	case "mem":
		w.host(f[1]).mem = number(w.t, f[2])
	case "reboot":
		w.host(f[1]).booted = w.clock.Elapsed()
	case "failing":
		w.checks[f[1]].failing = true
	case "passing":
		w.checks[f[1]].failing = false
	case "move":
		w.exec("UPDATE hosts SET group_id = ? WHERE id = ?", w.group(f[2]), w.host(f[1]).id)
	case "scope":
		w.exec("UPDATE alert_rules SET scope_type = 'group', scope_id = ? WHERE id = ?", w.group(f[2]), w.rule(f[1]))
	case "https":
		w.exec("UPDATE checks SET type = 'http', target = 'https://example.test' WHERE id = ?", w.checks[f[1]].id)
	case "cert":
		w.metric("UPDATE check_state SET tls_days_left = ? WHERE check_id = ?", int(number(w.t, f[2])), w.checks[f[1]].id)
	case "backup":
		w.exec("UPDATE backup_settings SET last_success_at = ?", w.clock.Now().Add(-duration(w.t, f[1])).Unix())
	case "wait":
		w.wait(duration(w.t, f[1]))
	case "sleep":
		w.clock.Jump(duration(w.t, f[1]))
	case "restart":
		w.restart()
	case "pause":
		w.pause(f[1])
	case "resume":
		w.resume(f[1])
	case "delete":
		w.deleteHost(f[1])
	case "disable", "enable":
		w.enable(f[1], f[0] == "enable")
	case "resolve":
		w.resolve(f[1], f[2])
	case "reopen":
		w.reopen(f[1], f[2])
	case "expect":
		if !check {
			return
		}
		var got, want string
		switch f[1] {
		case "state":
			got, want = w.state(f[2]), strings.Join(f[3:], " ")
		case "events":
			got, want = w.timeline(f[2], f[3]), f[4]
		default:
			got, want = strings.Join(w.incidents(f[1], f[2]), "; "), strings.Join(f[3:], " ")
			if want == "none" {
				want = ""
			}
		}
		if got != want {
			w.t.Errorf("%s: got %q\n%s", line, got, strings.Join(w.summary(), "\n"))
		}
	default:
		w.t.Fatal("unknown step", line)
	}
}
