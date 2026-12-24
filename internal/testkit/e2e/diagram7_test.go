package e2e

import (
	"bufio"
	"context"
	"encoding/json/v2"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/agent/run"
	"github.com/18cygnus/hostwatch/internal/version"
)

type stream struct {
	lines text
}

func (b *browser) stream() *stream {
	b.w.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	b.w.root.Cleanup(cancel)
	res, err := (&http.Client{Jar: b.client.Jar}).Do(b.request("GET", "/api/v1/stream", "", nil).WithContext(ctx))
	if err != nil || res.StatusCode != 200 {
		b.w.t.Fatal(res, err)
	}
	s := &stream{}
	go func() {
		defer res.Body.Close()
		for lines := bufio.NewScanner(res.Body); lines.Scan(); {
			fmt.Fprintln(&s.lines, lines.Text())
		}
	}()
	return s
}

func (s *stream) events(name string) (out []map[string]any) {
	current := ""
	for line := range strings.Lines(s.lines.String()) {
		if event, ok := strings.CutPrefix(line, "event: "); ok {
			current = strings.TrimSpace(event)
		}
		if data, ok := strings.CutPrefix(line, "data: "); ok && current == name {
			var v map[string]any
			json.Unmarshal([]byte(data), &v)
			out = append(out, v)
		}
	}
	return out
}

func TestDiagram7_EnrollHost(t *testing.T) {
	w := newWorld(t)
	w.start()
	b := w.admin()
	group := b.want(201, "POST", "/api/v1/groups", `{"name":"web"}`).text("id")
	tag := b.want(201, "POST", "/api/v1/tags", `{"name":"prod"}`).text("id")
	live := b.stream()
	var created answer
	var secret, tokenID string

	w.step(t, "ADM GET groups and tags offers the choices", func(t *testing.T) {
		groups, tags := b.want(200, "GET", "/api/v1/groups", ""), b.want(200, "GET", "/api/v1/tags", "")
		if !strings.Contains(groups.raw, group) || !strings.Contains(tags.raw, tag) {
			t.Fatal(groups.raw, tags.raw)
		}
	})
	w.step(t, "a hub without public_url refuses the token with 422 invalid_config", func(t *testing.T) {
		w.terminate()
		w.alter(false, "UPDATE hub_settings SET public_url = NULL")
		w.start()
		got := b.want(422, "POST", "/api/v1/enrollment-tokens", `{"ttl_seconds":3600}`)
		if got.text("code") != "invalid_config" {
			t.Fatal(got.raw)
		}
		b.want(200, "PATCH", "/api/v1/hub/settings", `{"public_url":"`+w.url+`"}`)
		live = b.stream()
	})
	w.step(t, "ADM POST enrollment-tokens answers 201 with the secret and the install lines", func(t *testing.T) {
		created = b.want(201, "POST", "/api/v1/enrollment-tokens",
			`{"ttl_seconds":3600,"default_group_id":"`+group+`","default_tag_ids":["`+tag+`"],"auto_ping":false}`)
		secret, tokenID = created.text("secret"), created.text("token", "id")
		if !strings.HasPrefix(secret, "hwe_") || created.header.Get("RateLimit-Limit") != "10" || tokenID == "" {
			t.Fatal(created.raw, created.header)
		}
	})
	w.step(t, "an http public_url puts --allow-insecure-http and HW_ALLOW_INSECURE_HTTP in the lines", func(t *testing.T) {
		if !strings.Contains(created.text("install", "one_liner"), "--allow-insecure-http") ||
			!strings.Contains(created.text("install", "docker_compose"), "HW_ALLOW_INSECURE_HTTP") {
			t.Fatal(created.raw)
		}
	})
	w.step(t, "AG GET install.sh gets the script with public_url and the version, and no secret", func(t *testing.T) {
		got := w.browser().want(200, "GET", "/install.sh", "")
		if !strings.Contains(got.raw, "HUB_URL='"+w.url+"'") || !strings.Contains(got.raw, "VERSION='"+version.Version+"'") || strings.Contains(got.raw, "__HOSTWATCH_VERSION__'") ||
			strings.Contains(got.raw, secret) {
			t.Fatal(got.raw[:600])
		}
	})

	a := w.agent("app", secret)
	w.step(t, "AG POST agent/v1/enroll with the token answers 201 with host_id, name, group and agent_secret", func(t *testing.T) {
		if err := run.Enroll(context.Background(), a.options, false); err != nil {
			t.Fatal(err)
		}
		e := a.wire.seen()[0]
		if e.path != "/agent/v1/enroll" || e.bearer != secret || e.status != 201 || e.enroll.ProtocolVersion != 1 || e.enroll.AgentVersion == "" ||
			e.enroll.Host.Hostname == "" {
			t.Fatalf("%+v", e)
		}
		for _, want := range []string{`"host_id":"hst_`, `"name":"app"`, `"name":"web"`, `"agent_secret":"hwa_`, `"hints"`} {
			if !strings.Contains(e.raw, want) {
				t.Fatal(want, e.raw)
			}
		}
	})
	w.step(t, "AG writes credentials.json with mode 0600", func(t *testing.T) {
		info, err := os.Stat(a.creds)
		if err != nil || info.Mode() != fs.FileMode(0o600) || a.credentials().HubURL != w.url {
			t.Fatal(info, err)
		}
	})
	w.step(t, "MW has the presence row with no first report yet", func(t *testing.T) {
		got := b.want(200, "GET", "/api/v1/enrollment-tokens/"+tokenID, "")
		if got.text("hosts", "0", "name") != "app" || got.at("hosts", "0", "first_seen_at") != nil {
			t.Fatal(got.raw)
		}
	})
	w.step(t, "HTTP sends host.created with status pending on the stream", func(t *testing.T) {
		w.pass(2 * time.Second)
		w.eventually("host.created", func() bool { return len(live.events("host.created")) == 1 })
		got := live.events("host.created")[0]
		if got["host_id"] != a.credentials().HostID || got["name"] != "app" || got["status"] != "pending" {
			t.Fatal(got)
		}
	})
	w.step(t, "AG POST agent/v1/push with the agent secret answers 200 accepted, duplicate, too_old, paused and hints", func(t *testing.T) {
		a.start()
		a.reports(time.Minute)
		e := a.wire.pushes()[0]
		if e.bearer != a.credentials().AgentSecret || e.status != 200 || e.response.Accepted != len(e.request.Samples) || e.response.Accepted == 0 ||
			e.response.Duplicate != 0 || e.response.TooOld != 0 || e.response.Paused || e.response.Hints.IntervalSeconds != 15 {
			t.Fatalf("%+v", e)
		}
	})
	w.step(t, "the loop pushes again every interval", func(t *testing.T) {
		before := len(a.wire.pushes())
		w.pass(time.Minute)
		if n := len(a.wire.pushes()) - before; n < 3 || n > 5 {
			t.Fatalf("%d pushes in a minute", n)
		}
	})
	w.step(t, "HTTP sends host.updated with status ok and presence online", func(t *testing.T) {
		w.eventually("host.updated", func() bool {
			for _, e := range live.events("host.updated") {
				if e["status"] == "ok" && e["presence_state"] == "online" {
					return true
				}
			}
			return false
		})
	})
	w.step(t, "ADM GET enrollment-token shows use_count and the hosts", func(t *testing.T) {
		w.pass(time.Minute)
		got := b.want(200, "GET", "/api/v1/enrollment-tokens/"+tokenID, "")
		if got.text("use_count") != "1" || got.text("hosts", "0", "name") != "app" {
			t.Fatal(got.raw)
		}
	})
	w.step(t, "the series and the Overview show the host", func(t *testing.T) {
		id := a.credentials().HostID
		series := b.want(200, "GET", "/api/v1/hosts/"+id+"/series?metric=cpu_pct,mem_used_pct&range=1h", "")
		summary := b.want(200, "GET", "/api/v1/hosts/summary", "")
		hosts := b.want(200, "GET", "/api/v1/hosts", "")
		if len(series.list("buckets")) != 60 || !strings.Contains(series.raw, "cpu_pct") || summary.text("healthy") != "1" || !strings.Contains(hosts.raw, id) {
			t.Fatal(series.raw, summary.raw, hosts.raw)
		}
	})
	w.step(t, "ADM DELETE enrollment-token is 204 and a later enroll is 401 enrollment_token_revoked", func(t *testing.T) {
		b.want(204, "DELETE", "/api/v1/enrollment-tokens/"+tokenID, "")
		code, _, stderr := command("agent", "enroll", "--hub", w.url, "--token", secret, "--allow-insecure-http", "--creds-file", w.dir+"/late/credentials.json")
		if code != 1 || !strings.Contains(stderr, "Token was revoked") {
			t.Fatal(code, stderr)
		}
	})
	w.step(t, "DBW and MW wrote the host, its tags, the token use, the audit rows, presence and host_enrolled", func(t *testing.T) {
		id := a.credentials().HostID
		a.stop()
		w.terminate()
		got := w.database(false, `SELECT h.name, g.name, h.agent_secret_hash, h.created_via_token_id, (SELECT count(*) FROM host_tags WHERE host_id = h.id),
			e.use_count, e.last_used_at IS NOT NULL, e.revoked_at IS NOT NULL,
			(SELECT count(*) FROM audit_events WHERE action = 'host.enroll'), (SELECT count(*) FROM audit_events WHERE action = 'enrollment_token.create'),
			(SELECT count(*) FROM audit_events WHERE action = 'enrollment_token.revoke'), (SELECT count(*) FROM checks)
			FROM hosts h JOIN groups g ON g.id = h.group_id JOIN enrollment_tokens e ON e.id = h.created_via_token_id`)
		if want := "app|web|" + digest(a.wire.pushes()[0].bearer) + "|" + tokenID + "|1|1|1|1|1|1|1|0"; got != want {
			t.Fatal(got, want)
		}
		if got := w.database(true, "SELECT first_seen_at IS NOT NULL, last_seen_at >= first_seen_at FROM host_presence WHERE host_id = ?", id); got != "1|1" {
			t.Fatal(got)
		}
		if got := w.database(true, "SELECT count(*) FROM hub_events WHERE kind = 'host_enrolled'"); got != "1" {
			t.Fatal(got)
		}
	})
}

func TestDiagram7_RefusedEnrollments(t *testing.T) {
	w := newWorld(t)
	w.start()
	b := w.admin()
	enroll := func(token, body, address string) answer {
		return w.browser().call("POST", "/agent/v1/enroll", body, map[string]string{"Authorization": "Bearer " + token, "X-Forwarded-For": address})
	}
	request := func(extra string) string {
		return `{"protocol_version":1,"agent_version":"0.1.0","host":{"hostname":"app","cores":1,"ram_total_bytes":1}` + extra + `}`
	}
	token := b.token()
	refused := func(status int, code string, got answer) {
		w.t.Helper()
		if got.status != status || got.text("code") != code {
			w.t.Fatal(got.status, got.raw)
		}
	}

	w.step(t, "an unknown token is 401 invalid_credentials", func(t *testing.T) {
		refused(401, "invalid_credentials", enroll("hwe_TESTTESTTESTunknown", request(""), "203.0.113.1"))
	})
	w.step(t, "a group that does not exist is 422 group_not_found", func(t *testing.T) {
		refused(422, "group_not_found", enroll(token, request(`,"group":"nowhere"`), "203.0.113.2"))
	})
	w.step(t, "an unsupported protocol_version is 426 unsupported_protocol", func(t *testing.T) {
		refused(426, "unsupported_protocol", enroll(token, strings.Replace(request(""), `"protocol_version":1`, `"protocol_version":99`, 1), "203.0.113.3"))
	})
	w.step(t, "a full hub is 409 max_hosts_reached", func(t *testing.T) {
		b.want(200, "PATCH", "/api/v1/hub/settings", `{"max_hosts":1}`)
		if got := enroll(token, request(""), "203.0.113.4"); got.status != 201 {
			t.Fatal(got.raw)
		}
		refused(409, "max_hosts_reached", enroll(token, request(""), "203.0.113.4"))
	})
	w.step(t, "eleven enrolls from one address in a minute are rate limited", func(t *testing.T) {
		last := answer{}
		for range 11 {
			last = enroll("hwe_TESTTESTTESTunknown", request(""), "203.0.113.5")
		}
		refused(429, "rate_limited", last)
	})
	w.step(t, "a token past its time is 401 enrollment_token_expired", func(t *testing.T) {
		w.pass(time.Second)
		w.advance(2 * time.Hour)
		refused(401, "enrollment_token_expired", enroll(token, request(""), "203.0.113.6"))
	})
}
