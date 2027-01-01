package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

type leakRoute struct {
	id, method, path, role, scope string
	sessionOnly                   bool
	contract                      *openapi3.T
}

type leakHunt struct {
	hub     running
	db      *sqlitex.DB
	clock   *clock.Fake
	routes  []leakRoute
	admin   map[string]string
	readers map[string]map[string]string
	streams map[string]*syncBuffer
	ids     map[string][]string
	secrets map[string]string
	done    map[string]bool
	read    map[string]bool
	first   func(t *testing.T, route leakRoute, url, body string)
}

var pathParam = regexp.MustCompile(`\{(\w+)\}`)

func servedRoutes(t *testing.T) (out []leakRoute) {
	t.Helper()
	doc, err := openapi3.NewLoader().LoadFromFile("../../spec/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	pending, err := os.ReadFile("../api/pending.go")
	if err != nil {
		t.Fatal(err)
	}
	for path, item := range doc.Paths.Map() {
		for method, op := range item.Operations() {
			if !strings.Contains(string(pending), `"`+op.OperationID+`"`) {
				out = append(out, leakRoute{op.OperationID, method, path, op.Extensions["x-hw-min-role"].(string),
					op.Extensions["x-hw-token-scope"].(string), op.Extensions["x-hw-session-only"].(bool), doc})
			}
		}
	}
	slices.SortFunc(out, func(a, b leakRoute) int { return strings.Compare(a.path+a.method, b.path+b.method) })
	return out
}

func newLeakHunt(t *testing.T) *leakHunt {
	o, logs := options(t)
	o.Config.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}
	fake := clock.NewFake(testkit.Epoch)
	o.Clock, o.Timers = fake, fake
	h := &leakHunt{clock: fake, routes: servedRoutes(t), ids: map[string][]string{}, streams: map[string]*syncBuffer{}, done: map[string]bool{}, read: map[string]bool{},
		secrets: map[string]string{"admin email": "ada@example.test", "admin address": "198.51.100.7", "admin password": adminPassword}}
	h.hub = boot(t, o, func(ctx context.Context, db *sqlitex.DB, o Options) (http.Handler, error) {
		h.db = db
		return wireHTTP(ctx, db, o)
	})
	await(t, h.hub.url+"/healthz", http.StatusOK)
	h.admin = setUp(t, h.hub, logs, h.hub.url).header("X-Forwarded-For", h.secrets["admin address"])
	h.secrets["admin session"] = strings.SplitN(h.admin["Cookie"], "=", 2)[1]
	h.secrets["admin csrf token"] = h.admin["X-CSRF-Token"]
	execOn(t, h.db, `INSERT INTO users (id, email, display_name, role, password_hash, created_via, created_at, updated_at)
		SELECT 'usr_00000000000000000000000EVE', 'eve@example.test', 'Eve', 'viewer', password_hash, 'cli', created_at, updated_at FROM users`)
	viewer := sessionOf(t, send(t, h.hub, "POST", "/api/v1/auth/login", `{"email":"eve@example.test","password":"`+adminPassword+`"}`, nil), 200).header()
	h.readers = map[string]map[string]string{"viewer": viewer, "read token of the admin": {}, "read token of the viewer": {}}
	for name, owner := range map[string]map[string]string{"read token of the admin": h.admin, "read token of the viewer": viewer} {
		made := send(t, h.hub, "POST", "/api/v1/me/tokens", `{"name":"reader","scope":"read"}`, owner)
		h.readers[name]["Authorization"] = "Bearer " + made.body["secret"].(string)
	}
	for name, as := range h.readers {
		h.streams[name] = h.listen(t, as)
	}
	return h
}

func (h *leakHunt) listen(t *testing.T, as map[string]string) *syncBuffer {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), "GET", h.hub.url+"/api/v1/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range as {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil || res.StatusCode != 200 {
		t.Fatal(res, err)
	}
	heard := &syncBuffer{}
	go func() {
		defer res.Body.Close()
		io.Copy(heard, res.Body)
	}()
	return heard
}

func (h *leakHunt) scan(t *testing.T, where, text string) {
	t.Helper()
	for name, secret := range h.secrets {
		if strings.Contains(strings.ToLower(text), strings.ToLower(secret)) {
			t.Errorf("%s shows the %s: %s", where, name, text)
		}
	}
}

func (h *leakHunt) urls(t *testing.T, path string) []string {
	t.Helper()
	param := pathParam.FindStringSubmatch(path)
	if param == nil {
		return []string{path}
	}
	if h.ids[param[1]] == nil {
		t.Fatalf("this test has no %s: do the admin action that makes one before the readers look", param[1])
	}
	var out []string
	for _, id := range h.ids[param[1]] {
		out = append(out, strings.Replace(path, param[0], id, 1))
	}
	return out
}

func (h *leakHunt) send(t *testing.T, route leakRoute, url, body string, as map[string]string) reply {
	t.Helper()
	got := send(t, h.hub, route.method, url, body, as)
	testkit.MatchesContract(t, route.contract, route.method, route.path, url, got.status, got.header, []byte(got.raw))
	return got
}

func (h *leakHunt) look(t *testing.T, after string) {
	t.Helper()
	for _, route := range h.routes {
		if route.method != "GET" || route.id == "getStream" || route.role != "viewer" {
			continue
		}
		for _, url := range h.urls(t, route.path) {
			if route.id == "getHostSeries" {
				url += "?metric=cpu_pct&range=1h"
			}
			for name, as := range h.readers {
				if name != "viewer" && strings.HasPrefix(route.path, "/api/v1/me") {
					continue
				}
				got := h.send(t, route, url, "", as)
				if got.status != 200 && got.status != 404 {
					t.Fatal(name, url, got.status, got.raw)
				}
				h.read[route.id] = h.read[route.id] || got.status == 200
				h.scan(t, fmt.Sprintf("after %s, %s of the %s", after, url, name), got.raw+fmt.Sprint(got.header))
			}
		}
	}
}

func (h *leakHunt) act(t *testing.T, id, body string, targets ...string) reply {
	t.Helper()
	at := slices.IndexFunc(h.routes, func(r leakRoute) bool { return r.id == id })
	if at < 0 {
		t.Fatal(id, "is not served")
	}
	url := h.routes[at].path
	for _, target := range targets {
		url = strings.Replace(url, pathParam.FindString(url), target, 1)
	}
	h.clock.Advance(5 * time.Second)
	if h.first != nil {
		h.first(t, h.routes[at], url, body)
	}
	got := h.send(t, h.routes[at], url, body, h.admin)
	for wait := time.Now().Add(10 * time.Second); id == "runBackupNow" && got.status == 409 && time.Now().Before(wait); {
		time.Sleep(20 * time.Millisecond)
		h.clock.Advance(10 * time.Second)
		got = h.send(t, h.routes[at], url, body, h.admin)
	}
	if got.status >= 300 && !(id == "runCheckNow" && got.status == 409) {
		t.Fatal(id, body, got.status, got.raw)
	}
	h.done[id] = true
	h.look(t, id)
	return got
}

func (h *leakHunt) make(t *testing.T, id, param, body string) reply {
	t.Helper()
	h.clock.Advance(5 * time.Second)
	at := slices.IndexFunc(h.routes, func(r leakRoute) bool { return r.id == id })
	if h.first != nil {
		h.first(t, h.routes[at], h.routes[at].path, body)
	}
	got := h.send(t, h.routes[at], h.routes[at].path, body, h.admin)
	if got.status != 201 {
		t.Fatal(id, got.status, got.raw)
	}
	made := got.body
	for _, inner := range []string{"token", "channel", "enrollment_token", "invite"} {
		if v, ok := made[inner].(map[string]any); ok {
			made = v
		}
	}
	h.ids[param] = append(h.ids[param], made["id"].(string))
	h.done[id] = true
	return got
}

func (h *leakHunt) incident(t *testing.T, key, rule, kind, host, check string) string {
	t.Helper()
	id := "inc_" + strings.Repeat("0", 26-len(key)) + key
	subject, name := host, "host"
	if check != "" {
		subject, name = check, "check"
	}
	execOn(t, h.db, fmt.Sprintf(`INSERT INTO incidents (id, rule_id, rule_name, rule_kind, urgency, severity, dedup_key, subject_type, host_id, host_name,
			check_id, title, metric_key, runbook_snapshot, opened_at)
		SELECT '%s', id, name, kind, urgency, iif(urgency = 'wake', 'crit', 'warn'), id || '|%s:%s', '%s', '%s', 'web', nullif('%s', ''), 'x is down', '%s', '- look', %d
		FROM alert_rules WHERE id = '%s'`, id, name, subject, name, host, check, map[string]string{"metric_threshold": "cpu"}[kind], h.clock.Now().Unix(), rule))
	h.ids["incident_id"] = append(h.ids["incident_id"], id)
	return id
}

func (h *leakHunt) enroll(t *testing.T, name, token string) string {
	t.Helper()
	got := send(t, h.hub, "POST", "/agent/v1/enroll", `{"protocol_version":1,"agent_version":"0.1.0","name":"`+name+
		`","host":{"hostname":"`+name+`","arch":"amd64","cores":1,"ram_total_bytes":1}}`, map[string]string{"Authorization": "Bearer " + token})
	if got.status != 201 {
		t.Fatal(got.raw)
	}
	h.secrets["agent secret of "+name] = got.body["agent_secret"].(string)
	id := got.body["host_id"].(string)
	h.ids["host_id"] = append(h.ids["host_id"], id)
	return id
}

func last(ids []string) string { return ids[len(ids)-1] }

func TestFR_AUTH_08_FR_AUTH_09_FR_INC_05_NoAdminActionShowsAReaderTheAdminOrASecret(t *testing.T) {
	h := newLeakHunt(t)
	h.everyAdminAction(t)
	h.hub.shutdown(t)
	for name, heard := range h.streams {
		text := heard.String()
		h.scan(t, "the stream of the "+name, text)
		for _, change := range []string{"acknowledged", "resolved", "reopened", "updated"} {
			if !strings.Contains(text, `"change":"`+change+`"`) {
				t.Errorf("the %s heard no incident that was %s", name, change)
			}
		}
	}
	for _, route := range h.routes {
		reads := route.method == "GET"
		if reads && route.role == "viewer" && route.id != "getStream" && !h.read[route.id] {
			t.Errorf("no reader ever got an answer from %s", route.id)
		}
		if !reads && (route.role == "admin" || route.role == "viewer") && !h.done[route.id] {
			t.Errorf("no admin did %s: add it, so that readers look at what it leaves behind", route.id)
		}
	}
}

func (h *leakHunt) everyAdminAction(t *testing.T) {
	t.Helper()
	token := h.make(t, "createEnrollmentToken", "enrollment_token_id", `{"label":"db servers"}`)
	h.secrets["enrollment token"] = token.body["secret"].(string)
	web, app := h.enroll(t, "web", h.secrets["enrollment token"]), h.enroll(t, "app", h.secrets["enrollment token"])
	h.make(t, "createGroup", "group_id", `{"name":"prod"}`)
	h.make(t, "createTag", "tag_id", `{"name":"db"}`)
	h.make(t, "createCheck", "check_id", `{"name":"db","type":"tcp","target":"203.0.113.5:22","timeout_seconds":1,"host_id":"`+app+`"}`)
	check := last(h.ids["check_id"])
	h.secrets["ntfy topic"], h.secrets["ntfy access token"] = "SECRETTOPIC0123", "tk_SECRETACCESSTOKEN"
	h.make(t, "createChannel", "channel_id", `{"name":"phone","type":"ntfy","default_urgencies":["wake"],"config":{"base_url":"https://ntfy.invalid","topic":"SECRETTOPIC0123","access_token":"tk_SECRETACCESSTOKEN"}}`)
	phone := last(h.ids["channel_id"])
	h.secrets["webhook path"], h.secrets["webhook header"] = "SECRETHOOKPATH", "SECRETHEADERVALUE"
	h.make(t, "createChannel", "channel_id", `{"name":"hook","type":"webhook","config":{"url":"https://hook.invalid/SECRETHOOKPATH","header_name":"X-Key","header_value":"SECRETHEADERVALUE"}}`)
	hook := last(h.ids["channel_id"])
	for _, name := range []string{"busy", "full"} {
		h.make(t, "createAlertRule", "rule_id", `{"name":"`+name+`","kind":"metric_threshold","runbook":"- look","channel_ids":["`+phone+`"],
			"params":{"metric":"cpu","operator":"above","threshold":90,"clear_threshold":80,"recover_for_seconds":0}}`)
	}
	busy, full := h.ids["rule_id"][0], h.ids["rule_id"][1]
	const offline, failing = "rul_01JFSEED000000000000000001", "rul_01JFSEED000000000000000002"
	h.ids["rule_id"] = append(h.ids["rule_id"], offline, failing)
	made := h.make(t, "createMyToken", "token_id", `{"name":"ci","scope":"write"}`)
	h.secrets["write token"] = made.body["secret"].(string)
	down := h.incident(t, "1", offline, "host_offline", web, "")
	fails := h.incident(t, "2", failing, "check_failing", app, check)
	h.incident(t, "3", busy, "metric_threshold", app, "")
	h.incident(t, "4", full, "metric_threshold", app, "")
	h.make(t, "createMaintenanceWindow", "window_id", `{"name":"patching","kind":"weekly","weekdays":["sun"],"start_time":"03:00","duration_minutes":30,"affects":{"rules":"*","hosts":"*"}}`)
	h.look(t, "the setup")

	h.act(t, "muteIncident", `{"preset":"1h","reason":"looking"}`, fails)
	h.act(t, "muteAlertRule", `{"preset":"tomorrow_0800"}`, busy)
	h.make(t, "createSilence", "silence_id", `{"host_id":"`+app+`","duration_seconds":600}`)
	h.look(t, "createSilence")
	h.act(t, "endSilence", "", last(h.ids["silence_id"]))
	h.act(t, "unmuteAlertRule", "", busy)
	h.act(t, "updateMaintenanceWindow", `{"duration_minutes":60}`, last(h.ids["window_id"]))
	h.act(t, "deleteMaintenanceWindow", "", last(h.ids["window_id"]))
	h.act(t, "acknowledgeIncident", `{"note":"on it"}`, down)
	h.act(t, "setRunbookStep", `{"checked":true}`, down, "0")
	h.act(t, "resolveIncident", `{}`, down)
	h.act(t, "reopenIncident", `{}`, down)
	if err := h.db.Metrics.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
		_, err := tx.Exec("INSERT INTO host_disks_1m (host_id, mount, ts, used_bytes, total_bytes) VALUES (?, '/', 60, 95, 100)", web)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	full95 := h.incident(t, "5", full, "metric_threshold", web, "")
	execOn(t, h.db, "UPDATE incidents SET dedup_key = dedup_key || '|mount:/', metric_key = 'disk' WHERE id = '"+full95+"'")
	h.act(t, "setDiskAlerts", `{"mount":"/","alerts":false}`, web)
	h.act(t, "setDiskAlerts", `{"mount":"/","alerts":true}`, web)
	h.act(t, "updateHost", `{"group_id":"`+last(h.ids["group_id"])+`","tag_ids":["`+last(h.ids["tag_id"])+`"],"paused":true}`, web)
	h.act(t, "updateHost", `{"paused":false}`, web)
	h.act(t, "reopenIncident", `{}`, down)
	h.act(t, "deleteHost", "", web)
	h.act(t, "runCheckNow", "", check)
	h.act(t, "updateCheck", `{"paused":true}`, check)
	h.act(t, "updateCheck", `{"paused":false}`, check)
	h.act(t, "reopenIncident", `{}`, fails)
	h.act(t, "deleteCheck", "", check)
	h.act(t, "previewAlertRule", `{"kind":"metric_threshold","params":{"metric":"cpu","operator":"above","threshold":90,"clear_threshold":80,"recover_for_seconds":0}}`)
	h.act(t, "updateAlertRule", `{"enabled":false}`, busy)
	h.act(t, "deleteAlertRule", "", full)
	h.act(t, "updateChannel", `{"name":"mobile"}`, phone)
	h.act(t, "testChannel", "", hook)
	h.act(t, "deleteChannel", "", hook)
	h.act(t, "updateHubSettings", `{"retention_incident_days":90}`)
	h.secrets["s3 secret key"] = "SECRETS3KEYVALUE"
	h.act(t, "updateBackupSettings", `{"keep_count":3,"s3_enabled":true,"s3_endpoint":"https://s3.invalid","s3_bucket":"hw-backups","s3_path_style":true,
		"s3_access_key":"TESTKEYID","s3_secret_key":"SECRETS3KEYVALUE"}`)
	h.act(t, "testBackupTarget", `{"target":"s3"}`)
	backup, _ := h.act(t, "runBackupNow", "").body["id"].(string)
	for wait := time.Now().Add(10 * time.Second); !strings.Contains(send(t, h.hub, "GET", "/api/v1/backups/"+backup, "", h.admin).raw, `"status":"ok"`); {
		if time.Now().After(wait) {
			t.Fatal("the backup did not finish")
		}
		h.clock.Advance(time.Second)
	}
	h.act(t, "verifyBackup", "", backup)
	h.act(t, "downloadBackup", "", backup)
	h.secrets["heartbeat path"] = "SECRETHEARTBEATPATH"
	h.act(t, "updateHubSettings", `{"heartbeat_url":"https://hc.invalid/SECRETHEARTBEATPATH"}`)
	h.act(t, "testHeartbeat", "")
	h.act(t, "renameGroup", `{"name":"live"}`, last(h.ids["group_id"]))
	h.act(t, "deleteGroup", "", last(h.ids["group_id"]))
	h.act(t, "deleteTag", "", last(h.ids["tag_id"]))
	h.act(t, "revokeEnrollmentToken", "", last(h.ids["enrollment_token_id"]))
	h.secrets["invited email"] = "grace@example.test"
	invite := h.make(t, "createInvite", "invite_id", `{"role":"admin","email":"grace@example.test"}`)
	h.secrets["invite token"] = invite.body["secret"].(string)
	joined := send(t, h.hub, "POST", "/api/v1/invites/accept",
		`{"token":"`+h.secrets["invite token"]+`","display_name":"Grace","password":"`+adminPassword+`"}`, map[string]string{"Origin": h.hub.url})
	if joined.status != 201 {
		t.Fatal(joined.raw)
	}
	h.done["acceptInvite"], h.done["previewInvite"] = true, true
	grace := joined.body["user"].(map[string]any)["id"].(string)
	h.act(t, "updateUser", `{"role":"viewer"}`, grace)
	h.act(t, "revokeUserSessions", "", grace)
	h.make(t, "createInvite", "invite_id", `{"role":"viewer"}`)
	h.act(t, "revokeInvite", "", last(h.ids["invite_id"]))
	h.act(t, "revokeAnyApiToken", "", last(h.ids["token_id"]))
	h.act(t, "revokeMyToken", "", last(h.ids["token_id"]))
	h.act(t, "updateMe", `{"display_name":"Ada L."}`)
	h.act(t, "revokeMyOtherSessions", "")
	other := sessionOf(t, send(t, h.hub, "POST", "/api/v1/auth/login", adminLogin, nil), 200)
	h.secrets["other admin session"] = strings.SplitN(other.cookie, "=", 2)[1]
	var sessions struct {
		Items []struct {
			ID      string `json:"id"`
			Current bool   `json:"current"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(send(t, h.hub, "GET", "/api/v1/me/sessions", "", h.admin).raw), &sessions); err != nil {
		t.Fatal(err)
	}
	for _, s := range sessions.Items {
		if !s.Current {
			h.act(t, "revokeMySession", "", s.ID)
		}
	}
	h.secrets["new password"] = "another long passphrase"
	h.act(t, "changeMyPassword", `{"current_password":"`+adminPassword+`","new_password":"`+h.secrets["new password"]+`"}`)
	h.admin = sessionOf(t, send(t, h.hub, "POST", "/api/v1/auth/login", strings.Replace(adminLogin, adminPassword, h.secrets["new password"], 1), nil), 200).header()
	h.act(t, "logout", "")
}
