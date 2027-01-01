package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/ids"
	"github.com/18cygnus/hostwatch/internal/secrets"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const settingsPath = "/api/v1/hub/settings"

type updatedReply struct {
	Settings map[string]any `json:"settings"`
	Warnings []string       `json:"warnings"`
}

func (w *hubWorld) patch(t *testing.T, as cred, body string) updatedReply {
	t.Helper()
	return into[updatedReply](t, w.call(t, settingsPath, request{method: "PATCH", as: as, body: body}), 200)
}

func (w *hubWorld) get(t *testing.T, as cred, path, url string) map[string]any {
	t.Helper()
	return into[map[string]any](t, w.call(t, path, request{method: "GET", url: url, as: as}), 200)
}

func TestFR_HUB_06_H5_07_AViewerReadsOnlyTimezoneAndQuietHours(t *testing.T) {
	w := newHubWorld(t)
	admin, viewer := w.people(t)
	keys := func(m map[string]any) (out []string) {
		for k := range m {
			out = append(out, k)
		}
		slices.Sort(out)
		return out
	}
	want := []string{"digest_time", "quiet_enabled", "quiet_end", "quiet_start", "timezone"}
	if got := keys(w.get(t, viewer, settingsPath, "")); !slices.Equal(got, want) {
		t.Fatal("a viewer reads ", got)
	}
	full := w.get(t, admin, settingsPath, "")
	for name := range contract.Components.Schemas["HubSettings"].Value.Properties {
		if _, ok := full[name]; !ok {
			t.Error("an admin does not get ", name)
		}
	}
	for _, scope := range []string{"read", "write"} {
		if got := w.get(t, w.tokenFor(t, admin, scope), settingsPath, ""); len(got) != len(full) {
			t.Error(scope, " token of an admin reads ", keys(got))
		}
	}
	if got := w.get(t, w.tokenFor(t, viewer, "read"), settingsPath, ""); !slices.Equal(keys(got), want) {
		t.Error("a viewer token reads ", keys(got))
	}
}

func TestFR_HUB_06_1_H5_07_EveryFieldIsCheckedAtItsBounds(t *testing.T) {
	w := newHubWorld(t)
	admin, _ := w.people(t)
	good := map[string][]string{
		"public_url": {`"http://hub.example.net"`, `"http://192.168.1.4:8080"`}, "timezone": {`"UTC"`, `"Asia/Jakarta"`},
		"on_call_label": {`null`, `""`, `"` + strings.Repeat("é", 100) + `"`}, "allow_private_targets": {`true`, `false`},
		"agent_interval_seconds": {`10`, `60`}, "enrollment_token_ttl_seconds": {`900`, `3600`, `86400`},
		"startup_grace_intervals": {`0`, `20`}, "restore_grace_seconds": {`0`, `86400`}, "max_hosts": {`1`, `10000`},
		"session_idle_hours": {`1`, `8760`}, "session_absolute_hours": {`1`, `8760`}, "invite_ttl_hours": {`1`, `8760`},
		"group_wait_seconds": {`0`, `600`}, "group_interval_seconds": {`0`, `86400`}, "quiet_enabled": {`true`},
		"quiet_start": {`"00:00"`, `"23:59"`}, "quiet_end": {`"19:05"`}, "digest_time": {`"08:00"`},
		"retention_samples_hours": {`6`, `336`}, "retention_disk_points_hours": {`6`, `336`},
		"retention_rollup_1m_days": {`1`, `90`}, "retention_rollup_1h_days": {`7`, `730`},
		"retention_check_results_days": {`1`, `30`}, "retention_check_rollups_days": {`30`, `730`},
		"retention_events_days": {`1`, `90`}, "retention_audit_days": {`0`, `90`, `2147483647`}, "retention_incident_days": {`0`, `30`, `2147483647`},
		"heartbeat_url": {`"https://hc.example.test/TESTTEST"`, `null`},
	}
	bad := map[string][]string{
		"public_url":             {`"ftp://x"`, `"https://x/path"`, `"https://u:p@x"`, `""`},
		"timezone":               {`"Mars/Base"`, `"Local"`, `""`, `"localtime"`, `"posixrules"`, `"Factory"`, `"right/UTC"`, `"posix/Asia/Jakarta"`},
		"on_call_label":          {`"` + strings.Repeat("é", 101) + `"`},
		"heartbeat_url":          {`"ftp://x"`, `"hc.example.test"`, `"https://user:pw@x"`},
		"agent_interval_seconds": {`9`, `61`}, "enrollment_token_ttl_seconds": {`899`, `7200`},
		"startup_grace_intervals": {`-1`, `21`}, "restore_grace_seconds": {`-1`, `86401`}, "max_hosts": {`0`, `10001`},
		"session_idle_hours": {`0`, `8761`}, "session_absolute_hours": {`0`, `8761`}, "invite_ttl_hours": {`0`, `8761`},
		"group_wait_seconds": {`-1`, `601`}, "group_interval_seconds": {`-1`, `86401`},
		"quiet_start": {`"24:00"`, `"7:00"`}, "quiet_end": {`"07:60"`}, "digest_time": {`"08:00:00"`},
		"retention_samples_hours": {`5`, `337`}, "retention_disk_points_hours": {`5`, `337`},
		"retention_rollup_1m_days": {`0`, `91`}, "retention_rollup_1h_days": {`6`, `731`},
		"retention_check_results_days": {`0`, `31`}, "retention_check_rollups_days": {`29`, `731`},
		"retention_events_days": {`0`, `91`}, "retention_audit_days": {`-1`, `1`, `89`, `2147483648`}, "retention_incident_days": {`-1`, `29`, `2147483648`},
	}
	for name := range contract.Components.Schemas["HubSettingsPatch"].Value.Properties {
		if len(good[name]) == 0 {
			t.Error("no case for ", name)
		}
	}
	for name, values := range good {
		for _, value := range values {
			w.patch(t, admin, fmt.Sprintf(`{%q:%s}`, name, value))
			w.setPublicURL(t, hubURL)
		}
	}
	state := func() string {
		return w.strings(t, "SELECT quote(heartbeat_url_enc) || max_hosts || timezone || coalesce(public_url, '') || updated_at FROM hub_settings")[0]
	}
	before, audits := state(), len(w.strings(t, "SELECT id FROM audit_events"))
	refused := func(body string, status int, problem string) {
		t.Helper()
		rec := w.call(t, settingsPath, request{method: "PATCH", as: admin, body: body})
		if rec.Code != status || code(rec) != problem {
			t.Errorf("%s: %d %s, want %d %s", body, rec.Code, rec.Body, status, problem)
		}
	}
	for name, values := range bad {
		for _, value := range values {
			problem := "validation_failed"
			switch {
			case name == "timezone":
				problem = "invalid_timezone"
			case strings.Contains(value, "user:pw"):
				problem = "target_has_credentials"
			}
			refused(fmt.Sprintf(`{%q:%s}`, name, value), 422, problem)
		}
	}
	for _, body := range []string{`{"nope":1}`, `{"restored_at":1}`, `{"max_hosts":"5"}`, `{"max_hosts":1.5}`, `{"max_hosts":null}`,
		`{"quiet_enabled":1}`, `{"timezone":null}`, `{"max_hosts":1,"max_hosts":2}`, `[]`, `null`, `{`} {
		refused(body, 400, "bad_request")
	}
	refused(`{"max_hosts":5,"agent_interval_seconds":5}`, 422, "validation_failed")
	if state() != before || len(w.strings(t, "SELECT id FROM audit_events")) != audits {
		t.Fatal("a refused patch wrote something")
	}
}

func TestFR_HUB_06_3_FR_AUTH_09_H5_07_EveryChangeIsAuditedWithoutItsSecret(t *testing.T) {
	w := newHubWorld(t)
	admin, viewer := w.people(t)
	got := w.patch(t, admin, `{"public_url":"http://Hub.Example.net/","timezone":"Asia/Jakarta","max_hosts":7,"quiet_enabled":true,"on_call_label":"Dimas P."}`)
	want := []string{"public_url_not_https", "public_url_changed_agents_keep_old_url", "timezone_changed_schedules_shift", "public_url_differs_from_this_page"}
	if !slices.Equal(got.Warnings, want) || got.Settings["public_url"] != "http://hub.example.net" || got.Settings["max_hosts"] != 7.0 {
		t.Fatal(got)
	}
	audit := w.strings(t, `SELECT actor_label || ' ' || ip || ' ' || action || ' ' || outcome || ' ' || target_type || ' ' || meta_json FROM audit_events WHERE action = 'hub.settings_update'`)
	wantAudit := `ada@example.test 203.0.113.9 hub.settings_update ok hub_settings {"fields":["max_hosts","on_call_label","public_url","quiet_enabled","timezone"]}`
	if !slices.Equal(audit, []string{wantAudit}) {
		t.Fatal(audit)
	}
	w.setPublicURL(t, hubURL)
	if got := w.patch(t, admin, `{}`); len(got.Warnings) != 0 {
		t.Fatal(got.Warnings)
	}
	if got := w.patch(t, admin, `{"public_url":"http://other.example.test","timezone":"Asia/Jakarta"}`); !slices.Equal(got.Warnings,
		[]string{"public_url_not_https", "public_url_changed_agents_keep_old_url", "public_url_differs_from_this_page"}) {
		t.Fatal(got.Warnings)
	}
	w.setPublicURL(t, hubURL)
	for _, c := range []struct {
		as      cred
		problem string
	}{{viewer, "forbidden"}, {w.tokenFor(t, admin, "write"), "session_required"}, {w.tokenFor(t, admin, "read"), "session_required"}} {
		rec := w.call(t, settingsPath, request{method: "PATCH", as: c.as, body: `{"max_hosts":1}`,
			header: map[string]string{"Origin": hubURL}})
		if rec.Code != 403 || code(rec) != c.problem {
			t.Error(c.as.name, rec.Code, rec.Body)
		}
	}
	if got := w.strings(t, "SELECT max_hosts || '' FROM hub_settings"); got[0] != "7" {
		t.Fatal(got)
	}
}

func TestFR_HUB_06_H5_07_TheHeartbeatURLIsSealedAndNeverReturned(t *testing.T) {
	w := newHubWorld(t)
	admin, _ := w.people(t)
	const url = "https://hc.example.test/TESTTESTTEST"
	w.exec(t, "UPDATE hub_settings SET heartbeat_needs_reentry = 1")
	w.exec(t, "UPDATE secret_meta SET key_state = 'missing'")
	got := w.patch(t, admin, `{"heartbeat_url":"`+url+`"}`)
	if got.Settings["heartbeat_url_set"] != true || got.Settings["heartbeat_needs_reentry"] != false {
		t.Fatal(got.Settings)
	}
	body, _ := json.Marshal(got)
	everywhere := string(body) + w.logs.String() + strings.Join(w.strings(t, "SELECT meta_json FROM audit_events"), "")
	for _, secret := range []string{"TESTTESTTEST", "hc.example.test"} {
		if strings.Contains(everywhere, secret) {
			t.Error("the heartbeat URL shows: ", secret)
		}
	}
	var blob []byte
	if err := w.db.Hostwatch.Reader.Do(context.Background(), func(tx *sqlitex.Tx) error {
		return tx.QueryRow("SELECT heartbeat_url_enc FROM hub_settings").Scan(&blob)
	}); err != nil {
		t.Fatal(err)
	}
	plain, err := w.key.Open(secrets.HeartbeatURL(), blob)
	if err != nil || string(plain) != url || strings.Contains(string(blob), "hc.example") {
		t.Fatal(string(plain), err)
	}
	state := "SELECT heartbeat_key_id || ' ' || heartbeat_needs_reentry || ' ' || (SELECT key_state FROM secret_meta) FROM hub_settings"
	if got := w.strings(t, state); got[0] != w.key.ID()+" 0 ok" {
		t.Fatal(got)
	}
	w.patch(t, admin, `{"heartbeat_url":null}`)
	cleared := "SELECT quote(heartbeat_url_enc) || quote(heartbeat_key_id) || heartbeat_needs_reentry FROM hub_settings"
	if got := w.strings(t, cleared); got[0] != "NULLNULL0" {
		t.Fatal(got)
	}
}

type status struct {
	Now       time.Time `json:"now"`
	Uptime    int       `json:"uptime_seconds"`
	PublicURL string    `json:"public_url"`
	HTTPS     bool      `json:"https"`
	Secrets   struct {
		State   string           `json:"state"`
		KeyID   *string          `json:"key_id"`
		Reentry []map[string]any `json:"needs_reentry"`
	} `json:"secrets"`
	Heartbeat  map[string]any     `json:"heartbeat"`
	Backup     map[string]any     `json:"backup"`
	Storage    map[string]float64 `json:"storage"`
	Counts     map[string]float64 `json:"counts"`
	Onboarding map[string]bool    `json:"onboarding"`
	Warnings   []string           `json:"warnings"`
	Restored   *string            `json:"restored_at"`
	Restore    *string            `json:"restore_grace_until"`
	Startup    *string            `json:"startup_grace_until"`
}

func (w *hubWorld) status(t *testing.T, as cred) status {
	t.Helper()
	return into[status](t, w.call(t, "/api/v1/hub/status", request{method: "GET", as: as}), 200)
}

const addChannel = `INSERT INTO notification_channels (id, name, type, needs_reentry, config_enc) VALUES (?, ?, 'ntfy', ?, x'01')`

func TestFR_HUB_03_1_FR_HUB_04_H5_08_StatusBannersAreForAdmins(t *testing.T) {
	w := newHubWorld(t)
	admin, _ := w.people(t)
	w.exec(t, "UPDATE hub_settings SET created_at = ?, public_url = 'http://localhost'", w.clock.Now().Unix())
	got := w.status(t, admin)
	if got.Storage["metrics_db_bytes"] != w.size(t, w.db.Metrics) || got.Storage["config_db_bytes"] != w.size(t, w.db.Hostwatch) {
		t.Fatal(got.Storage)
	}
	if len(got.Warnings) != 0 || got.Secrets.State != "ok" || got.HTTPS || got.Backup["stale"] != false || got.Backup["last_status"] != nil ||
		got.Storage["config_db_bytes"] <= 0 || got.Storage["metrics_db_bytes"] <= 0 || got.Restored != nil || got.Restore != nil || got.Startup != nil {
		t.Fatalf("%+v", got)
	}

	channel := ids.New(ids.Channel, w.clock.Now())
	w.exec(t, addChannel, channel, "phone", 1)
	w.exec(t, "UPDATE secret_meta SET key_state = 'missing', master_key_id = '0011223344556677'")
	w.exec(t, "UPDATE hub_settings SET public_url = 'http://hub.example.test', heartbeat_needs_reentry = 1, max_hosts = 1")
	w.exec(t, "UPDATE backup_settings SET s3_needs_reentry = 1")
	w.exec(t, "INSERT INTO alert_rule_channels (rule_id, channel_id) SELECT id, ? FROM alert_rules WHERE urgency = 'wake' LIMIT 1", channel)
	w.addHost(t, "a")
	w.clock.Advance(37 * time.Hour)
	viewer := w.sessionFor(t, "eve@example.test", "viewer")
	admin = w.sessionFor(t, "ada@example.test", "admin")

	got = w.status(t, admin)
	want := []string{"public_url_not_https", "secrets_need_reentry", "wake_channels_failing", "backup_stale", "max_hosts_reached"}
	if !slices.Equal(got.Warnings, want) || got.Secrets.State != "missing" || got.Secrets.KeyID == nil || got.Backup["stale"] != true {
		t.Fatalf("%+v", got)
	}
	var kinds []string
	for _, entry := range got.Secrets.Reentry {
		kinds = append(kinds, fmt.Sprint(entry["kind"], " ", entry["id"], " ", entry["label"]))
	}
	if !slices.Equal(kinds, []string{"channel " + channel + " phone", "backup_s3 <nil> S3 backup target", "heartbeat <nil> Heartbeat URL"}) {
		t.Fatal(kinds)
	}
	if !got.Now.Equal(w.clock.Now().Truncate(time.Second)) || got.Uptime != 37*3600 {
		t.Fatal("the browser compares its clock with now: ", got.Now, got.Uptime)
	}

	seen := w.status(t, viewer)
	if len(seen.Warnings) != 0 || len(seen.Secrets.Reentry) != 0 || seen.Secrets.KeyID != nil || seen.Secrets.State != "missing" {
		t.Fatalf("a viewer sees what is for admins: %+v", seen)
	}
}

func TestFR_HUB_03_1_2_AC_SEC_18_H5_08_OnlyPlainHTTPOnAPublicAddressRaisesTheBanner(t *testing.T) {
	w := newHubWorld(t)
	admin, _ := w.people(t)
	for url, banner := range map[string]bool{
		"http://hub.example.net": true, "http://203.0.113.7": true, "https://hub.example.net": false,
		"http://127.0.0.1:8080": false, "http://localhost": false, "http://192.168.1.4": false, "http://100.64.0.9": false,
	} {
		w.setPublicURL(t, url)
		got := w.status(t, w.tokenFor(t, admin, "read"))
		if slices.Contains(got.Warnings, "public_url_not_https") != banner || got.PublicURL != url || got.HTTPS != strings.HasPrefix(url, "https://") {
			t.Error(url, got.Warnings)
		}
	}
}

func TestH5_08_GracePeriodsBackupAndARuleWithAWorkingChannel(t *testing.T) {
	w := newHubWorld(t)
	admin, _ := w.people(t)
	now := w.clock.Now().Unix()
	w.exec(t, "UPDATE hub_settings SET restored_at = ?", now-60)
	w.metrics(t, "INSERT INTO metrics_meta (key, value) VALUES ('startup.grace_until', ?)", fmt.Sprint(now+60))
	w.exec(t, "UPDATE hub_settings SET created_at = 0, public_url = 'http://localhost'")
	w.exec(t, "UPDATE backup_settings SET last_success_at = ?", now-3600)
	w.exec(t, `INSERT INTO backup_runs (id, trigger, status, started_at, finished_at, size_bytes, sha256, app_version, schema_version)
		VALUES (?, 'manual', 'ok', ?, ?, 1, ?, 'dev', 1)`, ids.New(ids.Backup, w.clock.Now()), now-3600, now-3599, strings.Repeat("a", 64))
	broken, working := ids.New(ids.Channel, w.clock.Now()), ids.New(ids.Channel, w.clock.Now())
	w.exec(t, addChannel, broken, "broken", 0)
	w.exec(t, addChannel, working, "working", 0)
	w.exec(t, `INSERT INTO hosts (id, name, agent_secret_hash) VALUES (?, 'db-1', ?)`, ids.New(ids.Host, w.clock.Now()), strings.Repeat("b", 64))
	w.exec(t, "UPDATE notification_channels SET last_error = 'timeout' WHERE id = ?", broken)
	w.exec(t, "INSERT INTO alert_rule_channels (rule_id, channel_id) SELECT r.id, c.id FROM alert_rules r, notification_channels c WHERE r.urgency = 'wake'")
	got := w.status(t, admin)
	if len(got.Warnings) != 0 || got.Restored == nil || got.Restore == nil || got.Startup == nil || got.Backup["last_status"] != "ok" || got.Backup["stale"] != false {
		t.Fatalf("%+v", got)
	}
	failing := func(want bool, state string, args ...any) {
		t.Helper()
		w.exec(t, "UPDATE notification_channels SET enabled = 1, last_error = iif(id = ?, 'timeout', NULL)", broken)
		w.exec(t, state, args...)
		if got := w.status(t, admin); slices.Contains(got.Warnings, "wake_channels_failing") != want {
			t.Error(state, got.Warnings)
		}
	}
	failing(false, "SELECT 1")
	failing(true, "UPDATE notification_channels SET enabled = 0 WHERE id = ?", working)
	failing(true, "UPDATE notification_channels SET enabled = 0")
	failing(false, "UPDATE notification_channels SET enabled = 0 WHERE id = ?", broken)
	w.exec(t, "UPDATE notification_channels SET enabled = 0")
	w.exec(t, "UPDATE alert_rules SET enabled = 0 WHERE urgency = 'wake'")
	if got := w.status(t, admin); slices.Contains(got.Warnings, "wake_channels_failing") {
		t.Error("a disabled rule raises the banner")
	}
	w.exec(t, "UPDATE backup_settings SET enabled = 0, last_success_at = 0")
	if got := w.status(t, admin); got.Backup["stale"] != false {
		t.Fatal("a disabled backup is not judged: ", got.Backup)
	}
	w.clock.Advance(time.Hour)
	if got := w.status(t, admin); got.Restore != nil || got.Startup != nil {
		t.Fatal("the grace periods are over: ", got.Restore, got.Startup)
	}
}

func TestFR_SETUP_06_1_2_4_OnboardingIsComputedFromData(t *testing.T) {
	w := newHubWorld(t)
	admin, viewer := w.people(t)
	want := map[string]bool{"host_added": false, "channel_tested": false, "heartbeat_configured": false, "s3_configured": false, "backup_succeeded": false}
	check := func() {
		t.Helper()
		for _, c := range []cred{admin, viewer} {
			if got := w.status(t, c).Onboarding; fmt.Sprint(got) != fmt.Sprint(want) {
				t.Fatal(c.name, got, "want", want)
			}
		}
	}
	check()
	w.addHost(t, "a")
	want["host_added"] = true
	check()
	channel := ids.New(ids.Channel, w.clock.Now())
	w.exec(t, addChannel, channel, "phone", 0)
	check()
	w.exec(t, "UPDATE notification_channels SET last_test_at = 1, last_test_ok = 1")
	want["channel_tested"] = true
	check()
	w.patch(t, admin, `{"heartbeat_url":"https://hc.example.test/TESTTEST"}`)
	want["heartbeat_configured"] = true
	check()
	run := func(started int64, s3 string) {
		w.exec(t, `INSERT INTO backup_runs (id, trigger, status, s3_status, started_at, finished_at, size_bytes, sha256, app_version, schema_version)
			VALUES (?, 'manual', 'ok', ?, ?, ?, 1, ?, 'dev', 1)`, ids.New(ids.Backup, w.clock.Now()), s3, started, started, strings.Repeat("a", 64))
	}
	w.exec(t, "UPDATE backup_settings SET s3_enabled = 1, s3_endpoint = 'https://s3.example.test', s3_bucket = 'b'")
	w.exec(t, `INSERT INTO audit_events (id, ts, actor_label, action, target_type, meta_json)
		VALUES (?, ?, 'a', 'backup.settings_update', 'backup_settings', '{"fields":["s3_enabled"]}')`, ids.New(ids.Audit, w.clock.Now()), w.clock.Now().Unix())
	run(100, "failed")
	want["backup_succeeded"] = true
	check()
	w.exec(t, `INSERT INTO audit_events (id, ts, actor_label, action, outcome, target_type, target_id) VALUES (?, 200, 'a', 'backup.test_target', 'ok', 'backup_target', 's3')`, ids.New(ids.Audit, w.clock.Now()))
	want["s3_configured"] = true
	check()
	w.exec(t, `INSERT INTO audit_events (id, ts, actor_label, action, outcome) VALUES (?, 250, 'a', 'backup.test_target', 'error')`, ids.New(ids.Audit, w.clock.Now()))
	check()
	w.exec(t, "DELETE FROM audit_events WHERE action = 'backup.test_target' AND outcome = 'ok'")
	w.exec(t, `INSERT INTO audit_events (id, ts, actor_label, action, outcome, target_type, target_id, meta_json) VALUES (?, 260, 'a', 'backup.test_target', 'ok', 'backup_target', 's3', '{"draft":true}')`, ids.New(ids.Audit, w.clock.Now()))
	want["s3_configured"] = false
	check()
	run(300, "failed")
	check()
	run(400, "ok")
	want["s3_configured"] = true
	check()
	w.exec(t, "UPDATE backup_settings SET s3_enabled = 0")
	want["s3_configured"] = false
	check()
}

type page struct {
	Items []map[string]any `json:"items"`
	Next  *string          `json:"next_cursor"`
}

func (w *hubWorld) pages(t *testing.T, as cred, path, params string) (all []map[string]any) {
	t.Helper()
	cursor := ""
	for range 100 {
		got := into[page](t, w.call(t, path, request{method: "GET", url: path + "?" + params + cursor, as: as}), 200)
		all = append(all, got.Items...)
		if got.Next == nil {
			return all
		}
		cursor = "&cursor=" + *got.Next
	}
	t.Fatal("the cursor does not advance")
	return nil
}

func TestFR_HUB_07_4_EventsAreReadNewestFirstAndFiltered(t *testing.T) {
	w := newHubWorld(t)
	_, viewer := w.people(t)
	const path = "/api/v1/events"
	if got := w.call(t, path, request{method: "GET", as: viewer}).Body.String(); got != `{"items":[],"next_cursor":null}` {
		t.Fatal(got)
	}
	a, b := w.addHost(t, "a"), w.addHost(t, "b")
	group := ids.New(ids.Group, w.clock.Now())
	w.exec(t, "INSERT INTO groups (id, name) VALUES (?, 'Edge')", group)
	w.exec(t, "UPDATE hosts SET group_id = ? WHERE id = ?", group, b)
	base := w.clock.Now().Unix()
	for i := range 9 {
		host := []string{a, b, ""}[i%3]
		w.metrics(t, "INSERT INTO hub_events (ts, kind, host_id, text) VALUES (?, 'host_enrolled', NULLIF(?, ''), ?)", base+int64(i/2), host, fmt.Sprint(i))
	}
	texts := func(items []map[string]any) (out string) {
		for _, item := range items {
			out += item["text"].(string)
		}
		return out
	}
	for params, want := range map[string]string{
		"": "876543210", "limit=1": "876543210", "limit=4": "876543210", "host_id=" + a: "630", "host_id=" + a + "&limit=2": "630",
		"group_id=" + group: "741", "since=" + time.Unix(base+3, 0).UTC().Format(time.RFC3339): "876",
		"since=" + time.Unix(base+3, 5e8).UTC().Format(time.RFC3339Nano): "8",
	} {
		if got := texts(w.pages(t, viewer, path, params)); got != want {
			t.Errorf("%s: %q, want %q", params, got, want)
		}
	}
	first := w.pages(t, viewer, path, "host_id="+a)[0]
	if host := first["host"].(map[string]any); host["id"] != a || host["name"] != "a" || first["level"] != "info" {
		t.Fatal(first)
	}
	if none := w.pages(t, viewer, path, "")[0]; none["host"] != nil {
		t.Fatal(none)
	}
	for _, params := range []string{"limit=0", "limit=201", "limit=x", "host_id=x", "host_id=", "group_id=" + a, "since=yesterday", "cursor=!!", "cursor=YWJj"} {
		rec := w.call(t, path, request{method: "GET", url: path + "?" + params, as: viewer})
		if rec.Code != 400 || code(rec) != "bad_request" {
			t.Error(params, rec.Code, rec.Body)
		}
	}
}

func TestFR_AUTH_09_3_AuditEventsAreReadByAdminsOnly(t *testing.T) {
	w := newHubWorld(t)
	admin, viewer := w.people(t)
	const path = "/api/v1/audit-events"
	w.exec(t, "DELETE FROM audit_events")
	actor := w.strings(t, "SELECT id FROM users WHERE role = 'admin'")[0]
	base := w.clock.Now().Unix()
	add := func(i int, actor, action, target, outcome string) {
		w.exec(t, `INSERT INTO audit_events (id, ts, actor_user_id, actor_label, action, target_type, target_id, outcome, meta_json)
			VALUES (?, ?, NULLIF(?, ''), ?, ?, 'host', ?, ?, '{"n":1}')`, fmt.Sprintf("aud_%026d", i), base+int64(i/2), actor, fmt.Sprint(i), action, target, outcome)
	}
	add(0, actor, "user.login", "x", "ok")
	add(1, "", "user.logout", "y", "ok")
	add(2, "", "users.other", "x", "denied")
	add(3, actor, "host.delete", "x", "error")
	at := func(n int64) string { return time.Unix(base+n, 0).UTC().Format(time.RFC3339) }
	reader := w.tokenFor(t, admin, "read")
	w.exec(t, "DELETE FROM audit_events WHERE action = 'token.create' OR action = 'user.login' AND id NOT LIKE 'aud_000%'")
	for params, want := range map[string]string{
		"": "3210", "limit=1": "3210", "actor_user_id=" + actor: "30", "action=user.login": "0", "action=user.*": "10",
		"action=user": "", "action=%25.*": "", "target_type=host&target_id=x": "320", "target_type=user": "",
		"outcome=denied": "2", "outcome=error": "3", "from=" + at(1): "32", "to=" + at(1): "10", "from=" + at(0) + "&to=" + at(1) + "&limit=1": "10",
	} {
		got := ""
		for _, item := range w.pages(t, reader, path, params) {
			got += item["actor_label"].(string)
		}
		if got != want {
			t.Errorf("%s: %q, want %q", params, got, want)
		}
	}
	for _, c := range []cred{viewer, w.tokenFor(t, viewer, "read")} {
		if rec := w.call(t, path, request{method: "GET", as: c}); rec.Code != 403 || code(rec) != "forbidden" {
			t.Error(c.name, rec.Code, rec.Body)
		}
	}
	for _, params := range []string{"outcome=maybe", "actor_user_id=ada", "from=1", "to=", "limit=500"} {
		if rec := w.call(t, path, request{method: "GET", url: path + "?" + params, as: admin}); rec.Code != 400 {
			t.Error(params, rec.Code)
		}
	}
	for _, method := range []string{"POST", "PATCH", "DELETE"} {
		if rec := w.do(request{method: method, url: path, as: admin}); rec.Code != 405 {
			t.Error(method, rec.Code, rec.Body)
		}
	}
}

func TestFR_SETUP_06_3_DismissalIsKeptPerUserOnTheServer(t *testing.T) {
	w := newHubWorld(t)
	admin, viewer := w.people(t)
	const me = "/api/v1/me"
	into[map[string]any](t, w.call(t, me, request{method: "PATCH", as: admin, body: `{"onboarding_dismissed":true}`}), 200)
	dismissed := func(c cred) any {
		return w.get(t, c, me, "")["user"].(map[string]any)["onboarding_dismissed_at"]
	}
	if dismissed(w.sessionFor(t, "ada@example.test", "admin")) == nil || dismissed(viewer) != nil {
		t.Fatal(dismissed(admin), dismissed(viewer))
	}
}

func (w *hubWorld) size(t *testing.T, db sqlitex.File) (bytes float64) {
	t.Helper()
	if err := db.Reader.Do(context.Background(), func(tx *sqlitex.Tx) error {
		return tx.QueryRow("SELECT page_count * page_size FROM pragma_page_count(), pragma_page_size()").Scan(&bytes)
	}); err != nil {
		t.Fatal(err)
	}
	return bytes
}

func TestFR_HUB_06_3_H5_07_OnlyWhatChangedIsWrittenAndAudited(t *testing.T) {
	w := newHubWorld(t)
	admin, _ := w.people(t)
	w.exec(t, "UPDATE hub_settings SET updated_at = 1")
	state := func() (string, []string) {
		return w.strings(t, "SELECT updated_at || '' FROM hub_settings")[0],
			w.strings(t, "SELECT meta_json FROM audit_events WHERE action = 'hub.settings_update' ORDER BY rowid")
	}
	for body, warnings := range map[string][]string{
		`{}`: {},
		`{"quiet_enabled":false,"max_hosts":200,"timezone":"UTC","on_call_label":null,"public_url":"HTTP://hub.example.test/","quiet_start":"23:00"}`: {"public_url_not_https"},
	} {
		got := w.patch(t, admin, body)
		if updated, audits := state(); updated != "1" || len(audits) != 0 || !slices.Equal(got.Warnings, warnings) || got.Settings["max_hosts"] != 200.0 {
			t.Fatal(body, updated, audits, got)
		}
	}
	w.patch(t, admin, `{"max_hosts":200,"quiet_enabled":true,"on_call_label":""}`)
	updated, audits := state()
	if updated != fmt.Sprint(w.clock.Now().Unix()) || !slices.Equal(audits, []string{`{"fields":["on_call_label","quiet_enabled"]}`}) {
		t.Fatal(updated, audits)
	}
	w.patch(t, admin, `{"on_call_label":"","heartbeat_url":null}`)
	if _, audits := state(); len(audits) != 2 || audits[1] != `{"fields":["heartbeat_url"]}` {
		t.Fatal(audits)
	}
}

func TestFR_HUB_03_H5_07_AnAddressOtherThanThisPageIsWarnedAbout(t *testing.T) {
	w := newHubWorld(t)
	admin, _ := w.people(t)
	const differs = "public_url_differs_from_this_page"
	send := func(origin, publicURL string) []string {
		t.Helper()
		admin = w.sessionFor(t, "ada@example.test", "admin")
		w.setPublicURL(t, "http://old.example.test")
		rec := w.call(t, settingsPath, request{method: "PATCH", as: admin, peer: "127.0.0.1:4000",
			header: map[string]string{"Origin": origin}, body: `{"public_url":"` + publicURL + `"}`})
		return into[updatedReply](t, rec, 200).Warnings
	}
	for origin, publicURL := range map[string]string{"http://localhost:8080": "http://localhost:8080", "http://LOCALHOST:80": "http://localhost"} {
		if got := send(origin, publicURL); slices.Contains(got, differs) {
			t.Error(origin, publicURL, got)
		}
	}
	for origin, publicURL := range map[string]string{
		"http://old.example.test": "http://new.example.test", "http://localhost:8080": "http://localhost:8081",
		"http://localhost": "https://localhost",
	} {
		if got := send(origin, publicURL); !slices.Contains(got, differs) {
			t.Error(origin, publicURL, got)
		}
	}
}

func TestH5_08_UptimeIgnoresTheWallClock(t *testing.T) {
	w := newHubWorld(t)
	admin, _ := w.people(t)
	w.clock.Advance(900 * time.Millisecond)
	handler := HubHandlers(w.db, w.auth, w.key, nil, func() string { return "" }, func() bool { return false }, w.clock, slog.New(slog.DiscardHandler))["getHubStatus"]
	w.clock.Advance(9200 * time.Millisecond)
	principal, err := w.auth.Session(t.Context(), admin.cookie)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequestWithContext(context.WithValue(t.Context(), principalKey{}, principal), "GET", "/api/v1/hub/status", nil))
	if got := into[status](t, rec, 200); got.Uptime != 9 {
		t.Fatal("uptime is the difference of two times, which keeps the monotonic reading: ", got.Uptime)
	}
}

func TestFR_HUB_06_V3_ATooLargeBodyIsAnsweredAsTheContractSays(t *testing.T) {
	w := newHubWorld(t)
	admin, _ := w.people(t)
	body := `{"on_call_label":"` + strings.Repeat("a", maxBody) + `"}`
	if rec := w.call(t, settingsPath, request{method: "PATCH", as: admin, body: body}); rec.Code != 413 || code(rec) != "payload_too_large" {
		t.Fatal(rec.Code, rec.Body)
	}
}

func TestFR_BACKUP_11_StatusSaysHowOldTheRestoredBackupIs(t *testing.T) {
	w := newHubWorld(t)
	admin, _ := w.people(t)
	read := func() (any, bool) {
		value, ok := into[map[string]any](t, w.call(t, "/api/v1/hub/status", request{method: "GET", as: admin}), 200)["restored_backup_at"]
		return value, ok
	}
	if value, ok := read(); !ok || value != nil {
		t.Fatal("a hub that was never restored: ", value, ok)
	}
	w.exec(t, "UPDATE hub_settings SET restored_at = 1800000000, restored_backup_at = 1700000000")
	if value, _ := read(); value != "2023-11-14T22:13:20Z" {
		t.Fatal(value)
	}
}
