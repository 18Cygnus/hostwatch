package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	uptime "github.com/18cygnus/hostwatch/internal/check"
	"github.com/18cygnus/hostwatch/internal/proto"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func (w *checkWorld) create(t *testing.T, body string) checkView {
	t.Helper()
	return into[checkView](t, w.send(t, "POST", "/api/v1/checks", "", body, 201), 201)
}

func (w *checkWorld) tcp(t *testing.T, name string) checkView {
	t.Helper()
	return w.create(t, `{"name":"`+name+`","type":"tcp","target":"203.0.113.5:22"}`)
}

func (w *checkWorld) change(t *testing.T, id, body string) checkView {
	t.Helper()
	return into[checkView](t, w.send(t, "PATCH", "/api/v1/checks/{check_id}", "/api/v1/checks/"+id, body, 200), 200)
}

func (w *checkWorld) refuses(t *testing.T, method, id, body, want string) {
	t.Helper()
	path, url := "/api/v1/checks", ""
	if id != "" {
		path, url = "/api/v1/checks/{check_id}", "/api/v1/checks/"+id
	}
	before := w.checkRows(t)
	w.clock.Advance(time.Second)
	rec := w.call(t, path, request{method: method, url: url, body: body, as: w.admin})
	var problem struct {
		Code   string
		Errors []struct{ Field string }
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
		t.Fatal(method, body, rec.Code, rec.Body)
	}
	got := fmt.Sprint(rec.Code, " ", problem.Code)
	for _, e := range problem.Errors {
		got += " " + e.Field
	}
	if got != want {
		t.Errorf("%s %s: got %s, want %s", method, body, got, want)
	}
	if after := w.checkRows(t); !slices.Equal(before, after) {
		t.Errorf("%s %s changed rows:\n%v\n%v", method, body, before, after)
	}
}

func (w *checkWorld) checkRows(t *testing.T) []string {
	t.Helper()
	return w.strings(t, `SELECT id || name || target || group_id || coalesce(host_id, '') || interval_seconds || timeout_seconds || retries ||
		http_method || expected_status || coalesce(keyword, '') || max_redirects || verify_tls || coalesce(slow_ms, '') ||
		coalesce(paused_at, '') || updated_at FROM checks ORDER BY id`)
}

func TestFR_CHECK_01_1_2_3_4_ANewCheckHasItsDefaultsAndGroup(t *testing.T) {
	w := newCheckWorld(t)
	host := w.enroll(t, w.invite(t, ""), "web").HostID
	group := w.group(t, "prod")
	w.patch(t, host, `{"group_id":"`+group.ID+`"}`, 200)
	alone := w.create(t, `{"name":"site","type":"http","target":"https://203.0.113.5/health"}`)
	if !strings.HasPrefix(alone.ID, "chk_") || alone.Group.Name != "External" || alone.Host != nil || alone.Status != "pending" ||
		alone.IntervalSeconds != 60 || alone.TimeoutSeconds != 10 || alone.Retries != 2 || *alone.HTTPMethod != "GET" ||
		*alone.ExpectedStatus != "200-399" || *alone.MaxRedirects != 5 || !alone.VerifyTLS || alone.Keyword != nil || alone.SlowMS != nil ||
		alone.LastResult != nil || alone.Uptime.Pct24h != nil || alone.LastCheckedAt != nil || alone.AutoCreated || alone.Paused {
		t.Fatalf("%+v", alone)
	}
	bound := w.create(t, `{"name":"ssh","type":"tcp","target":"203.0.113.17:22","host_id":"`+host+`","paused":true}`)
	if bound.Group.ID != group.ID || bound.Host.Name != "web" || bound.HTTPMethod != nil || bound.ExpectedStatus != nil ||
		bound.MaxRedirects != nil || bound.Status != "paused" || bound.PausedAt == nil {
		t.Fatalf("%+v", bound)
	}
	other := w.group(t, "other")
	chosen := w.create(t, `{"name":"x","type":"icmp","target":"203.0.113.17","host_id":"`+host+`","group_id":"`+other.ID+`"}`)
	if chosen.Group.ID != other.ID {
		t.Fatal(chosen.Group)
	}
	if got := w.published(); len(got) != 3 || !strings.HasPrefix(got[0], `check.updated {"check_id":"`+alone.ID+`","status":"pending","last_result":null}`) ||
		!strings.Contains(got[1], `"status":"paused"`) {
		t.Fatal(got)
	}
	if got := w.strings(t, "SELECT action || ' ' || target_type FROM audit_events WHERE action GLOB 'check.*'"); !slices.Equal(got,
		[]string{"check.create check", "check.create check", "check.create check"}) {
		t.Fatal(got)
	}
}

func TestFR_CHECK_01_2_C2_09_LimitsTargetsAndOddValuesAreRefused(t *testing.T) {
	w := newCheckWorld(t)
	c := w.create(t, `{"name":"x","type":"http","target":"http://203.0.113.5"}`)
	with := func(rest string) string {
		return `{"name":"x","type":"http","target":"http://203.0.113.5",` + rest + `}`
	}
	long := func(n int) string { return strings.Repeat("é", n) }
	for body, want := range map[string]string{
		`{}`: "422 validation_failed name type target",
		`{"name":"","type":"http","target":"http://203.0.113.5"}`:            "422 validation_failed name",
		`{"name":"` + long(101) + `","type":"tcp","target":"203.0.113.5:1"}`: "422 validation_failed name",
		`{"name":"a\u0000","type":"tcp","target":"203.0.113.5:1"}`:           "422 validation_failed name",
		`{"name":"x","type":"ping","target":"203.0.113.5"}`:                  "422 validation_failed type",
		`{"name":"x","type":"tcp","target":""}`:                              "422 validation_failed target",
		`{"name":"x","type":"tcp","target":"203.0.113.5:1\u0000"}`:           "422 validation_failed target",
		`{"name":"x","type":"http","target":"http://` + long(2048) + `"}`:    "422 validation_failed target",
		with(`"interval_seconds":29`):                                        "422 validation_failed interval_seconds",
		with(`"interval_seconds":45`):                                        "422 validation_failed interval_seconds",
		with(`"interval_seconds":1e3`):                                       "422 validation_failed interval_seconds",
		with(`"interval_seconds":99999999999999999999`):                      "422 validation_failed interval_seconds",
		with(`"interval_seconds":null`):                                      "422 validation_failed interval_seconds",
		with(`"timeout_seconds":0`):                                          "422 validation_failed timeout_seconds",
		with(`"timeout_seconds":61`):                                         "422 validation_failed timeout_seconds",
		with(`"interval_seconds":30,"timeout_seconds":30`):                   "422 validation_failed timeout_seconds",
		with(`"retries":-1`):                                                 "422 validation_failed retries",
		with(`"retries":6`):                                                  "422 validation_failed retries",
		with(`"max_redirects":6`):                                            "422 validation_failed max_redirects",
		with(`"slow_ms":0`):                                                  "422 validation_failed slow_ms",
		with(`"slow_ms":2147483648`):                                         "422 validation_failed slow_ms",
		with(`"slow_ms":1.5`):                                                "422 validation_failed slow_ms",
		with(`"expected_status":""`):                                         "422 validation_failed expected_status",
		with(`"expected_status":"200-"`):                                     "422 validation_failed expected_status",
		with(`"keyword":"` + long(201) + `"`):                                "422 validation_failed keyword",
		with(`"keyword":"\u0000"`):                                           "422 validation_failed keyword",
		with(`"http_method":"POST"`):                                         "422 validation_failed http_method",
		with(`"http_method":"HEAD","keyword":"up"`):                          "422 validation_failed keyword",
		with(`"http_method":null`):                                           "400 bad_request",
		with(`"verify_tls":null`):                                            "400 bad_request",
		with(`"nope":1`):                                                     "400 bad_request",
		`[]`:                                                                 "400 bad_request",
		`null`:                                                               "400 bad_request",
		with(`"group_id":"grp_00000000000000000000000000"`):                  "422 group_not_found",
		with(`"host_id":"hst_00000000000000000000000000"`):                   "422 validation_failed host_id",
		with(`"host_id":""`):                                                 "422 validation_failed host_id",
		`{"name":"x","type":"http","target":"http://127.0.0.1"}`:             "422 target_blocked target",
		`{"name":"x","type":"http","target":"http://169.254.169.254"}`:       "422 target_blocked target",
		`{"name":"x","type":"tcp","target":"10.0.0.5:22"}`:                   "422 target_blocked target",
		`{"name":"x","type":"http","target":"http://a:b@203.0.113.5"}`:       "422 target_has_credentials target",
		`{"name":"x","type":"http","target":"203.0.113.5"}`:                  "422 invalid_target target",
		`{"name":"x","type":"tcp","target":"203.0.113.5"}`:                   "422 invalid_target target",
		`{"name":"x","type":"icmp","target":"http://203.0.113.5"}`:           "422 invalid_target target",
	} {
		w.refuses(t, "POST", "", body, want)
	}
	for body, want := range map[string]string{
		`{"type":"tcp"}`:                               "400 bad_request",
		`{"target":"http://127.0.0.1"}`:                "422 target_blocked target",
		`{"interval_seconds":30,"timeout_seconds":30}`: "422 validation_failed timeout_seconds",
		`{"host_id":"hst_00000000000000000000000000"}`: "422 validation_failed host_id",
		`{"paused":null}`:                              "400 bad_request",
	} {
		w.refuses(t, "PATCH", c.ID, body, want)
	}
	w.refuses(t, "PATCH", "chk_00000000000000000000000000", `{"name":"y"}`, "404 not_found")
	odd := w.create(t, `{"name":"`+long(100)+`","type":"http","target":"https://203.0.113.5:65535/a?b=%00","timeout_seconds":60,
		"interval_seconds":300,"retries":0,"max_redirects":0,"slow_ms":2147483647,"keyword":"`+long(200)+`","expected_status":"100-599"}`)
	if *odd.SlowMS != 2147483647 || odd.Retries != 0 || *odd.MaxRedirects != 0 {
		t.Fatalf("%+v", odd)
	}
	cleared := w.change(t, odd.ID, `{"slow_ms":null,"keyword":null}`)
	if cleared.SlowMS != nil || cleared.Keyword != nil || cleared.TimeoutSeconds != 60 {
		t.Fatalf("%+v", cleared)
	}
	w.exec(t, "UPDATE hub_settings SET allow_private_targets = 1")
	w.create(t, `{"name":"lan","type":"tcp","target":"10.0.0.5:22"}`)
	w.exec(t, "UPDATE hub_settings SET allow_private_targets = 0")
	lan := w.listed(t, "?q=lan").Items[0]
	if got := w.change(t, lan.ID, `{"name":"lan box","target":"10.0.0.5:22"}`); got.Name != "lan box" {
		t.Fatal("an unchanged target is not judged again", got)
	}
}

func TestFR_CHECK_10_2_3_C2_08_PauseClosesTheIncidentAndResumeRestores(t *testing.T) {
	w := newCheckWorld(t)
	c := w.tcp(t, "db")
	other := w.tcp(t, "cache")
	w.cycle(t, c.ID, w.clock.Now(), false, 0, false)
	open := w.checkIncident(t, "a", ruleCheck, c.ID, "open")
	latched := w.checkIncident(t, "b", "rul_01JFSEED000000000000000005", c.ID, "resolved")
	w.exec(t, "UPDATE incidents SET manual_latch = 1 WHERE id = ?", latched)
	kept := w.checkIncident(t, "c", ruleCheck, other.ID, "open")
	w.published()
	paused := w.change(t, c.ID, `{"paused":true}`)
	if paused.Status != "paused" || !paused.Paused || paused.PausedAt == nil {
		t.Fatalf("%+v", paused)
	}
	got := w.strings(t, "SELECT id || ' ' || status || ' ' || coalesce(resolve_reason, '') || ' ' || manual_latch FROM incidents ORDER BY id")
	if !slices.Equal(got, []string{open + " resolved check_paused 0", latched + " resolved recovered 0", kept + " open  0"}) {
		t.Fatal(got)
	}
	if got := w.strings(t, "SELECT incident_id || ' ' || type || ' ' || text FROM incident_events"); !slices.Equal(got,
		[]string{open + " resolved Closed because the check was paused"}) {
		t.Fatal(got)
	}
	events := w.published()
	if len(events) != 2 || !strings.HasPrefix(events[0], `incident.changed {"incident_id":"`+open+`","change":"resolved"`) ||
		!strings.Contains(events[1], `"status":"paused","last_result":{`) {
		t.Fatal(events)
	}
	if got := w.strings(t, "SELECT actor_label FROM incident_events"); !slices.Equal(got, []string{"admin"}) {
		t.Fatal("viewers read the timeline, so it names no email", got)
	}
	again := w.change(t, c.ID, `{"paused":true}`)
	if !again.PausedAt.Equal(*paused.PausedAt) {
		t.Fatal("a second pause moved the time")
	}
	resumed := w.change(t, c.ID, `{"paused":false}`)
	if resumed.Status != "crit" || resumed.Paused || resumed.PausedAt != nil {
		t.Fatal("undo restores what was there", resumed.Status)
	}
}

func TestFR_ALERT_04_FR_CHECK_10_ResumingACheckThatIsNotPausedKeepsItsFailures(t *testing.T) {
	w := newCheckWorld(t)
	c := w.tcp(t, "db")
	fails := func(n int) {
		w.clock.Advance(15 * time.Second)
		w.metrics(t, `INSERT INTO check_state (check_id, state, state_since, consecutive_failures, last_result_at) VALUES (?1, 'crit', 1, ?2, 1)
			ON CONFLICT DO UPDATE SET consecutive_failures = ?2`, c.ID, n)
		if err := w.engine.Evaluate(t.Context(), true); err != nil {
			t.Fatal(err)
		}
	}
	fails(0)
	fails(1)
	w.change(t, c.ID, `{"paused":false}`)
	fails(1)
	fails(2)
	if got := w.strings(t, "SELECT status FROM incidents WHERE rule_kind = 'check_failing'"); !slices.Equal(got, []string{"open"}) {
		t.Fatal("the second failure opens the incident", got)
	}
}

func TestFR_CHECK_10_C2_08_ANewTargetStartsWithoutTheOldState(t *testing.T) {
	w := newCheckWorld(t)
	c := w.create(t, `{"name":"x","type":"http","target":"https://203.0.113.5"}`)
	w.cycle(t, c.ID, w.clock.Now(), false, 0, false)
	w.metrics(t, "UPDATE check_state SET consecutive_failures = 3, tls_days_left = 9, last_error = 'timeout', last_result_at = 5")
	same := w.change(t, c.ID, `{"name":"y","target":"https://203.0.113.5"}`)
	if same.Status != "crit" || *same.TLSDaysLeft != 9 {
		t.Fatalf("%+v", same)
	}
	moved := w.change(t, c.ID, `{"target":"https://203.0.113.6"}`)
	if moved.Status != "pending" || moved.TLSDaysLeft != nil || moved.LastCheckedAt != nil || moved.LastResult == nil {
		t.Fatalf("%+v", moved)
	}
	var state storemetrics.CheckState
	if err := w.db.Metrics.Reader.Do(context.Background(), func(tx *sqlitex.Tx) error {
		all, err := storemetrics.CheckStates(context.Background(), tx, c.ID)
		state = all[c.ID]
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if state.Failures != 0 || state.LastError != "" {
		t.Fatalf("%+v", state)
	}
}

func TestFR_CHECK_10_FR_CHECK_01_HostAndGroupFollowTheBinding(t *testing.T) {
	w := newCheckWorld(t)
	host := w.enroll(t, w.invite(t, ""), "web").HostID
	mine := w.group(t, "mine")
	c := w.tcp(t, "x")
	bound := w.change(t, c.ID, `{"host_id":"`+host+`"}`)
	if bound.Host.ID != host || bound.Group.Name != "Ungrouped" {
		t.Fatalf("%+v", bound)
	}
	moved := w.change(t, c.ID, `{"group_id":"`+mine.ID+`"}`)
	if moved.Group.ID != mine.ID || moved.Host == nil {
		t.Fatalf("%+v", moved)
	}
	if got := w.change(t, c.ID, `{"host_id":"`+host+`"}`); got.Group.ID != mine.ID {
		t.Fatal("the same host does not move the group", got.Group)
	}
	if got := w.change(t, c.ID, `{"host_id":null}`); got.Host != nil || got.Group.Name != "External" {
		t.Fatalf("%+v", got)
	}
	w.change(t, c.ID, `{"group_id":"`+mine.ID+`"}`)
	if got := w.change(t, c.ID, `{"host_id":null}`); got.Group.ID != mine.ID {
		t.Fatal("a standalone check keeps its group", got.Group)
	}
	w.change(t, c.ID, `{"host_id":"`+host+`"}`)
	w.send(t, "DELETE", "/api/v1/hosts/{host_id}", "/api/v1/hosts/"+host, "", 204)
	gone := w.check(t, c.ID).Check
	if gone.Host != nil || gone.RemovedHostName == nil || *gone.RemovedHostName != "web" || gone.Group.Name != "Ungrouped" {
		t.Fatalf("%+v", gone)
	}
	if got := w.change(t, c.ID, `{"name":"y"}`); got.RemovedHostName == nil {
		t.Fatal("a rename forgot the removed host")
	}
	if got := w.change(t, c.ID, `{"host_id":null}`); got.RemovedHostName != nil || got.Group.Name != "Ungrouped" {
		t.Fatalf("%+v", got)
	}
}

func TestFR_CHECK_10_FR_INC_08_DeletingACheckClosesItsIncidents(t *testing.T) {
	w := newCheckWorld(t)
	c := w.tcp(t, "db")
	w.exec(t, `INSERT INTO alert_rules (id, name, kind, urgency, scope_type, scope_id) VALUES
		('rul_01JFSEED000000000000000099', 'only db', 'check_failing', 'log', 'check', ?)`, c.ID)
	open := w.checkIncident(t, "a", ruleCheck, c.ID, "open")
	scoped := w.checkIncident(t, "b", "rul_01JFSEED000000000000000099", c.ID, "open")
	w.published()
	w.send(t, "DELETE", "/api/v1/checks/{check_id}", "/api/v1/checks/"+c.ID, "", 204)
	got := w.strings(t, `SELECT id || ' ' || status || ' ' || resolve_reason || ' ' || (check_id IS NULL) FROM incidents ORDER BY id`)
	if !slices.Equal(got, []string{open + " resolved check_deleted 1", scoped + " resolved check_deleted 1"}) {
		t.Fatal(got)
	}
	if got := w.strings(t, "SELECT DISTINCT type FROM incident_events"); !slices.Equal(got, []string{"check_deleted"}) {
		t.Fatal(got)
	}
	if got := w.strings(t, "SELECT DISTINCT actor_label FROM incident_events"); !slices.Equal(got, []string{"admin"}) {
		t.Fatal("viewers read the timeline, so it names no email", got)
	}
	if got := w.strings(t, "SELECT enabled || health FROM alert_rules WHERE name = 'only db'"); !slices.Equal(got, []string{"0broken"}) {
		t.Fatal(got)
	}
	if got := w.published(); len(got) != 3 || !strings.HasPrefix(got[2], `check.updated {"check_id":"`+c.ID+`"`) {
		t.Fatal(got)
	}
	if got := w.strings(t, "SELECT action || ' ' || meta_json FROM audit_events WHERE action = 'check.delete'"); !slices.Equal(got,
		[]string{`check.delete {"name":"db"}`}) {
		t.Fatal(got)
	}
	for _, path := range []string{"", "/results", "/series"} {
		rec := w.do(request{method: "GET", url: "/api/v1/checks/" + c.ID + path, as: w.viewer})
		if rec.Code != 404 {
			t.Error(path, rec.Code)
		}
	}
	w.refuses(t, "DELETE", c.ID, "", "404 not_found")
}

func (w *checkWorld) run(t *testing.T, id string) *httptest.ResponseRecorder {
	t.Helper()
	w.clock.Advance(time.Second)
	return w.call(t, "/api/v1/checks/{check_id}/run", request{method: "POST", url: "/api/v1/checks/" + id + "/run", as: w.admin})
}

func TestFR_CHECK_09_1_2_3_C2_07_RunNow(t *testing.T) {
	w := newCheckWorld(t)
	c := w.tcp(t, "db")
	got := into[storemetrics.CheckResult](t, w.run(t, c.ID), 200)
	if !got.OK || *got.LatencyMS != 12 || got.Trigger != "manual" || got.Probe != "hub" {
		t.Fatalf("%+v", got)
	}
	if after := w.check(t, c.ID); after.Check.LastResult == nil || after.Check.Status != "pending" || len(after.Recent) != 1 ||
		after.Check.Uptime.Pct24h != nil {
		t.Fatalf("%+v", after)
	}
	w.gives = func() uptime.Result { return uptime.Result{Error: uptime.ICMPNotPermitted} }
	if rec := w.run(t, c.ID); rec.Code != 409 || code(rec) != "icmp_not_permitted" || !strings.Contains(rec.Body.String(), "ping_group_range") {
		t.Fatal(rec.Code, rec.Body)
	}
	if after := w.check(t, c.ID).Check; after.ConfigError == nil || *after.ConfigError != "icmp_not_permitted" || after.Status != "pending" {
		t.Fatalf("%+v", after)
	}
	w.gives = func() uptime.Result { return uptime.Result{Error: uptime.Refused} }
	if got := into[storemetrics.CheckResult](t, w.run(t, c.ID), 200); got.OK || *got.Error != "refused" {
		t.Fatalf("%+v", got)
	}
	w.change(t, c.ID, `{"paused":true}`)
	probes := w.probes
	if rec := w.run(t, c.ID); rec.Code != 409 || code(rec) != "check_paused" || w.probes != probes {
		t.Fatal(rec.Code, rec.Body)
	}
	if got := w.strings(t, "SELECT DISTINCT action || ' ' || target_id FROM audit_events WHERE action = 'check.run'"); !slices.Equal(got,
		[]string{"check.run " + c.ID}) {
		t.Fatal(got)
	}
	if got := w.strings(t, "SELECT count(*) FROM audit_events WHERE action = 'check.run'"); !slices.Equal(got, []string{"3"}) {
		t.Fatal(got)
	}
	if rec := w.call(t, "/api/v1/checks/{check_id}/run", request{method: "POST", url: "/api/v1/checks/" + c.ID + "/run", as: w.viewer}); rec.Code != 403 {
		t.Fatal(rec.Code)
	}
	if rec := w.run(t, "chk_00000000000000000000000000"); rec.Code != 404 {
		t.Fatal(rec.Code, rec.Body)
	}
}

func TestFR_CHECK_09_2_C2_07_TwentyPressesAreOneProbeAndARateLimit(t *testing.T) {
	w := newCheckWorld(t)
	c, other := w.tcp(t, "db"), w.tcp(t, "cache")
	release, entered := make(chan struct{}), make(chan struct{}, 40)
	w.gives = func() uptime.Result {
		entered <- struct{}{}
		<-release
		return uptime.Result{OK: true}
	}
	answers := make(chan *httptest.ResponseRecorder, 20)
	for range 20 {
		go func() {
			answers <- w.do(request{method: "POST", url: "/api/v1/checks/" + c.ID + "/run", as: w.admin})
		}()
	}
	codes := map[string]int{}
	for range 19 {
		rec := <-answers
		codes[code(rec)]++
		if rec.Code == 429 && rec.Header().Get("Retry-After") == "" {
			t.Fatal("no Retry-After")
		}
	}
	close(release)
	if rec := <-answers; rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body)
	}
	if len(entered) != 1 || codes["check_run_in_progress"] != 4 || codes["rate_limited"] != 15 {
		t.Fatal(len(entered), codes)
	}
	if rec := w.do(request{method: "POST", url: "/api/v1/checks/" + other.ID + "/run", as: w.admin}); rec.Code != 200 {
		t.Fatal("the limit is per check", rec.Code, rec.Body)
	}
}

func TestFR_CHECK_13_1_2_3_C2_11_PingThisHost(t *testing.T) {
	w := newCheckWorld(t)
	enrolled := func(autoPing bool, name string, addresses ...string) string {
		t.Helper()
		secret := w.invite(t, "")
		if autoPing {
			w.exec(t, "UPDATE enrollment_tokens SET auto_ping = 1 WHERE id = (SELECT max(id) FROM enrollment_tokens)")
		}
		out, err := w.agents.Enroll(t.Context(), secret, "192.0.2.10", &proto.EnrollRequest{ProtocolVersion: 1, AgentVersion: "0.1.0",
			Host: proto.HostInfo{Hostname: name, Arch: "amd64", Cores: 1, Addresses: addresses}})
		if err != nil {
			t.Fatal(err)
		}
		return out.HostID
	}
	enrolled(false, "quiet", "203.0.113.1")
	public := enrolled(true, "public", "10.0.0.5", "100.64.1.1", "203.0.113.17")
	enrolled(true, "private", "10.0.0.6", "192.168.1.2", "fd00::1", "127.0.0.1", "169.254.1.1", "::ffff:10.0.0.1")
	enrolled(true, "bare")
	enrolled(true, "junk", "not-an-address", "")
	six := enrolled(true, "six", "2001:db8::17")
	enrolled(true, "refused", "192.0.0.4", "168.63.129.16", "240.0.0.1", "2002:a9fe:a9fe::1", "64:ff9b::a00:5", "fec0::1")
	var events []string
	if err := w.db.Metrics.Reader.Do(t.Context(), func(tx *sqlitex.Tx) error {
		rows, err := tx.Query("SELECT text FROM hub_events WHERE kind = 'host_enrolled' ORDER BY id")
		for err == nil && rows.Next() {
			var text string
			err = rows.Scan(&text)
			events = append(events, text)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	const none = " enrolled without a ping check, it has no public address"
	if want := []string{"quiet enrolled", "public enrolled", "private" + none, "bare" + none, "junk" + none, "six enrolled", "refused" + none}; !slices.Equal(events, want) {
		t.Fatalf("%q", events)
	}
	list := w.listed(t, "").Items
	if len(list) != 2 {
		t.Fatal(list)
	}
	got := list[0]
	if got.Name != "public" || got.Type != "icmp" || got.Target != "203.0.113.17" || !got.AutoCreated || got.Host.ID != public ||
		got.Group.Name != "Ungrouped" || got.Status != "pending" || got.LastResult != nil || got.Uptime.Pct90d != nil ||
		got.IntervalSeconds != 60 || got.Retries != 2 {
		t.Fatalf("%+v", got)
	}
	if list[1].Host.ID != six || list[1].Target != "2001:db8::17" {
		t.Fatalf("%+v", list[1])
	}
}

func TestFR_CHECK_06_09_C2_07_RunNowWithoutARouteOutStoresNoResult(t *testing.T) {
	w := newCheckWorld(t)
	c := w.tcp(t, "db")
	w.gives = func() uptime.Result { return uptime.Result{Error: uptime.HubOffline} }
	if rec := w.run(t, c.ID); rec.Code != 409 || code(rec) != "hub_offline" {
		t.Fatal(rec.Code, rec.Body)
	}
	after := w.check(t, c.ID)
	if after.Check.ConfigError == nil || *after.Check.ConfigError != "hub_offline" || after.Check.LastResult != nil || len(after.Recent) != 0 {
		t.Fatalf("%+v", after.Check)
	}
	if got := w.strings(t, "SELECT action FROM audit_events WHERE action = 'check.run'"); len(got) != 1 {
		t.Fatal(got)
	}
}

func TestFR_CHECK_01_03_C2_09_AKeywordNeedsGet(t *testing.T) {
	w := newCheckWorld(t)
	head := w.create(t, `{"name":"a","type":"http","target":"http://203.0.113.5","http_method":"HEAD"}`)
	word := w.create(t, `{"name":"b","type":"http","target":"http://203.0.113.5","keyword":"up"}`)
	w.refuses(t, "PATCH", head.ID, `{"keyword":"up"}`, "422 validation_failed keyword")
	w.refuses(t, "PATCH", word.ID, `{"http_method":"HEAD"}`, "422 validation_failed keyword")
	if got := w.change(t, word.ID, `{"http_method":"HEAD","keyword":null}`); got.Keyword != nil || *got.HTTPMethod != "HEAD" {
		t.Fatalf("%+v", got)
	}
}

func TestFR_CHECK_10_C2_08_AClientThatLeavesAfterTheCommitStillGetsItsChangeOnTheStream(t *testing.T) {
	w := newCheckWorld(t)
	c := w.tcp(t, "db")
	w.cycle(t, c.ID, w.clock.Now(), false, 0, false)
	w.checkIncident(t, "a", ruleCheck, c.ID, "open")
	w.published()
	ctx, leave := context.WithCancel(t.Context())
	w.heard = func(name string) {
		if name == "incident.changed" {
			leave()
		}
	}
	req := httptest.NewRequestWithContext(ctx, "PATCH", "/api/v1/checks/"+c.ID, strings.NewReader(`{"paused":true}`))
	req.Host, req.RemoteAddr = "hub.example.test", "203.0.113.9:1234"
	for name, value := range map[string]string{"Content-Type": "application/json", "Origin": hubURL, "X-CSRF-Token": w.admin.csrf,
		"Cookie": "hw_session=" + w.admin.cookie} {
		req.Header.Set(name, value)
	}
	w.handler.ServeHTTP(httptest.NewRecorder(), req)
	if got := w.published(); len(got) != 2 || !strings.HasPrefix(got[1], `check.updated {"check_id":"`+c.ID+`","status":"paused"`) {
		t.Fatal(got)
	}
}

func TestFR_CHECK_01_C2_09_ANameHoldsNoControlCharacter(t *testing.T) {
	w := newCheckWorld(t)
	c := w.tcp(t, "db")
	for _, escaped := range []string{`\n`, `\r`, `\t`, `\u0000`, `\u001b`, `\u007f`, `\u0085`, `\u009f`} {
		w.refuses(t, "POST", "", `{"name":"a`+escaped+`b","type":"tcp","target":"203.0.113.5:22"}`, "422 validation_failed name")
		w.refuses(t, "PATCH", c.ID, `{"name":"a`+escaped+`b"}`, "422 validation_failed name")
	}
	if got := w.create(t, `{"name":"Zürich 東京 🚀 · api","type":"tcp","target":"203.0.113.5:22"}`); got.Name != "Zürich 東京 🚀 · api" {
		t.Fatal(got.Name)
	}
}
