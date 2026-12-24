package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/proto"
	"github.com/18cygnus/hostwatch/internal/store/readmodel"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func (f *fleet) reporting(t *testing.T, name string, change ...func(*proto.PushRequest)) string {
	t.Helper()
	host := f.enroll(t, f.invite(t, ""), name)
	if err := f.push(t, host.HostID, change...); err != nil {
		t.Fatal(err)
	}
	return host.HostID
}

func disks(mounts ...string) func(*proto.PushRequest) {
	return func(r *proto.PushRequest) {
		used := int64(10)
		r.Samples[0].Disks = nil
		for _, mount := range mounts {
			r.Samples[0].Disks = append(r.Samples[0].Disks, proto.Disk{Mount: mount, TotalBytes: 100, UsedBytes: &used})
		}
	}
}

func TestFR_HOST_05_A3_LatestIsTheNewestSample(t *testing.T) {
	f := newFleet(t)
	id := f.reporting(t, "app", cpu(10))
	f.clock.Advance(time.Minute)
	if err := f.push(t, id, cpu(20)); err != nil {
		t.Fatal(err)
	}
	if got := f.host(t, id); *got.Latest.CPUPct != 20 {
		t.Error(*got.Latest.CPUPct)
	}
}

func TestFR_HOST_05_A3_TheReportedIntervalDecidesOffline(t *testing.T) {
	f := newFleet(t)
	id := f.reporting(t, "app", func(r *proto.PushRequest) { r.IntervalSeconds = 60 })
	f.clock.Advance(179 * time.Second)
	if got := f.host(t, id); got.Status != readmodel.StatusOK || *got.Presence.ReportedIntervalSeconds != 60 {
		t.Error("three reported intervals have not passed:", got.Status)
	}
	f.clock.Advance(time.Second)
	if got := f.host(t, id); got.Status != readmodel.StatusCrit {
		t.Error(got.Status)
	}
}

func TestFR_HOST_04_A3_OnlyTheDisksOfTheNewestMinuteAreListed(t *testing.T) {
	f := newFleet(t)
	id := f.reporting(t, "app", disks("/", "/unmounted"))
	f.clock.Advance(time.Minute)
	if err := f.push(t, id, disks("/")); err != nil {
		t.Fatal(err)
	}
	if got := f.host(t, id).Latest.Disks; len(got) != 1 || got[0].Mount != "/" {
		t.Error(got)
	}
}

func TestFR_HOST_05_A3_TheNewestIncidentOfAnUrgencyIsTheReason(t *testing.T) {
	f := newFleet(t)
	id := f.reporting(t, "app")
	f.incident(t, "1", id, "today", "open", "opened second")
	f.incident(t, "2", id, "today", "open", "opened first")
	f.exec(t, "UPDATE incidents SET opened_at = 200 WHERE title = 'opened second'")
	f.exec(t, "UPDATE incidents SET opened_at = 100 WHERE title = 'opened first'")
	if got := f.host(t, id); *got.StatusReason != "opened second" || got.OpenIncidentCount != 2 {
		t.Error(*got.StatusReason, got.OpenIncidentCount)
	}
}

func TestFR_AGENT_12_A3_ClockSkewAndOutdatedAgentAreFlaggedOnlyWhenTrue(t *testing.T) {
	f := newFleet(t)
	report := func(name string, skew time.Duration, version string) readmodel.Host {
		return f.host(t, f.reporting(t, name, func(r *proto.PushRequest) { r.SentAt, r.AgentVersion = r.SentAt.Add(skew), version }))
	}
	if got := report("skewed", -6*time.Minute, "0.1.0"); !got.Presence.ClockSkewed || got.AgentOutdated {
		t.Errorf("%+v outdated=%v", got.Presence, got.AgentOutdated)
	}
	if got := report("steady", 4*time.Minute, "0.0.9"); got.Presence.ClockSkewed || !got.AgentOutdated {
		t.Errorf("%+v outdated=%v", got.Presence, got.AgentOutdated)
	}
}

func TestAC_API_16_A3_FiftyPerPageAndNoCursorOnTheLastPage(t *testing.T) {
	f := newFleet(t)
	add := func(from, to int) {
		for i := from; i < to; i++ {
			f.exec(t, "INSERT INTO tags (id, name, created_at) VALUES (?, ?, 0)", fmt.Sprintf("tag_%026d", i), fmt.Sprintf("t%03d", i))
		}
	}
	page := func(query string) listPage[tagView] {
		return into[listPage[tagView]](t, f.get(t, "/api/v1/tags", "/api/v1/tags?"+query, f.viewer), 200)
	}
	add(0, 50)
	if got := page(""); len(got.Items) != 50 || got.NextCursor != nil {
		t.Error("exactly one page:", len(got.Items), got.NextCursor)
	}
	add(50, 51)
	first := page("")
	if len(first.Items) != 50 || first.NextCursor == nil {
		t.Fatal(len(first.Items), first.NextCursor)
	}
	if got := page("cursor=" + *first.NextCursor); len(got.Items) != 1 || got.Items[0].Name != "t050" || got.NextCursor != nil {
		t.Error(got.Items, got.NextCursor)
	}
}

func TestFR_HOST_04_A3_NullClearsEveryNullableField(t *testing.T) {
	f := newFleet(t)
	id := f.reporting(t, "app")
	f.patch(t, id, `{"role":"a","provider":"b","region":"c","address":"d","notes":"e"}`, 200)
	got := into[map[string]any](t, f.patch(t, id, `{"role":null,"provider":null,"region":null,"address":null,"notes":null}`, 200), 200)
	for _, field := range []string{"role", "provider", "region", "address", "notes"} {
		if got[field] != nil {
			t.Error(field, got[field])
		}
	}
}

func TestFR_AUTH_09_A3_GroupAndTagChangesAreAudited(t *testing.T) {
	f := newFleet(t)
	group := f.group(t, "Edge")
	f.send(t, "PATCH", "/api/v1/groups/{group_id}", "/api/v1/groups/"+group.ID, `{"name":"Core"}`, 200)
	f.send(t, "DELETE", "/api/v1/groups/{group_id}", "/api/v1/groups/"+group.ID, "", 204)
	tag := f.tag(t, "db")
	f.send(t, "DELETE", "/api/v1/tags/{tag_id}", "/api/v1/tags/"+tag.ID, "", 204)
	got := slices.DeleteFunc(f.auditRows(t), func(row string) bool { return !strings.HasPrefix(row, "group.") && !strings.HasPrefix(row, "tag.") })
	want := []string{"group.create ok 1 group 1", "group.update ok 1 group 1", "group.delete ok 1 group 1", "tag.create ok 1 tag 1", "tag.delete ok 1 tag 1"}
	if !slices.Equal(got, want) {
		t.Error(got)
	}
}

func TestFR_HOST_02_A3_AHostTakesAtMostTwentyTags(t *testing.T) {
	f := newFleet(t)
	id := f.reporting(t, "app")
	var ids []string
	for i := range 21 {
		ids = append(ids, fmt.Sprintf("tag_%026d", i))
		f.exec(t, "INSERT INTO tags (id, name) VALUES (?, ?)", ids[i], fmt.Sprintf("t%d", i))
	}
	body := func(n int) string {
		list, _ := json.Marshal(ids[:n])
		return `{"tag_ids":` + string(list) + `}`
	}
	f.patch(t, id, body(20), 200)
	f.patch(t, id, body(21), 422)
}

func TestFR_HOST_07_A3_ADeleteFinishesAfterTheClientHangsUp(t *testing.T) {
	f := newFleet(t)
	id := f.reporting(t, "app")
	ctx, hangUp := context.WithCancel(t.Context())
	held, release := make(chan struct{}), make(chan struct{})
	go f.db.Hostwatch.Writer.Do(context.Background(), func(*sqlitex.Tx) error {
		close(held)
		<-release
		return nil
	})
	<-held
	go func() {
		time.Sleep(200 * time.Millisecond)
		hangUp()
		close(release)
	}()
	req := httptest.NewRequest(http.MethodDelete, "/api/v1/hosts/"+id, nil).WithContext(ctx)
	req.AddCookie(&http.Cookie{Name: "hw_session", Value: f.admin.cookie})
	req.Header.Set("X-CSRF-Token", f.admin.csrf)
	req.Header.Set("Origin", hubURL)
	req.Host = "hub.example.test"
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	if rec.Code != 204 || f.metricRows(t, id) != 0 || len(f.strings(t, "SELECT id FROM hosts")) != 0 {
		t.Error(rec.Code, rec.Body, f.metricRows(t, id))
	}
}

func TestFR_HOST_04_A6_EveryHostOfAPageGetsItsOwnDisksTagsAndIncidents(t *testing.T) {
	f := newFleet(t)
	a, b := f.reporting(t, "a", disks("/", "/a")), f.reporting(t, "b", disks("/b"))
	f.enroll(t, f.invite(t, ""), "silent")
	f.patch(t, a, `{"tag_ids":["`+f.tag(t, "one").ID+`"]}`, 200)
	f.patch(t, b, `{"tag_ids":["`+f.tag(t, "two").ID+`"]}`, 200)
	f.incident(t, "1", a, "today", "open", "about a")
	f.incident(t, "2", b, "wake", "open", "about b")
	want := map[string]string{"a": "/ /a|one|about a", "b": "/b|two|about b", "silent": "||"}
	describe := func(h readmodel.Host) string {
		var mounts, tags []string
		if h.Latest != nil {
			for _, d := range h.Latest.Disks {
				mounts = append(mounts, d.Mount)
			}
		}
		for _, tag := range h.Tags {
			tags = append(tags, tag.Name)
		}
		reason := ""
		if h.StatusReason != nil && h.Status != readmodel.StatusPending {
			reason = *h.StatusReason
		}
		return strings.Join(mounts, " ") + "|" + strings.Join(tags, " ") + "|" + reason
	}
	page := into[listPage[readmodel.Host]](t, f.get(t, "/api/v1/hosts", "/api/v1/hosts", f.viewer), 200)
	if len(page.Items) != 3 {
		t.Fatal(page.Items)
	}
	for _, h := range page.Items {
		if got := describe(h); got != want[h.Name] {
			t.Error("list", h.Name, got)
		}
		if got := describe(f.host(t, h.ID)); got != want[h.Name] {
			t.Error("detail", h.Name, got)
		}
	}
}

func TestFR_AUTH_09_A7_TheAuditOfAHostEditNamesTheFieldsAndThePause(t *testing.T) {
	f := newFleet(t)
	id := f.reporting(t, "app")
	for i, body := range []string{`{"notes":"x","role":null}`, `{"paused":true}`, `{"paused":false,"tag_ids":[]}`, `{}`} {
		f.clock.Advance(time.Minute)
		f.patch(t, id, body, 200)
		want := []string{`{"fields":["notes","role"]}`, `{"fields":["paused"],"paused":true}`, `{"fields":["paused","tag_ids"],"paused":false}`, `{"fields":[]}`}[i]
		got := f.strings(t, "SELECT meta_json FROM audit_events WHERE action = 'host.update' ORDER BY rowid DESC LIMIT 1")
		if !slices.Equal(got, []string{want}) {
			t.Error(body, got)
		}
	}
}

func TestFR_HUB_07_H5_9_TheHostListAnswers304UntilTimeAloneChangesAStatus(t *testing.T) {
	f := newFleet(t)
	f.reporting(t, "app")
	list := func(match string) *httptest.ResponseRecorder {
		return f.call(t, "/api/v1/hosts", request{method: "GET", url: "/api/v1/hosts", as: f.viewer, header: map[string]string{"If-None-Match": match}})
	}
	first := list("")
	tag := first.Header().Get("ETag")
	if first.Code != 200 || !strings.HasPrefix(tag, `W/"`) || !strings.HasSuffix(tag, `"`) {
		t.Fatal(first.Code, tag)
	}
	f.clock.Advance(20 * time.Second)
	for _, match := range []string{tag, strings.TrimPrefix(tag, "W/"), `W/"other", ` + tag, "*"} {
		if got := list(match); got.Code != 304 || got.Body.Len() != 0 || got.Header().Get("ETag") != tag {
			t.Error(match, got.Code, got.Body, got.Header().Get("ETag"))
		}
	}
	if got := list(`W/"other"`); got.Code != 200 || got.Body.String() != first.Body.String() {
		t.Error(got.Code, got.Body)
	}
	f.clock.Advance(time.Minute)
	changed := list(tag)
	if changed.Code != 200 || changed.Header().Get("ETag") == tag || !strings.Contains(changed.Body.String(), `"status":"crit"`) {
		t.Error(changed.Code, changed.Header().Get("ETag"), changed.Body)
	}
}

func TestFR_HOST_04_V2_HostTextFieldsRefuseNULLikeGroupNames(t *testing.T) {
	f := newFleet(t)
	id := f.reporting(t, "app")
	for _, field := range []string{"role", "provider", "region", "address", "notes"} {
		f.clock.Advance(time.Minute)
		before := into[map[string]any](t, f.get(t, "/api/v1/hosts/{host_id}", "/api/v1/hosts/"+id, f.viewer), 200)[field]
		rec := f.patch(t, id, `{"`+field+`":"a\u0000b"}`, 422)
		if !strings.Contains(rec.Body.String(), `"field":"`+field+`"`) || !strings.Contains(rec.Body.String(), `"code":"invalid_format"`) {
			t.Error(field, rec.Body)
		}
		if got := into[map[string]any](t, f.get(t, "/api/v1/hosts/{host_id}", "/api/v1/hosts/"+id, f.viewer), 200)[field]; got != before {
			t.Error(field, "changed to", got)
		}
	}
}
