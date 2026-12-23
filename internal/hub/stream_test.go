package hub

import (
	"bufio"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

const adminLogin = `{"email":"ada@example.test","password":"` + adminPassword + `"}`

type signedInAdmin struct{ cookie, csrf string }

func (a signedInAdmin) header(extra ...string) map[string]string {
	out := map[string]string{"Cookie": a.cookie, "X-CSRF-Token": a.csrf}
	for i := 0; i+1 < len(extra); i += 2 {
		out[extra[i]] = extra[i+1]
	}
	return out
}

func sessionOf(t *testing.T, got reply, status int) signedInAdmin {
	t.Helper()
	if got.status != status {
		t.Fatal(got.status, got.raw)
	}
	cookie, _, _ := strings.Cut(got.header.Get("Set-Cookie"), ";")
	return signedInAdmin{cookie, got.body["csrf_token"].(string)}
}

type sseLines struct {
	body  *http.Response
	lines chan string
}

func openStream(t *testing.T, r running, admin signedInAdmin, lastID string) sseLines {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), "GET", r.url+"/api/v1/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Cookie", admin.cookie)
	if lastID != "" {
		req.Header.Set("Last-Event-ID", lastID)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	if res.StatusCode != 200 {
		t.Fatal(res.Status)
	}
	s := sseLines{res, make(chan string, 256)}
	go func() {
		defer close(s.lines)
		for scan := bufio.NewScanner(res.Body); scan.Scan(); {
			s.lines <- scan.Text()
		}
	}()
	return s
}

func (s sseLines) until(t *testing.T, prefix string, within time.Duration) string {
	t.Helper()
	deadline := time.After(within)
	for {
		select {
		case line, ok := <-s.lines:
			if !ok {
				t.Fatal("the stream ended before ", prefix)
			}
			if rest, found := strings.CutPrefix(line, prefix); found {
				return rest
			}
		case <-deadline:
			t.Fatal("no ", prefix, " within ", within)
		}
	}
}

func setUp(t *testing.T, r running, logs *syncBuffer, publicURL string) signedInAdmin {
	t.Helper()
	codes := setupCodes(logs)
	return sessionOf(t, send(t, r, "POST", "/api/v1/setup/bootstrap", adminBody(codes[len(codes)-1], publicURL), nil), 201)
}

func TestFR_HUB_07_1_5_FR_HUB_06_2_TheRunningHubStreamsEnrollmentsAndSettings(t *testing.T) {
	o, logs := options(t)
	seedToken(t, o.Config.DataDir)
	r := serveHub(t, o)
	admin := setUp(t, r, logs, r.url)
	first, second := openStream(t, r, admin, ""), openStream(t, r, admin, "")
	for _, s := range []sseLines{first, second} {
		if got := s.until(t, "retry: ", time.Second); got != "1000" {
			t.Fatal(got)
		}
		s.until(t, "event: hello", time.Second)
	}

	enroll := func(name string) reply {
		return send(t, r, "POST", "/agent/v1/enroll", `{"protocol_version":1,"agent_version":"0.1.0","name":"`+name+
			`","host":{"hostname":"a","os_name":"Debian","arch":"amd64","cores":1,"ram_total_bytes":1,"disk_total_bytes":1}}`,
			map[string]string{"Authorization": "Bearer " + testToken})
	}
	start := time.Now()
	if got := enroll("edge-1"); got.status != 201 {
		t.Fatal(got.status, got.raw)
	}
	var last string
	for _, s := range []sseLines{first, second} {
		s.until(t, "event: host.created", 3*time.Second)
		var data map[string]any
		if err := json.Unmarshal([]byte(s.until(t, "data: ", time.Second)), &data); err != nil || data["name"] != "edge-1" || data["status"] != "pending" {
			t.Fatal(data, err)
		}
	}
	if took := time.Since(start); took > observeLimit {
		t.Fatal("the event took ", took)
	}
	last = openStream(t, r, admin, "").until(t, "id: ", time.Second)

	got := send(t, r, "PATCH", "/api/v1/hub/settings", `{"max_hosts":1}`, admin.header())
	if got.status != 200 {
		t.Fatal(got.status, got.raw)
	}
	if got := enroll("edge-2"); got.status != 409 || got.body["code"] != "max_hosts_reached" {
		t.Fatal(got.status, got.raw)
	}
	first.until(t, "event: hub.status_changed", 3*time.Second)
	if status := send(t, r, "GET", "/api/v1/hub/status", "", admin.header()); !strings.Contains(status.raw, "max_hosts_reached") {
		t.Fatal(status.raw)
	}
	r.shutdown(t)
	for range first.lines {
	}

	r = serveHub(t, o)
	admin = sessionOf(t, send(t, r, "POST", "/api/v1/auth/login", adminLogin, map[string]string{"Origin": "http://localhost" + r.url[strings.LastIndex(r.url, ":"):]}), 200)
	again := openStream(t, r, admin, last)
	again.until(t, "event: resync", time.Second)
	if got := again.until(t, "data: ", time.Second); got != `{"reason":"server_restart"}` {
		t.Fatal(got)
	}
	r.shutdown(t)
}

const observeLimit = 2500 * time.Millisecond

func TestFR_HUB_03_1_2_AC_API_19_SwitchingToHTTPSDropsTheBannerAndSecuresNewSessions(t *testing.T) {
	o, logs := options(t)
	r := serveHub(t, o)
	const plain = "http://hub.example.net"
	admin := setUp(t, r, logs, plain)
	banner := func(a signedInAdmin) bool {
		got := send(t, r, "GET", "/api/v1/hub/status", "", a.header())
		if got.status != 200 {
			t.Fatal(got.status, got.raw)
		}
		return strings.Contains(got.raw, `"public_url_not_https"`)
	}
	if !banner(admin) {
		t.Fatal("no banner for plain HTTP on a public address")
	}
	login0 := func(origin string) signedInAdmin {
		return sessionOf(t, send(t, r, "POST", "/api/v1/auth/login", adminLogin, map[string]string{"Origin": origin}), 200)
	}
	other := login0(plain)
	token := send(t, r, "POST", "/api/v1/me/tokens", `{"name":"ci","scope":"read"}`, admin.header("Origin", plain))
	bearer := map[string]string{"Authorization": "Bearer " + token.body["secret"].(string)}
	same := send(t, r, "PATCH", "/api/v1/hub/settings", `{"public_url":"http://hub2.example.net"}`, admin.header("Origin", plain))
	if same.status != 200 || strings.Contains(same.raw, "sessions_revoked_log_in_again") || !banner(other) {
		t.Fatal("a change within http signs people out: ", same.raw)
	}
	stream := openStream(t, r, other, "")
	stream.until(t, "event: hello", time.Second)
	got := send(t, r, "PATCH", "/api/v1/hub/settings", `{"public_url":"https://hub.example.net"}`, admin.header("Origin", "http://hub2.example.net"))
	if got.status != 200 || !strings.Contains(got.raw, `"sessions_revoked_log_in_again"`) || !strings.Contains(got.raw, `"public_url":"https://hub.example.net"`) ||
		got.header.Get("Strict-Transport-Security") != "" {
		t.Fatal(got.status, got.raw)
	}
	stream.until(t, "event: bye", 3*time.Second)
	for range stream.lines {
	}
	for name, old := range map[string]signedInAdmin{"the caller": admin, "the other session": other} {
		for _, cookie := range []string{old.cookie, "__Host-" + old.cookie} {
			if got := send(t, r, "GET", "/api/v1/me", "", map[string]string{"Cookie": cookie}); got.status != 401 {
				t.Fatal(name, " still signed in: ", got.raw)
			}
		}
	}
	if got := send(t, r, "GET", "/api/v1/me", "", bearer); got.status != 200 {
		t.Fatal("an API token is not a session: ", got.raw)
	}
	port := r.url[strings.LastIndex(r.url, ":"):]
	login := send(t, r, "POST", "/api/v1/auth/login", adminLogin, map[string]string{"Origin": "http://localhost" + port})
	secure := sessionOf(t, login, 200)
	if set := login.header.Get("Set-Cookie"); !strings.HasPrefix(set, "__Host-hw_session=") || !strings.Contains(set, "; Secure") {
		t.Fatal(set)
	}
	if login.header.Get("Strict-Transport-Security") == "" || banner(secure) {
		t.Fatal("HSTS and the banner did not follow public_url")
	}
	back := send(t, r, "PATCH", "/api/v1/hub/settings", `{"public_url":"`+plain+`"}`, secure.header("Origin", "https://hub.example.net"))
	if back.status != 200 || !strings.Contains(back.raw, `"sessions_revoked_log_in_again"`) {
		t.Fatal(back.status, back.raw)
	}
	if got := back.header.Get("Strict-Transport-Security"); got != "max-age=0" {
		t.Fatal("the browser would keep forcing https for a year: ", got)
	}
	trail := send(t, r, "GET", "/api/v1/audit-events?action=hub.settings_update", "", login0(plain).header())
	if strings.Count(trail.raw, `"sessions_revoked":`) != 2 || !strings.Contains(trail.raw, `"sessions_revoked":2`) {
		t.Fatal(trail.raw)
	}
	if got := send(t, r, "GET", "/api/v1/me", "", map[string]string{"Cookie": secure.cookie}); got.status != 401 {
		t.Fatal("the https session survived the way back: ", got.raw)
	}
	r.shutdown(t)
}

func TestFR_HUB_07_HostChangesMadeThroughTheAPIReachTheStream(t *testing.T) {
	o, logs := options(t)
	seedToken(t, o.Config.DataDir)
	r := serveHub(t, o)
	admin := setUp(t, r, logs, r.url)
	stream := openStream(t, r, admin, "")
	stream.until(t, "event: hello", time.Second)
	got := send(t, r, "POST", "/agent/v1/enroll", `{"protocol_version":1,"agent_version":"0.1.0","name":"edge","host":{"hostname":"a","cores":1,"ram_total_bytes":1}}`,
		map[string]string{"Authorization": "Bearer " + testToken})
	if got.status != 201 {
		t.Fatal(got.raw)
	}
	id := got.body["host_id"].(string)
	next := func(event string) map[string]any {
		t.Helper()
		stream.until(t, "event: "+event, 3*time.Second)
		var data map[string]any
		if err := json.Unmarshal([]byte(stream.until(t, "data: ", time.Second)), &data); err != nil || data["host_id"] != id {
			t.Fatal(data, err)
		}
		return data
	}
	call := func(method, path, body string, status int) {
		t.Helper()
		if got := send(t, r, method, path, body, admin.header()); got.status != status {
			t.Fatal(method, path, got.status, got.raw)
		}
	}
	next("host.created")
	call("PATCH", "/api/v1/hosts/"+id, `{"name":"edge-2"}`, 200)
	if data := next("host.updated"); data["edited"] != true {
		t.Fatal(data)
	}
	call("PATCH", "/api/v1/hosts/"+id, `{"paused":true}`, 200)
	if data := next("host.updated"); data["status"] != "paused" || data["edited"] != true {
		t.Fatal(data)
	}
	call("DELETE", "/api/v1/hosts/"+id, "", 204)
	next("host.deleted")
	r.shutdown(t)
}

func (s sseLines) silent(t *testing.T, prefix string, during time.Duration) {
	t.Helper()
	deadline := time.After(during)
	for {
		select {
		case line := <-s.lines:
			if strings.HasPrefix(line, prefix) {
				t.Fatal("got ", line)
			}
		case <-deadline:
			return
		}
	}
}

func TestFR_HUB_07_FR_HUB_06_O6_SavedSettingsAndProfilesAreAnnouncedOnTheStream(t *testing.T) {
	o, logs := options(t)
	r := serveHub(t, o)
	admin := setUp(t, r, logs, r.url)
	stream := openStream(t, r, admin, "")
	stream.until(t, "event: hello", time.Second)
	stream.silent(t, "event: hub.status_changed", observeLimit)
	call := func(path, body string, status int) {
		t.Helper()
		if got := send(t, r, "PATCH", path, body, admin.header()); got.status != status {
			t.Fatal(path, got.status, got.raw)
		}
	}
	for path, body := range map[string]string{"/api/v1/hub/settings": `{"timezone":"Asia/Tokyo"}`, "/api/v1/me": `{"display_name":"Ada L."}`} {
		call(path, body, 200)
		stream.until(t, "event: hub.status_changed", time.Second)
	}
	call("/api/v1/hub/settings", `{"timezone":"Nowhere/Town"}`, 422)
	call("/api/v1/me", `{"display_name":""}`, 422)
	stream.silent(t, "event: hub.status_changed", observeLimit)
	r.shutdown(t)
}
