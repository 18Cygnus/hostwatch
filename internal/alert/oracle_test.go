package alert

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/ingest"
	"github.com/18cygnus/hostwatch/internal/proto"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

var traces = flag.String("oracle", "", "extra traces of the model to replay, comma separated")

var oraclePairs = []string{"offline:h1", "cpu:h1", "mem:h1", "probe:c1", "page:c1", "cert:c1", "offline:h2", "cpu:h2",
	"mem:h2", "probe:c2", "slow:h3", "probe:c3", "probe:c4", "cert:c4"}

var oracleRules = []struct {
	name, kind, urgency, scope, target, params string
	forSeconds                                 int
}{
	{"offline", "host_offline", "today", "group", "main", `{"recover_samples":2}`, 60},
	{"slow", "host_offline", "wake", "group", "slow", `{"recover_samples":2}`, 315},
	{"cpu", "metric_threshold", "today", "group", "main", `{"metric":"cpu","op":"gt","threshold":90,"clear":80,"recover_for_seconds":30}`, 30},
	{"mem", "metric_threshold", "wake", "group", "main", `{"metric":"mem_available","op":"lt","threshold":10,"clear":15,"recover_for_seconds":0}`, 0},
	{"probe", "check_failing", "today", "group", "main", `{"fail_count":2,"recover_count":2}`, 0},
	{"page", "check_failing", "wake", "check", "c1", `{"fail_count":2,"recover_count":2}`, 0},
	{"cert", "cert_expiry", "today", "group", "main", `{"days_left":14}`, 0},
}

const holdsTheModelGraceAt120s = "h4"

var oracleHosts = []struct {
	name, group string
	interval    int
}{{"h1", "main", 15}, {"h2", "main", 30}, {"h3", "slow", 15}, {holdsTheModelGraceAt120s, "away", 30}}

var oracleChecks = []struct{ name, host, target string }{{"c1", "h1", "https://example.test"}, {"c2", "h2", "http://example.test"},
	{"c3", "h3", "http://example.test"}, {"c4", "", "https://example.test"}}

func pad(prefix, name string) string { return prefix + strings.Repeat("0", 26-len(name)) + name }

func oracleID(name string) string {
	switch name[0] {
	case 'h':
		return pad("hst_", name)
	case 'c':
		if len(name) == 2 {
			return pad("chk_", name)
		}
	}
	return pad("rul_", name)
}

type oracle struct {
	*world
	ingest *ingest.Service
	fails  map[string][2]int
	mounts []string
}

func (o *oracle) keys(pair string) (out []string) {
	if len(o.mounts) == 0 || !strings.HasPrefix(pair, "cpu:") {
		return []string{dedup(pair)}
	}
	for _, mount := range o.mounts {
		out = append(out, dedup(pair)+mountKey+mount)
	}
	return out
}

func (o *oracle) boot() {
	o.t.Helper()
	log := slog.New(slog.DiscardHandler)
	service, err := ingest.New(context.Background(), o.db, o.clock, log)
	if err != nil {
		o.t.Fatal(err)
	}
	o.engine, o.ingest = New(o.db, o.clock, o.clock, func(string, any) {}, log), service
	service.Alerts = o.engine
}

func (o *oracle) hub() {
	o.t.Helper()
	for _, table := range []string{"incidents", "alert_rules", "checks", "hosts", "groups WHERE is_system = 0"} {
		o.exec("DELETE FROM " + table)
	}
	for _, table := range []string{"host_samples", "host_disks_1m", "host_rollups_1m", "host_presence", "check_state", "hub_events"} {
		o.metric("DELETE FROM " + table)
	}
	o.clock = clock.NewFake(testkit.Epoch)
	o.fails = map[string][2]int{}
	for _, g := range []string{"main", "slow", "away"} {
		o.exec("INSERT INTO groups (id, name) VALUES (?, ?)", pad("grp_", g), g)
	}
	for i, h := range oracleHosts {
		o.exec("INSERT INTO hosts (id, name, group_id, agent_secret_hash, created_at) VALUES (?, ?, ?, ?, ?)",
			oracleID(h.name), h.name, pad("grp_", h.group), fmt.Sprintf("%064d", i), testkit.Epoch.Unix())
		o.metric("INSERT INTO host_presence (host_id, last_seen_at, reported_interval_seconds) VALUES (?, ?, ?)",
			oracleID(h.name), testkit.Epoch.Unix(), h.interval)
	}
	for _, c := range oracleChecks {
		var host any
		if c.host != "" {
			host = oracleID(c.host)
		}
		o.exec("INSERT INTO checks (id, name, type, target, host_id, group_id) VALUES (?, ?, 'http', ?, ?, ?)",
			oracleID(c.name), c.name, c.target, host, pad("grp_", "main"))
	}
	for _, r := range oracleRules {
		target := pad("grp_", r.target)
		if r.scope == "check" {
			target = oracleID(r.target)
		}
		o.exec("INSERT INTO alert_rules (id, name, kind, urgency, scope_type, scope_id, params_json, for_seconds) VALUES (?, ?, ?, ?, ?, ?, ?, ?)",
			oracleID(r.name), r.name, r.kind, r.urgency, r.scope, target, r.params, r.forSeconds)
	}
	if len(o.mounts) > 0 {
		o.exec("UPDATE alert_rules SET params_json = replace(params_json, '\"cpu\"', '\"disk\"') WHERE id = ?", oracleID("cpu"))
	}
	o.boot()
}

func dedup(pair string) string {
	rule, subject, _ := strings.Cut(pair, ":")
	kind := "host"
	if subject[0] == 'c' {
		kind = "check"
	}
	return oracleID(rule) + "|" + kind + ":" + oracleID(subject)
}

func (o *oracle) one(query string, args ...any) string {
	o.t.Helper()
	found := o.column(query, args...)
	if len(found) == 0 {
		return ""
	}
	return found[0]
}

func (o *oracle) snapshot() string {
	o.t.Helper()
	rows := o.column(`SELECT dedup_key || ' ' || status || ' ' || coalesce(resolve_reason, '-') || ' ' || manual_latch
		FROM incidents ORDER BY rowid`)
	held := o.column(`SELECT meta_json ->> 'rule_id' || '|' || coalesce('check:' || (meta_json ->> 'check_id'), 'host:' || (meta_json ->> 'host_id'))
		FROM incident_events WHERE type = 'held_back'`)
	out, known := make([]string, len(oraclePairs)), map[string]bool{}
	state := func(key string) string {
		count, latest, latch := 0, "", ""
		known[key] = true
		for _, row := range rows {
			f := strings.Fields(row)
			if f[0] != key {
				continue
			}
			count++
			if f[3] == "1" {
				latch = "!"
			}
			switch {
			case f[1] != "resolved":
				latest = f[1]
			case f[2] == "rule_disabled" || f[2] == "rule_deleted":
				latest = "rule"
			case f[2] == "out_of_scope":
				latest = "scope"
			case strings.HasPrefix(f[2], "host_") || strings.HasPrefix(f[2], "check_"):
				latest = "subject"
			default:
				latest = f[2]
			}
		}
		if count == 0 {
			return "0"
		}
		return strconv.Itoa(count) + latest + latch
	}
	for i, pair := range oraclePairs {
		var disks []string
		for _, key := range o.keys(pair) {
			disks = append(disks, state(key))
		}
		out[i] = strings.Join(slices.Compact(disks), "≠")
		known[dedup(pair)] = true
		if n := len(slices.DeleteFunc(slices.Clone(held), func(h string) bool { return h != dedup(pair) })); n > 0 {
			out[i] += "+" + strconv.Itoa(n)
		}
	}
	for _, row := range slices.Concat(rows, held) {
		if key := strings.Fields(row)[0]; !known[key] {
			out = append(out, key)
		}
	}
	return strings.Join(out, " ")
}

func (o *oracle) totals() string {
	o.t.Helper()
	out := make([]string, len(oraclePairs))
	for i, pair := range oraclePairs {
		var disks []string
		for _, key := range o.keys(pair) {
			count := func(event string) string {
				return o.one(`SELECT count(*) FROM incident_events e JOIN incidents i ON i.id = e.incident_id
					WHERE i.dedup_key = ? AND e.type = ?`, key, event)
			}
			disks = append(disks, count("opened")+"/"+count("recovered"))
		}
		out[i] = strings.Join(slices.Compact(disks), "≠")
	}
	return strings.Join(out, " ")
}

func (o *oracle) request(host string, at time.Time) *proto.PushRequest {
	interval := 0
	for _, h := range oracleHosts {
		if h.name == host {
			interval = h.interval
		}
	}
	return &proto.PushRequest{ProtocolVersion: 1, AgentVersion: "0.1.0", SentAt: o.clock.Now(), IntervalSeconds: interval,
		Host: proto.HostInfo{Hostname: host, Arch: "amd64", Cores: 1}, Samples: []proto.Sample{{TS: at}}}
}

func (o *oracle) push(host string, values map[string]string) {
	o.t.Helper()
	number := map[string]float64{"cpu=bad": 95, "cpu=mid": 85, "cpu=safe": 70, "mem=bad": 50, "mem=mid": 120, "mem=safe": 500}
	request := o.request(host, o.clock.Now())
	sample := &request.Samples[0]
	if cpu, ok := number["cpu="+values["cpu"]]; ok {
		sample.CPUPct = &cpu
		for _, mount := range o.mounts {
			used := int64(cpu * 100)
			sample.Disks = append(sample.Disks, proto.Disk{Mount: mount, TotalBytes: 10000, UsedBytes: &used})
		}
	}
	if available, ok := number["mem="+values["mem"]]; ok {
		total, free := int64(1000), int64(available)
		sample.MemTotalBytes, sample.MemAvailableBytes = &total, &free
	}
	o.deliver(host, request, nil)
}

func (o *oracle) deliver(host string, request *proto.PushRequest, want error) {
	o.t.Helper()
	_, err := o.ingest.Push(context.Background(), oracleID(host), "192.0.2.10", o.clock.Now(), request)
	if !errors.Is(err, want) {
		o.t.Fatal(host, err)
	}
	if err != nil {
		o.ingest.Poke(oracleID(host), nil)
	}
}

func (o *oracle) report(host string) {
	o.t.Helper()
	bad, total := 99.0, int64(1000)
	at, want := o.clock.Now().Add(-11*time.Minute), error(nil)
	if o.clock.Now().Unix()%2 == 0 && o.lastReport(host) != "" {
		at, want = o.clock.Now().Add(11*time.Minute), ingest.ErrInvalidTimestamp
	}
	request := o.request(host, at)
	request.Samples[0].CPUPct, request.Samples[0].MemTotalBytes, request.Samples[0].MemAvailableBytes = &bad, &total, new(int64)
	o.deliver(host, request, want)
}

func (o *oracle) lastReport(host string) string {
	o.t.Helper()
	return o.metricColumn("SELECT coalesce(first_seen_at, '') FROM host_presence WHERE host_id = ?", oracleID(host))[0]
}

func (o *oracle) act(fn func(*sqlitex.Tx) ([]storeconfig.IncidentRef, error)) {
	o.t.Helper()
	o.admin(fn)
}

func (o *oracle) ruleAction(name, action string) {
	id, ctx := oracleID(name), context.Background()
	enabled := o.one("SELECT enabled FROM alert_rules WHERE id = ?", id)
	if enabled == "" || action == "off" && enabled == "0" || action == "on" && enabled == "1" {
		return
	}
	o.act(func(tx *sqlitex.Tx) (closed []storeconfig.IncidentRef, err error) {
		defer o.engine.Reset(id)
		switch action {
		case "on":
			_, err = tx.Exec("UPDATE alert_rules SET enabled = 1 WHERE id = ?", id)
		case "off":
			if closed, err = storeconfig.CloseRuleIncidents(ctx, tx, id, o.closing("rule_disabled", "resolved")); err == nil {
				_, err = tx.Exec("UPDATE alert_rules SET enabled = 0 WHERE id = ?", id)
			}
		default:
			if closed, err = storeconfig.CloseRuleIncidents(ctx, tx, id, o.closing("rule_deleted", "resolved")); err == nil {
				err = storeconfig.DeleteAlertRule(ctx, tx, id)
			}
		}
		return closed, err
	})
}

func (o *oracle) subjectAction(table, name, action string) {
	id, ctx := oracleID(name), context.Background()
	paused := o.one("SELECT paused_at IS NOT NULL FROM "+table+" WHERE id = ?", id)
	if paused == "" || action == "pause" && paused == "1" || action == "resume" && paused == "0" {
		return
	}
	host := table == "hosts"
	o.act(func(tx *sqlitex.Tx) (closed []storeconfig.IncidentRef, err error) {
		closeSubject, noun := storeconfig.CloseCheckIncidents, "check"
		if host {
			closeSubject, noun = storeconfig.CloseHostIncidents, "host"
		}
		switch action {
		case "resume":
			_, err = tx.Exec("UPDATE "+table+" SET paused_at = NULL WHERE id = ?", id)
			if host {
				o.engine.Resume(id)
			} else {
				o.engine.Reset(id)
			}
		case "pause":
			if closed, err = closeSubject(ctx, tx, id, o.closing(noun+"_paused", "resolved")); err == nil {
				_, err = tx.Exec("UPDATE "+table+" SET paused_at = ? WHERE id = ?", o.clock.Now().Unix(), id)
			}
			o.engine.Reset(id)
		default:
			closed, err = closeSubject(ctx, tx, id, o.closing(noun+"_deleted", noun+"_deleted"))
			if err == nil {
				var scoped []storeconfig.IncidentRef
				scoped, err = storeconfig.CloseRuleIncidents(ctx, tx, id, o.closing("rule_disabled", "resolved"))
				closed = append(closed, scoped...)
			}
			if err == nil {
				_, err = tx.Exec("DELETE FROM "+table+" WHERE id = ?", id)
			}
			o.engine.Reset(id)
		}
		return closed, err
	})
}

func (o *oracle) covered(pair string) bool {
	rule, subject, _ := strings.Cut(pair, ":")
	table, judged := "hosts", "NOT (r.kind = 'host_offline' AND r.ignore_no_data)"
	if subject[0] == 'c' {
		table, judged = "checks", "(r.kind <> 'cert_expiry' OR s.target GLOB 'https://*')"
	}
	return o.one(`SELECT 1 FROM alert_rules r JOIN `+table+` s ON s.id = ? WHERE r.id = ? AND r.enabled AND s.paused_at IS NULL
		AND (r.scope_type = 'check' AND r.scope_id = s.id OR r.scope_type = 'group' AND r.scope_id = s.group_id) AND `+judged,
		oracleID(subject), oracleID(rule)) != ""
}

func (o *oracle) incidentAction(action, pair string) {
	for _, key := range o.keys(pair) {
		o.incidentActionOn(action, pair, key)
	}
}

func (o *oracle) incidentActionOn(action, pair, key string) {
	latest := o.one("SELECT id || ' ' || status FROM incidents WHERE dedup_key = ? ORDER BY rowid DESC", key)
	id, status, _ := strings.Cut(latest, " ")
	switch {
	case action == "close" && (status == "open" || status == "ack"):
		o.exec("UPDATE incidents SET status = 'resolved', resolve_reason = 'manual', resolved_at = ?, manual_latch = 1 WHERE id = ?",
			o.clock.Now().Unix(), id)
	case action == "ack" && status == "open":
		o.exec("UPDATE incidents SET status = 'ack', acked_at = ? WHERE id = ?", o.clock.Now().Unix(), id)
	case action == "reopen" && status == "resolved" && o.covered(pair):
		o.exec("UPDATE incidents SET manual_latch = 0 WHERE dedup_key = ?", key)
		o.exec("UPDATE incidents SET status = 'open', resolved_at = NULL, resolve_reason = NULL WHERE id = ?", id)
	}
}

func (o *oracle) play(line string) {
	o.t.Helper()
	f := strings.Fields(line)
	seconds := func() time.Duration { return time.Duration(number(o.t, f[1])) * time.Second }
	switch f[0] {
	case "wait":
		o.clock.Advance(seconds())
	case "clock":
		o.clock.Jump(seconds())
	case "kill":
		o.clock.Advance(seconds())
		o.boot()
	case "tick":
		if len(f) > 1 {
			o.t.Fatal("traces with failing judgements need a hook the engine does not have", line)
		}
		o.evaluate(true)
	case "push", "send":
		values := map[string]string{}
		for _, arg := range f[2:] {
			key, value, _ := strings.Cut(arg, "=")
			values[key] = value
		}
		if slices.Contains(f, "old") {
			o.report(f[1])
		} else {
			o.push(f[1], values)
		}
		if f[0] == "push" {
			o.evaluate(false)
		}
	case "report":
		o.report(f[1])
		o.evaluate(false)
	case "ignore":
		o.exec("UPDATE alert_rules SET ignore_no_data = ? WHERE id = ?", f[2] == "on", oracleID(f[1]))
	case "target":
		o.exec("UPDATE checks SET target = ? WHERE id = ?", f[2]+"://example.test", oracleID(f[1]))
	case "cert":
		if o.one("SELECT 1 FROM checks WHERE id = ?", oracleID(f[1])) != "" {
			o.metric(`INSERT INTO check_state (check_id, state_since, tls_days_left) VALUES (?1, 0, ?2)
				ON CONFLICT (check_id) DO UPDATE SET tls_days_left = ?2`, oracleID(f[1]), map[string]any{"bad": 3, "mid": 14, "safe": 60}[f[2]])
		}
	case "probe":
		n := o.fails[f[1]]
		if f[2] == "ok" {
			n = [2]int{0, n[1] + 1}
		} else {
			n = [2]int{n[0] + 1, 0}
		}
		o.fails[f[1]] = n
		if o.one("SELECT 1 FROM checks WHERE id = ?", oracleID(f[1])) != "" {
			o.metric(`INSERT INTO check_state (check_id, state_since, consecutive_failures, consecutive_successes, last_result_at) VALUES (?1, 0, ?2, ?3, 1)
				ON CONFLICT (check_id) DO UPDATE SET consecutive_failures = ?2, consecutive_successes = ?3, last_result_at = 1`, oracleID(f[1]), n[0], n[1])
		}
	case "rule":
		o.ruleAction(f[1], f[2])
	case "host":
		o.subjectAction("hosts", f[1], f[2])
	case "check":
		o.subjectAction("checks", f[1], f[2])
	case "move":
		group, table := "main", "hosts"
		if f[1] == "h3" {
			group = "slow"
		}
		if f[1][0] == 'c' {
			table = "checks"
		}
		if f[2] == "away" {
			group = "away"
		}
		o.exec("UPDATE "+table+" SET group_id = ? WHERE id = ?", pad("grp_", group), oracleID(f[1]))
	case "close", "reopen", "ack":
		o.incidentAction(f[0], f[1])
	default:
		o.t.Fatal("unknown event", line)
	}
}

type sequence struct {
	name  string
	lines []string
}

func sequences(t *testing.T, path string) (out []sequence) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(data)) {
		line = strings.TrimSpace(line)
		if name, ok := strings.CutPrefix(line, "seq "); ok {
			out = append(out, sequence{name: filepath.Base(path) + ":" + name})
		} else if line != "" {
			out[len(out)-1].lines = append(out[len(out)-1].lines, line)
		}
	}
	if len(out) == 0 {
		t.Fatal("nothing to check in", path)
	}
	return out
}

func (o *oracle) replay(s sequence) {
	o.t.Helper()
	o.hub()
	want := ""
	for n, line := range s.lines {
		event, state, _ := strings.Cut(line, "|")
		event, state = strings.TrimSpace(event), strings.TrimSpace(state)
		if event == "end" {
			if got := o.totals(); got != state {
				o.t.Errorf("%s: end\n model %s\n engine %s", s.name, state, got)
			}
			continue
		}
		if state != "" {
			want = state
		}
		o.play(event)
		if got := o.snapshot(); got != want {
			o.t.Errorf("%s: line %d: %s\n model  %s\n engine %s\n after: %s", s.name, n+1, event, want, got, strings.Join(events(s.lines[:n+1]), "; "))
			return
		}
	}
}

func events(lines []string) (out []string) {
	for _, line := range lines {
		event, _, _ := strings.Cut(line, "|")
		out = append(out, strings.TrimSpace(event))
	}
	return out
}

func TestFR_ALERT_04_L2_02_TheEngineFollowsTheModelTraces(t *testing.T) {
	followTheModel(t, nil)
}

func TestFR_ALERT_04_L10_1_TheModelTracesHoldForEveryDiskOfAHost(t *testing.T) {
	oneGoroutine(t)
	followTheModel(t, []string{"/", "/data"})
}

func followTheModel(t *testing.T, mounts []string) {
	paths := []string{"testdata/oracle/scenarios.txt", "testdata/oracle/corpus-repo.txt"}
	if *traces != "" {
		paths = append(paths, strings.Split(*traces, ",")...)
	}
	var all []sequence
	for _, path := range paths {
		for i, s := range sequences(t, path) {
			if !raceBuild || i%8 == 0 || strings.HasSuffix(path, "scenarios.txt") {
				all = append(all, s)
			}
		}
	}
	workers := runtime.GOMAXPROCS(0)
	for w := range workers {
		t.Run(strconv.Itoa(w), func(t *testing.T) {
			t.Parallel()
			o := &oracle{mounts: mounts, world: &world{t: t, db: memoryDB(t), hosts: map[string]*simHost{}, checks: map[string]*simCheck{}}}
			for i := w; i < len(all) && !t.Failed(); i += workers {
				o.replay(all[i])
			}
		})
	}
}
