package hub

import (
	"testing"
	"time"
)

func TestFR_NOTIF_10_2_AC_API_21_TheRunningHubReadsTheTargetSettingPerRequest(t *testing.T) {
	o, logs := options(t)
	r := serveHub(t, o)
	admin := setUp(t, r, logs, r.url)
	stream := openStream(t, r, admin, "")
	stream.until(t, "event: hello", time.Second)
	body := `{"name":"lan","type":"ntfy","default_urgencies":["wake"],"config":{"base_url":"http://10.0.0.5"}}`
	create := func(status int) reply {
		t.Helper()
		got := send(t, r, "POST", "/api/v1/channels", body, admin.header())
		if got.status != status {
			t.Fatal(got.status, got.raw)
		}
		return got
	}
	if got := create(422); got.body["code"] != "target_blocked" {
		t.Fatal(got.raw)
	}
	if got := send(t, r, "PATCH", "/api/v1/hub/settings", `{"allow_private_targets":true}`, admin.header()); got.status != 200 {
		t.Fatal(got.status, got.raw)
	}
	stream.until(t, "event: hub.status_changed", time.Second)
	created := create(201)
	stream.until(t, "event: hub.status_changed", time.Second)
	r.shutdown(t)
	r = serveHub(t, o)
	admin = sessionOf(t, send(t, r, "POST", "/api/v1/auth/login", adminLogin, nil), 200)
	id, _ := created.body["id"].(string)
	got := send(t, r, "GET", "/api/v1/channels/"+id, "", admin.header())
	config, _ := got.body["config"].(map[string]any)
	if got.status != 200 || got.body["needs_reentry"] != false || config["base_url"] != "http://10.0.0.5" || got.body["rule_count"] != 3.0 {
		t.Fatal("after a restart: ", got.status, got.raw)
	}
	r.shutdown(t)
}
