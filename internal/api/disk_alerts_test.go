package api

import (
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/18cygnus/hostwatch/internal/proto"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func TestFR_ALERT_16_ARY125_AnAdminSwitchesTheAlertsOfOneDisk(t *testing.T) {
	f := newFleet(t)
	log := slog.New(slog.DiscardHandler)
	handlers := AccountHandlers(f.auth, f.clock, log)
	maps.Copy(handlers, InventoryHandlers(f.db, f.agents, f.engine, f.clock, log))
	maps.Copy(handlers, RuleHandlers(f.db, func(string, any) {}, f.engine, f.clock, log))
	f.handler = f.serve(log, handlers)
	over := func() []float64 {
		t.Helper()
		var out struct {
			Firing []firingHost `json:"firing_now"`
		}
		rec := f.send(t, "POST", "/api/v1/alert-rules/preview", "/api/v1/alert-rules/preview",
			`{"kind":"metric_threshold","params":{"metric":"disk","operator":"above","threshold":90,"clear_threshold":80,"recover_for_seconds":0}}`, http.StatusOK)
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		values := []float64{}
		for _, h := range out.Firing {
			values = append(values, h.Value)
		}
		return values
	}
	id := f.enroll(t, f.invite(t, ""), "db").HostID
	used := func(pct int64) *int64 { return &pct }
	if err := f.push(t, id, func(p *proto.PushRequest) {
		p.Samples[0].Disks = []proto.Disk{{Mount: "/", TotalBytes: 100, UsedBytes: used(20)}, {Mount: "/data", TotalBytes: 100, UsedBytes: used(96)},
			{Mount: "/run/media/a/usb", TotalBytes: 100, UsedBytes: used(99)}}
	}); err != nil {
		t.Fatal(err)
	}
	f.incident(t, "1", id, "today", "open", "db disk /data at 96%")
	f.exec(t, "UPDATE incidents SET dedup_key = 'r|host:' || host_id || '|mount:/data', metric_key = 'disk'")
	worst := func() string { return *f.host(t, id).Latest.DiskWorstMount }
	if got := worst(); got != "/data" {
		t.Fatal(got)
	}
	const path = "/api/v1/hosts/{host_id}/disk-alerts"
	url := "/api/v1/hosts/" + id + "/disk-alerts"
	for name, c := range map[string]struct {
		url, body string
		as        cred
		status    int
	}{
		"a viewer":                 {url, `{"mount":"/data","alerts":false}`, f.viewer, http.StatusForbidden},
		"nobody":                   {url, `{"mount":"/data","alerts":false}`, cred{}, http.StatusUnauthorized},
		"a mount never reported":   {url, `{"mount":"/nope","alerts":false}`, f.admin, http.StatusUnprocessableEntity},
		"a file manager disk":      {url, `{"mount":"/run/media/a/usb","alerts":false}`, f.admin, http.StatusUnprocessableEntity},
		"no mount":                 {url, `{"alerts":false}`, f.admin, http.StatusUnprocessableEntity},
		"no state":                 {url, `{"mount":"/data"}`, f.admin, http.StatusUnprocessableEntity},
		"a host that is not there": {"/api/v1/hosts/hst_00000000000000000000000000/disk-alerts", `{"mount":"/data","alerts":false}`, f.admin, http.StatusNotFound},
	} {
		if rec := f.call(t, path, request{method: "PUT", url: c.url, body: c.body, as: c.as}); rec.Code != c.status {
			t.Error(name, rec.Code, rec.Body)
		}
	}
	rows := func() int {
		return f.count(t, "SELECT count(*) FROM audit_events WHERE action = 'host.disk_alerts'")
	}
	if rows() != 0 || worst() != "/data" {
		t.Fatal("a refused request changed something")
	}
	set := func(alerts string) (out diskAlerts) {
		t.Helper()
		rec := f.send(t, "PUT", path, url, `{"mount":"/data","alerts":`+alerts+`}`, http.StatusOK)
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if got := over(); !slices.Equal(got, []float64{96}) {
		t.Error("fires right now", got)
	}
	if got := set("false"); got != (diskAlerts{"/data", false, 1}) {
		t.Error(got)
	}
	if got := over(); len(got) != 0 {
		t.Error("a disk that is off fires right now", got)
	}
	if got := set("false"); got.Closed != 0 || rows() != 1 {
		t.Error("the same state again", got, rows())
	}
	h := f.host(t, id)
	if !slices.Equal(h.AlertsOffMounts, []string{"/data"}) || worst() != "/" || *h.Latest.DiskUsedPct != 20 || len(h.Latest.Disks) != 3 || h.OpenIncidentCount != 0 {
		t.Error(h.AlertsOffMounts, worst(), h.Latest.Disks, h.OpenIncidentCount)
	}
	if listed := f.get(t, "/api/v1/hosts", "/api/v1/hosts", f.viewer).Body.String(); !strings.Contains(listed, `"alerts_off_mounts":["/data"]`) || !strings.Contains(listed, `"disk_worst_mount":"/"`) {
		t.Error(listed)
	}
	if f.count(t, `SELECT count(*) FROM audit_events WHERE action = 'host.disk_alerts' AND meta_json ->> 'mount' = '/data' AND meta_json ->> 'alerts' = 0 AND meta_json ->> 'incidents_closed' = 1`) != 1 {
		t.Error("audit")
	}
	if got := set("true"); !got.Alerts || rows() != 2 || worst() != "/data" || f.host(t, id).AlertsOffMounts != nil {
		t.Error(got, rows())
	}
	set("false")
	if err := f.db.Metrics.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
		_, err := tx.Exec("DELETE FROM host_disks_1m")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if got := set("true"); !got.Alerts || f.count(t, "SELECT count(*) FROM disk_alerts_off") != 0 {
		t.Error("a disk that is off and no longer reported cannot be switched on again", got)
	}
	before := rows()
	if got := set("true"); !got.Alerts || rows() != before {
		t.Error("switching on again what is on", got, rows())
	}
	f.send(t, "PUT", path, url, `{"mount":"/data","alerts":false}`, http.StatusUnprocessableEntity)
	if err := f.db.Hostwatch.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
		_, err := tx.Exec("INSERT INTO disk_alerts_off (host_id, mount, off_at) VALUES (?, '/data', 1)", id)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	f.send(t, "DELETE", "/api/v1/hosts/{host_id}", "/api/v1/hosts/"+id, "", http.StatusNoContent)
	if f.count(t, "SELECT count(*) FROM disk_alerts_off") != 0 {
		t.Error("the rows of a deleted host stay")
	}
}

func (f *fleet) count(t *testing.T, query string) (n int) {
	t.Helper()
	if err := f.db.Hostwatch.Reader.Do(t.Context(), func(tx *sqlitex.Tx) error { return tx.QueryRow(query).Scan(&n) }); err != nil {
		t.Fatal(err)
	}
	return n
}
