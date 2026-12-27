package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/alert"
	"github.com/18cygnus/hostwatch/internal/ingest"
	"github.com/18cygnus/hostwatch/internal/proto"
	"github.com/18cygnus/hostwatch/internal/store/readmodel"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type fleet struct {
	*world
	agents        *ingest.Service
	engine        *alert.Engine
	admin, viewer cred
	invited       int
}

func newFleet(t *testing.T) *fleet {
	t.Helper()
	w := newWorld(t, hubURL)
	f := &fleet{world: w}
	log := slog.New(slog.NewTextHandler(lockedWriter{w.logs, make(chan struct{}, 1)}, &slog.HandlerOptions{Level: slog.LevelDebug}))
	var err error
	if f.agents, err = ingest.New(t.Context(), w.db, w.clock, log); err != nil {
		t.Fatal(err)
	}
	handlers := AccountHandlers(w.auth, w.clock, log)
	f.engine = alert.New(w.db, w.clock, w.clock, func(string, any) {}, log)
	maps.Copy(handlers, InventoryHandlers(w.db, f.agents, f.engine, w.clock, log))
	w.handler = w.serve(log, handlers)
	f.admin, f.viewer = w.people(t)
	return f
}

func (f *fleet) get(t *testing.T, path, url string, as cred) *httptest.ResponseRecorder {
	t.Helper()
	f.clock.Advance(time.Second)
	return f.call(t, path, request{method: "GET", url: url, as: as})
}

func (f *fleet) send(t *testing.T, method, path, url, body string, status int) *httptest.ResponseRecorder {
	t.Helper()
	f.clock.Advance(time.Second)
	rec := f.call(t, path, request{method: method, url: url, body: body, as: f.admin})
	if rec.Code != status {
		t.Fatalf("%s %s %s: got %d %s, want %d", method, url, body, rec.Code, rec.Body, status)
	}
	return rec
}

func (f *fleet) invite(t *testing.T, groupID string) string {
	t.Helper()
	f.invited++
	secret, hash := fmt.Sprint("hwe_TEST", f.invited), sha256.Sum256([]byte(fmt.Sprint("hwe_TEST", f.invited)))
	f.exec(t, `INSERT INTO enrollment_tokens (id, token_hash, token_prefix, default_group_id, expires_at) VALUES (?, ?, 'hwe_TEST', nullif(?, ''), ?)`,
		fmt.Sprintf("tok_%026d", f.invited), hex.EncodeToString(hash[:]), groupID, f.clock.Now().AddDate(1, 0, 0).Unix())
	return secret
}

func (f *fleet) enroll(t *testing.T, secret, hostname string) proto.EnrollResponse {
	t.Helper()
	f.clock.Advance(time.Second)
	out, err := f.agents.Enroll(t.Context(), secret, "192.0.2.10", &proto.EnrollRequest{
		ProtocolVersion: 1, AgentVersion: "0.1.0",
		Host: proto.HostInfo{Hostname: hostname, Arch: "amd64", Cores: 2, Addresses: []string{"203.0.113.17"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (f *fleet) push(t *testing.T, hostID string, change ...func(*proto.PushRequest)) error {
	now := f.clock.Now()
	used := int64(75)
	cpu, total, available := 12.5, int64(1000), int64(250)
	request := &proto.PushRequest{
		ProtocolVersion: 1, AgentVersion: "0.0.9", SentAt: now, IntervalSeconds: 15,
		Host: proto.HostInfo{Hostname: "ignored", Arch: "amd64", Cores: 2},
		Samples: []proto.Sample{{TS: now, CPUPct: &cpu, MemTotalBytes: &total, MemAvailableBytes: &available,
			Disks: []proto.Disk{{Mount: "/", TotalBytes: 100, UsedBytes: &used}, {Mount: "/var", TotalBytes: 200, UsedBytes: &used}}}},
	}
	for _, apply := range change {
		apply(request)
	}
	_, err := f.agents.Push(t.Context(), hostID, "192.0.2.10", now, request)
	return err
}

func (f *fleet) host(t *testing.T, id string) readmodel.Host {
	t.Helper()
	return into[readmodel.Host](t, f.get(t, "/api/v1/hosts/{host_id}", "/api/v1/hosts/"+id, f.viewer), 200)
}

func (f *fleet) names(t *testing.T, query string) (out []string) {
	t.Helper()
	page := into[listPage[readmodel.Host]](t, f.get(t, "/api/v1/hosts", "/api/v1/hosts?"+query, f.viewer), 200)
	for _, h := range page.Items {
		out = append(out, h.Name)
	}
	return out
}

func (f *fleet) group(t *testing.T, name string) groupView {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"name": name})
	return into[groupView](t, f.send(t, "POST", "/api/v1/groups", "", string(body), 201), 201)
}

func (f *fleet) tag(t *testing.T, name string) tagView {
	t.Helper()
	return into[tagView](t, f.send(t, "POST", "/api/v1/tags", "", `{"name":"`+name+`"}`, 201), 201)
}

func (f *fleet) patch(t *testing.T, id, body string, status int) *httptest.ResponseRecorder {
	t.Helper()
	return f.send(t, "PATCH", "/api/v1/hosts/{host_id}", "/api/v1/hosts/"+id, body, status)
}

func (f *fleet) incident(t *testing.T, id, hostID, urgency, status, title string) {
	t.Helper()
	severity := map[string]string{"wake": "crit", "today": "warn", "log": "warn"}[urgency]
	f.exec(t, `INSERT INTO incidents (id, rule_name, rule_kind, urgency, severity, dedup_key, subject_type, host_id, status, title)
		VALUES (?, 'r', 'metric_threshold', ?, ?, ?, 'host', ?, ?, ?)`, "inc_"+fmt.Sprintf("%026s", id), urgency, severity, id, hostID, status, title)
}

func (f *fleet) race(n int, call func(int) (method, url, body string)) map[int]int {
	f.clock.Advance(time.Minute)
	results := make(chan int, n)
	for i := range n {
		method, url, body := call(i)
		go func() { results <- f.do(request{method: method, url: url, body: body, as: f.admin}).Code }()
	}
	codes := map[int]int{}
	for range n {
		codes[<-results]++
	}
	return codes
}

func (f *fleet) metricRows(t *testing.T, hostID string) (n int) {
	t.Helper()
	err := f.db.Metrics.Reader.Do(t.Context(), func(tx *sqlitex.Tx) error {
		return tx.QueryRow(`SELECT (SELECT count(*) FROM host_samples WHERE host_id = ?1) + (SELECT count(*) FROM host_disks_1m WHERE host_id = ?1)
			+ (SELECT count(*) FROM host_presence WHERE host_id = ?1) + (SELECT count(*) FROM host_rollups_1m WHERE host_id = ?1)
			+ (SELECT count(*) FROM host_rollups_1h WHERE host_id = ?1) + (SELECT count(*) FROM hub_events WHERE host_id = ?1)`, hostID).Scan(&n)
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestFR_UI_04_X2_ATakenNameOrABlockedGroupSaysWhy(t *testing.T) {
	f := newFleet(t)
	f.group(t, "Production")
	spare := f.group(t, "Spare")
	app := f.enroll(t, f.invite(t, spare.ID), "app")
	f.enroll(t, f.invite(t, spare.ID), "db")
	f.send(t, "POST", "/api/v1/tags", "/api/v1/tags", `{"name":"web"}`, 201)
	groups := into[listPage[groupView]](t, f.get(t, "/api/v1/groups", "", f.viewer), 200)
	system := groups.Items[slices.IndexFunc(groups.Items, func(g groupView) bool { return g.IsSystem })]
	for _, c := range []struct{ rec, want string }{
		{f.patch(t, app.HostID, `{"name":"db"}`, 409).Body.String(), "Another host has this name."},
		{f.send(t, "POST", "/api/v1/groups", "/api/v1/groups", `{"name":"production"}`, 409).Body.String(), "Another group has this name."},
		{f.send(t, "PATCH", "/api/v1/groups/{group_id}", "/api/v1/groups/"+spare.ID, `{"name":"Production"}`, 409).Body.String(), "Another group has this name."},
		{f.send(t, "POST", "/api/v1/tags", "/api/v1/tags", `{"name":"web"}`, 409).Body.String(), "Another tag has this name."},
		{f.send(t, "DELETE", "/api/v1/groups/{group_id}", "/api/v1/groups/"+spare.ID, "", 409).Body.String(), "Move its hosts and checks to another group first."},
		{f.send(t, "DELETE", "/api/v1/groups/{group_id}", "/api/v1/groups/"+system.ID, "", 409).Body.String(), "A built-in group cannot be renamed or deleted."},
	} {
		if !strings.Contains(c.rec, `"detail":"`+c.want+`"`) {
			t.Errorf("want %q in %s", c.want, c.rec)
		}
	}
}

func TestFR_HOST_01_1_2_4_H4_4_GroupsKeepTheirHostsAndSystemGroupsStay(t *testing.T) {
	f := newFleet(t)
	list := into[listPage[groupView]](t, f.get(t, "/api/v1/groups", "", f.viewer), 200)
	var system []string
	for _, g := range list.Items {
		system = append(system, fmt.Sprint(g.Name, " ", g.IsSystem))
		f.send(t, "DELETE", "/api/v1/groups/{group_id}", "/api/v1/groups/"+g.ID, "", 409)
		if rec := f.send(t, "PATCH", "/api/v1/groups/{group_id}", "/api/v1/groups/"+g.ID, `{"name":"mine"}`, 409); code(rec) != "system_group" {
			t.Error(g.Name, rec.Body)
		}
	}
	if !slices.Equal(system, []string{"External true", "Ungrouped true"}) {
		t.Fatal(system)
	}

	full, empty := f.group(t, "Production"), f.group(t, "Spare")
	host := f.enroll(t, f.invite(t, full.ID), "app")
	if rec := f.send(t, "DELETE", "/api/v1/groups/{group_id}", "/api/v1/groups/"+full.ID, "", 409); code(rec) != "group_not_empty" {
		t.Error(rec.Body)
	}
	if got := f.host(t, host.HostID); got.Group.ID != full.ID {
		t.Error("the host moved", got.Group)
	}
	f.send(t, "DELETE", "/api/v1/groups/{group_id}", "/api/v1/groups/"+empty.ID, "", 204)
	f.send(t, "DELETE", "/api/v1/groups/{group_id}", "/api/v1/groups/"+empty.ID, "", 404)

	checked := f.group(t, "Probes")
	f.exec(t, `INSERT INTO checks (id, name, type, target, group_id) VALUES ('chk_00000000000000000000000001', 'c', 'icmp', 'example.test', ?)`, checked.ID)
	if rec := f.send(t, "DELETE", "/api/v1/groups/{group_id}", "/api/v1/groups/"+checked.ID, "", 409); code(rec) != "group_not_empty" {
		t.Error(rec.Body)
	}
	got := into[listPage[groupView]](t, f.get(t, "/api/v1/groups", "", f.viewer), 200)
	counts := map[string]int{}
	for _, g := range got.Items {
		counts[g.Name] = 10*g.HostCount + g.CheckCount
	}
	if !maps.Equal(counts, map[string]int{"External": 0, "Ungrouped": 0, "Production": 10, "Probes": 1}) {
		t.Error(counts)
	}
}

func TestFR_HOST_01_3_H4_3_GroupNamesAreUniqueInAnyCaseAndKeptAsTyped(t *testing.T) {
	f := newFleet(t)
	odd := "Prod \"<b>\" $(id) 'x'\nÉTÉ"
	if got := f.group(t, odd); got.Name != odd {
		t.Fatalf("%q", got.Name)
	}
	f.group(t, strings.Repeat("é", 60))
	for body, want := range map[string]int{
		`{"name":"ungrouped"}`: 409, `{"name":"EXTERNAL"}`: 409,
		`{"name":"prod \"<B>\" $(ID) 'X'\nété"}`: 409, `{"name":""}`: 422,
		`{"name":"` + strings.Repeat("é", 61) + `"}`: 422, `{"name":"a\u0000b"}`: 422,
		`{"name":"x","extra":1}`: 400, `{"name":null,"name":"y"}`: 400, `null`: 400, `{}`: 422,
	} {
		f.clock.Advance(time.Minute)
		f.send(t, "POST", "/api/v1/groups", "", body, want)
	}
	a, b := f.group(t, "Alpha"), f.group(t, "Beta")
	f.send(t, "PATCH", "/api/v1/groups/{group_id}", "/api/v1/groups/"+b.ID, `{"name":"ALPHA"}`, 409)
	f.send(t, "PATCH", "/api/v1/groups/{group_id}", "/api/v1/groups/"+a.ID, `{"name":"ALPHA"}`, 200)
	f.send(t, "PATCH", "/api/v1/groups/{group_id}", "/api/v1/groups/grp_00000000000000000000000000", `{"name":"z"}`, 404)

	got := f.race(20, func(i int) (string, string, string) {
		return "POST", "/api/v1/groups", `{"name":"` + []string{"straße", "STRAẞE", "Straße", "straße"}[i%4] + `"}`
	})
	if !maps.Equal(got, map[int]int{201: 1, 409: 19}) {
		t.Error(got)
	}
}

func TestFR_HOST_02_1_2_3_H4_3_Tags(t *testing.T) {
	f := newFleet(t)
	token := f.invite(t, "")
	one, two := f.enroll(t, token, "one"), f.enroll(t, token, "two")
	var ids []string
	for i := range 10 {
		ids = append(ids, f.tag(t, fmt.Sprintf("tag-%d", i)).ID)
	}
	all, _ := json.Marshal(ids)
	f.patch(t, one.HostID, `{"tag_ids":`+string(all)+`}`, 200)
	f.patch(t, two.HostID, `{"tag_ids":["`+ids[0]+`"]}`, 200)
	if got := f.host(t, one.HostID); len(got.Tags) != 10 || got.Tags[0].Name != "tag-0" {
		t.Fatal(got.Tags)
	}
	list := into[listPage[tagView]](t, f.get(t, "/api/v1/tags", "", f.viewer), 200)
	if len(list.Items) != 10 || list.Items[0].HostCount != 2 || list.Items[1].HostCount != 1 {
		t.Fatal(list.Items)
	}
	f.send(t, "DELETE", "/api/v1/tags/{tag_id}", "/api/v1/tags/"+ids[0], "", 204)
	f.send(t, "DELETE", "/api/v1/tags/{tag_id}", "/api/v1/tags/"+ids[0], "", 404)
	if a, b := f.host(t, one.HostID).Tags, f.host(t, two.HostID).Tags; len(a) != 9 || len(b) != 0 {
		t.Error(a, b)
	}

	f.tag(t, strings.Repeat("a", 32))
	for body, want := range map[string]int{
		`{"name":"tag-1"}`: 409, `{"name":"Tag-1"}`: 422, `{"name":"a b"}`: 422, `{"name":"é"}`: 422, `{"name":"<i>"}`: 422, `{"name":""}`: 422,
		`{"name":"` + strings.Repeat("a", 33) + `"}`: 422, `{"name":"a\n"}`: 422,
		`{"name":"c","color":"#A1b2C3"}`: 201, `{"name":"d","color":"red"}`: 422, `{"name":"e","color":null}`: 201,
	} {
		f.clock.Advance(time.Minute)
		f.send(t, "POST", "/api/v1/tags", "", body, want)
	}
	if got := f.race(20, func(int) (string, string, string) { return "POST", "/api/v1/tags", `{"name":"same"}` }); !maps.Equal(got, map[int]int{201: 1, 409: 19}) {
		t.Error(got)
	}
	var hosts []string
	for i := range 10 {
		hosts = append(hosts, f.enroll(t, token, fmt.Sprint("h", i)).HostID)
	}
	renamed := f.race(len(hosts), func(i int) (string, string, string) { return "PATCH", "/api/v1/hosts/" + hosts[i], `{"name":"same"}` })
	if !maps.Equal(renamed, map[int]int{200: 1, 409: 9}) {
		t.Error(renamed)
	}
	f.patch(t, one.HostID, `{"tag_ids":["tag_00000000000000000000000000"]}`, 422)
	f.patch(t, one.HostID, `{"tag_ids":["`+ids[1]+`","`+ids[1]+`"]}`, 422)
}

func TestFR_HOST_04_2_3_4_H4_3_AdminEditsAHost(t *testing.T) {
	f := newFleet(t)
	token := f.invite(t, "")
	app, other := f.enroll(t, token, "app"), f.enroll(t, token, "other")
	group := f.group(t, "Production")
	out := into[readmodel.Host](t, f.patch(t, app.HostID, `{"name":"db.prod-1","role":"<PostgreSQL> 16","provider":"Oracle","region":"Jakarta",
		"address":"10.0.0.9","notes":"é\n$(x)","group_id":"`+group.ID+`"}`, 200), 200)
	if out.Name != "db.prod-1" || *out.Role != "<PostgreSQL> 16" || *out.Provider != "Oracle" || *out.Region != "Jakarta" ||
		*out.Address != "10.0.0.9" || *out.Notes != "é\n$(x)" || out.Group.ID != group.ID {
		t.Fatalf("%+v", out)
	}
	if err := f.push(t, app.HostID); err != nil {
		t.Fatal(err)
	}
	if got := f.host(t, app.HostID); got.Name != "db.prod-1" || *got.Address != "10.0.0.9" {
		t.Error("the agent overwrote the admin", got.Name, *got.Address)
	}
	out = into[readmodel.Host](t, f.patch(t, app.HostID, `{"role":null,"provider":"","address":null}`, 200), 200)
	if out.Role != nil || out.Provider != nil || out.Address != nil || *out.Region != "Jakarta" || out.Name != "db.prod-1" {
		t.Errorf("%+v", out)
	}
	if rec := f.patch(t, other.HostID, `{"name":"db.prod-1"}`, 409); code(rec) != "host_name_taken" {
		t.Error(rec.Body)
	}
	f.patch(t, app.HostID, `{"name":"db.prod-1"}`, 200)
	long := func(n int) string { return strings.Repeat("é", n) }
	for body, want := range map[string]int{
		`{"name":"` + strings.Repeat("a", 63) + `"}`: 200, `{"name":"` + strings.Repeat("a", 64) + `"}`: 422,
		`{"name":""}`: 422, `{"name":"App"}`: 422, `{"name":"a b"}`: 422, `{"name":"a_b"}`: 422, `{"name":"<b>"}`: 422, `{"name":"é"}`: 422,
		`{"name":"a\n"}`: 422, `{"name":null}`: 400, `{"group_id":null}`: 400, `{"paused":null}`: 400, `{"tag_ids":null}`: 400,
		`{"role":"` + long(100) + `"}`: 200, `{"role":"` + long(101) + `"}`: 422,
		`{"provider":"` + long(60) + `"}`: 200, `{"provider":"` + long(61) + `"}`: 422,
		`{"region":"` + long(61) + `"}`: 422, `{"address":"` + long(256) + `"}`: 422,
		`{"notes":"` + long(2000) + `"}`: 200, `{"notes":"` + long(2001) + `"}`: 422,
		`{"pasued":true}`: 400, `{"Name":"x"}`: 400, `[]`: 400, `{}`: 200,
		`{"group_id":"grp_00000000000000000000000000"}`: 422,
	} {
		f.clock.Advance(time.Minute)
		f.patch(t, other.HostID, body, want)
	}
	f.patch(t, "hst_00000000000000000000000000", `{}`, 404)
	if rec := f.get(t, "/api/v1/hosts/{host_id}", "/api/v1/hosts/nope", f.viewer); rec.Code != 404 {
		t.Error(rec.Code)
	}
	if !slices.Contains(f.auditRows(t), "host.update ok 1 host 1") {
		t.Error(f.auditRows(t))
	}
}

func TestH4_8_TwoAdminsEditingOneHostLoseNothing(t *testing.T) {
	f := newFleet(t)
	f.addUser(t, "bob@example.test", "admin")
	bob := f.sessionFor(t, "bob@example.test", "admin")
	host := f.enroll(t, f.invite(t, ""), "app")
	for i := range 25 {
		f.clock.Advance(time.Minute)
		var wg sync.WaitGroup
		for as, body := range map[cred]string{f.admin: fmt.Sprintf(`{"role":"r%d"}`, i), bob: fmt.Sprintf(`{"region":"g%d"}`, i)} {
			wg.Go(func() {
				if rec := f.do(request{method: "PATCH", url: "/api/v1/hosts/" + host.HostID, body: body, as: as}); rec.Code != 200 {
					t.Error(rec.Code, rec.Body)
				}
			})
		}
		wg.Wait()
		if got := f.host(t, host.HostID); *got.Role != fmt.Sprint("r", i) || *got.Region != fmt.Sprint("g", i) {
			t.Fatal("an edit was lost", *got.Role, *got.Region)
		}
	}
}

func TestFR_HOST_04_U8d_1_BoundChecksMoveWithTheirHost(t *testing.T) {
	f := newFleet(t)
	edge, lab := f.group(t, "Edge"), f.group(t, "Lab")
	moved, other := f.enroll(t, f.invite(t, edge.ID), "moved").HostID, f.enroll(t, f.invite(t, edge.ID), "other").HostID
	for i, check := range [][2]string{{moved, edge.ID}, {moved, lab.ID}, {other, edge.ID}, {"", "grp_01JFSEED000000000000000100"}} {
		f.exec(t, `INSERT INTO checks (id, name, type, target, host_id, group_id) VALUES (?, ?, 'tcp', 'example.com:443', nullif(?, ''), ?)`,
			fmt.Sprintf("chk_%026d", i), fmt.Sprint(i), check[0], check[1])
	}
	groups := func() (out []string) {
		for _, g := range []groupView{edge, lab} {
			out = append(out, strings.Join(f.strings(t, "SELECT name FROM checks WHERE group_id = '"+g.ID+"' ORDER BY name"), " "))
		}
		return out
	}
	want := func(step string, edgeChecks, labChecks string) {
		t.Helper()
		if got := groups(); got[0] != edgeChecks || got[1] != labChecks {
			t.Fatalf("%s: Edge holds %q and Lab %q, want %q and %q", step, got[0], got[1], edgeChecks, labChecks)
		}
	}
	f.patch(t, moved, `{"group_id":"`+edge.ID+`","role":"web"}`, 200)
	want("the group it already has", "0 2", "1")
	f.patch(t, moved, `{"name":"other","group_id":"`+lab.ID+`"}`, 409)
	want("a refused change", "0 2", "1")
	f.patch(t, moved, `{"name":"renamed"}`, 200)
	want("no group sent", "0 2", "1")
	f.patch(t, moved, `{"group_id":"`+lab.ID+`"}`, 200)
	want("moved", "2", "0 1")
	if got := f.strings(t, "SELECT DISTINCT updated_at = created_at FROM checks"); !slices.Equal(got, []string{"1"}) {
		t.Fatal("a move counts as a change of what the check asks, so the alert forgets since when it fails")
	}
	if got := f.strings(t, "SELECT group_id FROM checks WHERE name = '3'"); got[0] != "grp_01JFSEED000000000000000100" {
		t.Fatalf("a check without a host moved to %s", got[0])
	}
}

func TestFR_HOST_05_1_2_3_H4_2_StatusOverTheAPI(t *testing.T) {
	f := newFleet(t)
	host := f.enroll(t, f.invite(t, ""), "app")
	check := func(step, status, reason, presence string) readmodel.Host {
		t.Helper()
		got := f.host(t, host.HostID)
		have := ""
		if got.StatusReason != nil {
			have = *got.StatusReason
		}
		if string(got.Status) != status || have != reason || string(got.Presence.State) != presence {
			t.Errorf("%s: %s %q %s, want %s %q %s", step, got.Status, have, got.Presence.State, status, reason, presence)
		}
		return got
	}
	f.clock.Advance(time.Hour)
	if got := check("enrolled", "pending", "Waiting for first heartbeat", "never_seen"); got.Latest != nil || got.Presence.LastSeenAt != nil {
		t.Errorf("%+v", got)
	}
	if err := f.push(t, host.HostID); err != nil {
		t.Fatal(err)
	}
	got := check("first push", "ok", "", "online")
	latest := got.Latest
	if latest == nil || *latest.CPUPct != 12.5 || *latest.MemUsedPct != 75 || *latest.MemAvailPct != 25 || *latest.DiskUsedPct != 75 ||
		*latest.DiskWorstMount != "/" || latest.Load1 != nil || len(latest.Disks) != 2 || latest.Disks[1].Mount != "/var" ||
		!got.AgentOutdated || *got.AgentVersion != "0.0.9" || got.Presence.ClockSkewed ||
		*got.Presence.ReportedIntervalSeconds != 15 || got.OpenIncidentCount != 0 {
		t.Fatalf("%+v %+v", got, latest)
	}
	f.incident(t, "1", host.HostID, "log", "open", "host rebooted")
	check("a log incident", "ok", "", "online")
	f.incident(t, "2", host.HostID, "today", "open", "RAM low")
	check("today", "warn", "RAM low", "online")
	f.incident(t, "3", host.HostID, "wake", "open", "Disk almost full on /var")
	if got := check("wake", "crit", "Disk almost full on /var", "online"); got.OpenIncidentCount != 2 {
		t.Error(got.OpenIncidentCount)
	}
	f.exec(t, "UPDATE incidents SET status = 'ack', acked_at = 1")
	check("acknowledged", "crit", "Disk almost full on /var", "online")
	f.exec(t, "UPDATE incidents SET status = 'resolved', resolve_reason = 'manual', resolved_at = 1")
	check("resolved", "ok", "", "online")

	f.exec(t, "UPDATE hub_settings SET timezone = 'Asia/Jakarta'")
	seen := *f.host(t, host.HostID).Presence.LastSeenAt
	f.clock.Advance(5 * time.Minute)
	jakarta := seen.Add(7 * time.Hour).Format("15:04")
	got = check("silent", "crit", "No heartbeat since "+jakarta, "offline")
	if got.Latest != nil || !got.Presence.OfflineSince.Equal(seen) || !got.Presence.LastSeenAt.Equal(seen) {
		t.Errorf("%+v", got.Presence)
	}
}

func cpu(pct float64) func(*proto.PushRequest) {
	return func(r *proto.PushRequest) { r.Samples[0].CPUPct = &pct }
}

func TestFR_METRIC_05_AHubClockThatWasAheadHidesNeitherADeadHostNorItsNewSamples(t *testing.T) {
	f := newFleet(t)
	host := f.enroll(t, f.invite(t, ""), "app")
	f.clock.Advance(6 * time.Hour)
	if err := f.push(t, host.HostID, cpu(90)); err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(-6 * time.Hour)
	if err := f.push(t, host.HostID, cpu(10)); err != nil {
		t.Fatal(err)
	}
	if got := f.host(t, host.HostID); got.Latest == nil || *got.Latest.CPUPct != 10 || !got.Presence.LastSeenAt.Equal(f.clock.Now().Add(-time.Second).Truncate(time.Second)) {
		t.Errorf("%+v %+v", got.Presence, got.Latest)
	}
	f.clock.Advance(2 * time.Minute)
	if got := f.host(t, host.HostID); got.Status != "crit" || got.Presence.State != "offline" {
		t.Error(got.Status, got.Presence.State)
	}
}

func TestFR_HOST_06_3_4_PauseAndResume(t *testing.T) {
	f := newFleet(t)
	host := f.enroll(t, f.invite(t, ""), "app")
	if err := f.push(t, host.HostID); err != nil {
		t.Fatal(err)
	}
	paused := into[readmodel.Host](t, f.patch(t, host.HostID, `{"paused":true}`, 200), 200)
	if !paused.Paused || paused.PausedAt == nil || paused.Status != "paused" {
		t.Fatalf("%+v", paused)
	}
	f.clock.Advance(time.Minute)
	again := into[readmodel.Host](t, f.patch(t, host.HostID, `{"paused":true}`, 200), 200)
	if !again.PausedAt.Equal(*paused.PausedAt) {
		t.Error("pausing twice moved paused_at")
	}
	if err := f.push(t, host.HostID); err != nil {
		t.Fatal(err)
	}
	if got := f.host(t, host.HostID); got.Status != "paused" || got.Latest == nil {
		t.Errorf("a paused host still stores samples: %+v", got)
	}
	resumed := into[readmodel.Host](t, f.patch(t, host.HostID, `{"paused":false}`, 200), 200)
	if resumed.Paused || resumed.PausedAt != nil || resumed.Status != "ok" {
		t.Errorf("%+v", resumed)
	}
	f.incident(t, "1", host.HostID, "wake", "open", "about app")
	f.exec(t, "CREATE TRIGGER refuse BEFORE UPDATE ON incidents BEGIN SELECT RAISE(ABORT, 'refused'); END")
	f.patch(t, host.HostID, `{"paused":true}`, 500)
	if f.host(t, host.HostID).Paused {
		t.Error("the pause was kept although closing its incidents failed")
	}
}

func TestFR_HOST_07_1_2_4_DeleteHost(t *testing.T) {
	f := newFleet(t)
	token := f.invite(t, "")
	gone, kept := f.enroll(t, token, "gone"), f.enroll(t, token, "kept")
	for _, id := range []string{gone.HostID, kept.HostID} {
		if err := f.push(t, id); err != nil {
			t.Fatal(err)
		}
	}
	f.exec(t, `INSERT INTO checks (id, name, type, target, host_id) VALUES ('chk_00000000000000000000000001', 'c', 'icmp', 'example.test', ?)`, gone.HostID)
	before := f.metricRows(t, kept.HostID)
	f.incident(t, "1", gone.HostID, "wake", "open", "about gone")
	f.incident(t, "2", kept.HostID, "wake", "open", "about kept")
	url := "/api/v1/hosts/" + gone.HostID
	f.send(t, "DELETE", "/api/v1/hosts/{host_id}", url, "", 204)
	if _, ok := f.agents.Host(gone.AgentSecret); ok {
		t.Error("the agent secret still authenticates")
	}
	if err := f.push(t, gone.HostID); !errors.Is(err, ingest.ErrUnknownHost) {
		t.Error(err)
	}
	if n := f.metricRows(t, gone.HostID); n != 0 {
		t.Error(n, "metric rows left")
	}
	if f.metricRows(t, kept.HostID) != before || before == 0 {
		t.Error("another host lost rows")
	}
	if got := f.strings(t, "SELECT DISTINCT actor_label FROM incident_events"); !slices.Equal(got, []string{"admin"}) {
		t.Error("viewers read the timeline, so it names no email", got)
	}
	if got := f.strings(t, "SELECT coalesce(host_id, '-') || ' ' || removed_host_name FROM checks"); !slices.Equal(got, []string{"- gone"}) {
		t.Error("the bound check did not become standalone", got)
	}
	want := []string{"about gone resolved host_deleted host_deleted gone", "about kept open - - -"}
	if got := f.strings(t, `SELECT i.title || ' ' || i.status || ' ' || coalesce(i.resolve_reason, '-') || ' ' || coalesce(e.type, '-') || ' ' ||
		coalesce(i.host_name, iif(i.status = 'resolved', 'gone', '-')) FROM incidents i LEFT JOIN incident_events e ON e.incident_id = i.id
		ORDER BY i.title`); !slices.Equal(got, want) {
		t.Error(got)
	}
	if !slices.Contains(f.auditRows(t), "host.delete ok 1 host 1") {
		t.Error(f.auditRows(t))
	}
	f.send(t, "DELETE", "/api/v1/hosts/{host_id}", url, "", 404)
}

func TestFR_HOST_07_AFailedDeleteKeepsTheHistoryAndCanBeRepeated(t *testing.T) {
	f := newFleet(t)
	host := f.enroll(t, f.invite(t, ""), "app")
	if err := f.push(t, host.HostID); err != nil {
		t.Fatal(err)
	}
	before := f.metricRows(t, host.HostID)
	f.exec(t, "CREATE TRIGGER refuse BEFORE DELETE ON hosts BEGIN SELECT RAISE(ABORT, 'refused'); END")
	url := "/api/v1/hosts/" + host.HostID
	if rec := f.send(t, "DELETE", "/api/v1/hosts/{host_id}", url, "", 500); strings.Contains(rec.Body.String(), "refused") {
		t.Error(rec.Body)
	}
	if _, ok := f.agents.Host(host.AgentSecret); !ok {
		t.Error("the secret of a host that is still there was revoked")
	}
	if n := f.metricRows(t, host.HostID); n != before || n == 0 {
		t.Error("metric rows went from", before, "to", n)
	}
	if err := f.push(t, host.HostID); err != nil {
		t.Error("a host that was not deleted cannot report", err)
	}
	if got := f.host(t, host.HostID); got.Status != "ok" || got.Latest == nil {
		t.Errorf("%+v", got)
	}
	f.exec(t, "DROP TRIGGER refuse")
	f.send(t, "DELETE", "/api/v1/hosts/{host_id}", url, "", 204)
	if _, ok := f.agents.Host(host.AgentSecret); ok {
		t.Error("a deleted host keeps its secret")
	}
	if err := f.push(t, host.HostID); !errors.Is(err, ingest.ErrUnknownHost) {
		t.Error("a deleted host still reports", err)
	}
	if n := f.metricRows(t, host.HostID); n != 0 {
		t.Error(n, "metric rows left")
	}
}

func TestFR_HOST_07_ASweepThatFailsStillDeletesTheHost(t *testing.T) {
	f := newFleet(t)
	host := f.enroll(t, f.invite(t, ""), "app")
	if err := f.push(t, host.HostID); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Metrics.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
		_, err := tx.Exec("CREATE TRIGGER refuse BEFORE DELETE ON host_samples BEGIN SELECT RAISE(ABORT, 'refused'); END")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	url := "/api/v1/hosts/" + host.HostID
	f.send(t, "DELETE", "/api/v1/hosts/{host_id}", url, "", 204)
	f.send(t, "DELETE", "/api/v1/hosts/{host_id}", url, "", 404)
	if !strings.Contains(f.logs.String(), "not swept") || !strings.Contains(f.logs.String(), host.HostID) {
		t.Error("the failed sweep is not in the log")
	}
}

func TestFR_HOST_07_1_2_H4_1_DeleteWhilePushesRun(t *testing.T) {
	f := newFleet(t)
	token := f.invite(t, "")
	for i := range 10 {
		f.clock.Advance(time.Minute)
		host := f.enroll(t, token, fmt.Sprint("h", i))
		if err := f.push(t, host.HostID); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		stop := make(chan struct{})
		for range 4 {
			wg.Go(func() {
				for {
					select {
					case <-stop:
						return
					default:
					}
					if err := f.push(t, host.HostID); err != nil && !errors.Is(err, ingest.ErrUnknownHost) {
						t.Error(err)
						return
					}
					<-f.agents.Touch(t.Context(), host.HostID, f.clock.Now())
				}
			})
		}
		rec := f.do(request{method: "DELETE", url: "/api/v1/hosts/" + host.HostID, as: f.admin})
		close(stop)
		wg.Wait()
		if rec.Code != 204 {
			t.Fatal(rec.Code, rec.Body)
		}
		if n := f.metricRows(t, host.HostID); n != 0 {
			t.Fatal(n, "metric rows left after round", i)
		}
		if err := f.push(t, host.HostID); !errors.Is(err, ingest.ErrUnknownHost) {
			t.Fatal(err)
		}
	}
}

func TestFR_HOST_08_1_2_FiltersSortsAndPages(t *testing.T) {
	f := newFleet(t)
	group, red, blue := f.group(t, "Edge"), f.tag(t, "red"), f.tag(t, "blue")
	token := f.invite(t, "")
	ids := map[string]string{}
	for _, name := range []string{"charlie", "alpha", "echo", "bravo", "delta"} {
		ids[name] = f.enroll(t, token, name).HostID
	}
	f.patch(t, ids["alpha"], `{"group_id":"`+group.ID+`","tag_ids":["`+red.ID+`","`+blue.ID+`"],"role":"Caddy EDGE proxy"}`, 200)
	f.patch(t, ids["bravo"], `{"group_id":"`+group.ID+`","tag_ids":["`+red.ID+`"],"provider":"Hetzner"}`, 200)
	f.patch(t, ids["charlie"], `{"tag_ids":["`+red.ID+`","`+blue.ID+`"],"address":"Mail.Example.test"}`, 200)
	f.patch(t, ids["delta"], `{"paused":true}`, 200)
	for _, name := range []string{"bravo", "charlie", "echo"} {
		if err := f.push(t, ids[name]); err != nil {
			t.Fatal(err)
		}
	}
	f.incident(t, "1", ids["echo"], "wake", "open", "x")
	f.incident(t, "2", ids["charlie"], "today", "open", "y")

	for query, want := range map[string][]string{
		"":                               {"echo", "charlie", "bravo", "alpha", "delta"},
		"sort=name":                      {"alpha", "bravo", "charlie", "delta", "echo"},
		"sort=created_at":                {"charlie", "alpha", "echo", "bravo", "delta"},
		"sort=name&group_id=" + group.ID: {"alpha", "bravo"},
		"sort=name&tag_id=" + red.ID:     {"alpha", "bravo", "charlie"},
		"sort=name&tag_id=" + red.ID + "," + blue.ID:  {"alpha", "charlie"},
		"group_id=" + group.ID + "&tag_id=" + blue.ID: {"alpha"},
		"status=crit":           {"echo"},
		"status=warn":           {"charlie"},
		"status=ok":             {"bravo"},
		"status=pending":        {"alpha"},
		"status=paused":         {"delta"},
		"q=edge":                {"alpha"},
		"q=HETZ":                {"bravo"},
		"q=mail.example":        {"charlie"},
		"q=LPH":                 {"alpha"},
		"sort=name&q=203.0.113": {"alpha", "bravo", "delta", "echo"},
		"q=nothing":             nil,
		"group_id=grp_00000000000000000000000000": nil,
	} {
		if got := f.names(t, query); !slices.Equal(got, want) {
			t.Error(query, got, want)
		}
	}
	for _, sort := range []string{"severity", "name", "created_at"} {
		var paged []string
		url := "/api/v1/hosts?limit=2&sort=" + sort
		for next := url; next != ""; {
			page := into[listPage[readmodel.Host]](t, f.get(t, "/api/v1/hosts", next, f.viewer), 200)
			for _, h := range page.Items {
				paged = append(paged, h.Name)
			}
			next = ""
			if page.NextCursor != nil {
				next = url + "&cursor=" + *page.NextCursor
			}
		}
		if want := f.names(t, "sort="+sort); !slices.Equal(paged, want) {
			t.Error(sort, paged, want)
		}
	}
	for _, query := range []string{"sort=cpu", "status=down", "group_id=x", "tag_id=x", "limit=0", "limit=201", "limit=a", "cursor=%25"} {
		if rec := f.get(t, "/api/v1/hosts", "/api/v1/hosts?"+query, f.viewer); rec.Code != 400 {
			t.Error(query, rec.Code)
		}
	}
	if rec := f.do(request{method: http.MethodPatch, url: "/api/v1/hosts/" + ids["alpha"], body: `{}`, as: f.viewer}); rec.Code != 403 {
		t.Error("a viewer patched a host", rec.Code)
	}
}
