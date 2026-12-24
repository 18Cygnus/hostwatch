package alert

import (
	"context"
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
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

var traces = flag.String("oracle", "", "extra traces of the model to replay, comma separated")

var oraclePairs = []string{"offline:h1", "cpu:h1", "mem:h1", "probe:c1", "page:c1", "offline:h2", "cpu:h2", "mem:h2", "probe:c2",
	"slow:h3", "probe:c3", "probe:c4"}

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
}

var oracleHosts = []struct {
	name, group string
	interval    int
}{{"h1", "main", 15}, {"h2", "main", 30}, {"h3", "slow", 15}, {"h4", "away", 30}}

var oracleChecks = []struct{ name, host string }{{"c1", "h1"}, {"c2", "h2"}, {"c3", "h3"}, {"c4", ""}}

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
	fails map[string][2]int
}

func (o *oracle) boot() {
	o.engine = New(o.db, o.clock, o.clock, func(string, any) {}, slog.New(slog.DiscardHandler))
}

func (o *oracle) hub() {
	o.t.Helper()
	for _, table := range []string{"incidents", "alert_rules", "checks", "hosts", "groups WHERE is_system = 0"} {
		o.exec("DELETE FROM " + table)
	}
	for _, table := range []string{"host_samples", "host_presence", "check_state", "hub_events"} {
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
		o.exec("INSERT INTO checks (id, name, type, target, host_id, group_id) VALUES (?, ?, 'icmp', 'example.test', ?, ?)",
			oracleID(c.name), c.name, host, pad("grp_", "main"))
	}
	for _, r := range oracleRules {
		target := pad("grp_", r.target)
		if r.scope == "check" {
			target = oracleID(r.target)
		}
		o.exec("INSERT INTO alert_rules (id, name, kind, urgency, scope_type, scope_id, params_json, for_seconds) VALUES (?, ?, ?, ?, ?, ?, ?, ?)",
			oracleID(r.name), r.name, r.kind, r.urgency, r.scope, target, r.params, r.forSeconds)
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
	out := make([]string, len(oraclePairs))
	for i, pair := range oraclePairs {
		key, count, latest, latch := dedup(pair), 0, "", ""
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
		out[i] = "0"
		if count > 0 {
			out[i] = strconv.Itoa(count) + latest + latch
		}
		if n := len(slices.DeleteFunc(slices.Clone(held), func(h string) bool { return h != key })); n > 0 {
			out[i] += "+" + strconv.Itoa(n)
		}
	}
	return strings.Join(out, " ")
}

func (o *oracle) totals() string {
	o.t.Helper()
	out := make([]string, len(oraclePairs))
	for i, pair := range oraclePairs {
		count := func(event string) string {
			return o.one(`SELECT count(*) FROM incident_events e JOIN incidents i ON i.id = e.incident_id
				WHERE i.dedup_key = ? AND e.type = ?`, dedup(pair), event)
		}
		out[i] = count("opened") + "/" + count("recovered")
	}
	return strings.Join(out, " ")
}

func (o *oracle) push(host string, values map[string]string) {
	o.t.Helper()
	number := map[string]any{"cpu=bad": 95, "cpu=mid": 85, "cpu=safe": 70, "mem=bad": 50, "mem=mid": 120, "mem=safe": 500}
	now := o.clock.Now().Unix()
	o.metric("DELETE FROM host_samples WHERE host_id = ?", oracleID(host))
	o.metric(`INSERT INTO host_samples (host_id, ts, agent_ts, cpu_pct, mem_total_bytes, mem_available_bytes) VALUES (?1, ?2, ?2, ?3, 1000, ?4)`,
		oracleID(host), now, number["cpu="+values["cpu"]], number["mem="+values["mem"]])
	o.metric("UPDATE host_presence SET first_seen_at = coalesce(first_seen_at, ?), last_seen_at = ? WHERE host_id = ?", now, now, oracleID(host))
	o.engine.Poke(oracleID(host))
	o.evaluate(false)
}

func (o *oracle) act(fn func(*sqlitex.Tx) ([]storeconfig.ClosedIncident, error)) {
	o.t.Helper()
	o.admin(fn)
}

func (o *oracle) ruleAction(name, action string) {
	id, ctx := oracleID(name), context.Background()
	enabled := o.one("SELECT enabled FROM alert_rules WHERE id = ?", id)
	if enabled == "" || action == "off" && enabled == "0" || action == "on" && enabled == "1" {
		return
	}
	o.act(func(tx *sqlitex.Tx) (closed []storeconfig.ClosedIncident, err error) {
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
	o.act(func(tx *sqlitex.Tx) (closed []storeconfig.ClosedIncident, err error) {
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
				var scoped []storeconfig.ClosedIncident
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
	table := "hosts"
	if subject[0] == 'c' {
		table = "checks"
	}
	return o.one(`SELECT 1 FROM alert_rules r JOIN `+table+` s ON s.id = ? WHERE r.id = ? AND r.enabled AND s.paused_at IS NULL
		AND (r.scope_type = 'check' AND r.scope_id = s.id OR r.scope_type = 'group' AND r.scope_id = s.group_id)`,
		oracleID(subject), oracleID(rule)) != ""
}

func (o *oracle) incidentAction(action, pair string) {
	latest := o.one("SELECT id || ' ' || status FROM incidents WHERE dedup_key = ? ORDER BY rowid DESC", dedup(pair))
	id, status, _ := strings.Cut(latest, " ")
	switch {
	case action == "close" && (status == "open" || status == "ack"):
		o.exec("UPDATE incidents SET status = 'resolved', resolve_reason = 'manual', resolved_at = ?, manual_latch = 1 WHERE id = ?",
			o.clock.Now().Unix(), id)
	case action == "ack" && status == "open":
		o.exec("UPDATE incidents SET status = 'ack', acked_at = ? WHERE id = ?", o.clock.Now().Unix(), id)
	case action == "reopen" && status == "resolved" && o.covered(pair):
		o.exec("UPDATE incidents SET manual_latch = 0 WHERE dedup_key = ?", dedup(pair))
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
		broken := map[pairKey]bool{}
		for _, arg := range f[1:] {
			rule, subject, _ := strings.Cut(strings.TrimPrefix(arg, "fail="), ":")
			broken[pairKey{oracleID(rule), oracleID(subject)}] = true
		}
		o.engine.fault = func(k pairKey) error {
			if broken[k] {
				return context.DeadlineExceeded
			}
			return nil
		}
		o.evaluate(true)
		o.engine.fault = nil
	case "push":
		values := map[string]string{}
		for _, arg := range f[2:] {
			key, value, _ := strings.Cut(arg, "=")
			values[key] = value
		}
		o.push(f[1], values)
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
				ON CONFLICT (check_id) DO UPDATE SET consecutive_failures = ?2, consecutive_successes = ?3`, oracleID(f[1]), n[0], n[1])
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
	paths := []string{"testdata/oracle/scenarios.txt", "testdata/oracle/corpus-repo.txt"}
	if *traces != "" {
		paths = append(paths, strings.Split(*traces, ",")...)
	}
	var all []sequence
	for _, path := range paths {
		found := sequences(t, path)
		if raceBuild && strings.HasSuffix(path, "corpus-repo.txt") {
			found = found[:100]
		}
		all = append(all, found...)
	}
	workers := runtime.GOMAXPROCS(0)
	for w := range workers {
		t.Run(strconv.Itoa(w), func(t *testing.T) {
			t.Parallel()
			o := &oracle{world: &world{t: t, db: memoryDB(t), hosts: map[string]*simHost{}, checks: map[string]*simCheck{}}}
			for i := w; i < len(all) && !t.Failed(); i += workers {
				o.replay(all[i])
			}
		})
	}
}
