package e2e

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestDiagram1_FirstSetup(t *testing.T) {
	w := newWorld(t)
	b := w.browser()
	var recovery, code string

	if err := os.MkdirAll(w.config, 0o700); err != nil {
		t.Fatal(err)
	}
	held, err := os.Open(w.config)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	w.spawn()
	w.step(t, "HTTP listens first and answers 503 until the routes are mounted", func(t *testing.T) {
		w.eventually("the hub waits for the key", func() bool { return strings.Contains(w.log.String(), "waiting for another process") })
		for _, path := range []string{"/healthz", "/", "/api/v1/setup/status", "/agent/v1/push"} {
			if got := b.call("GET", path, ""); got.status != 503 || got.text("code") != "unavailable" {
				t.Fatal(path, got.status, got.raw)
			}
		}
	})
	if err := syscall.Flock(int(held.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	w.ready()

	w.step(t, "DBW opens hostwatch.db and runs migration 0001 with its seeds", func(t *testing.T) {
		w.kill()
		defer w.start()
		got := w.database(false, `SELECT (SELECT count(*) FROM schema_migrations), (SELECT count(*) FROM groups WHERE is_system),
			(SELECT count(*) FROM alert_rules WHERE preset_key IS NOT NULL), (SELECT count(*) FROM hub_settings)`)
		if got != "1|2|9|1" {
			t.Fatal(got)
		}
	})
	w.step(t, "FS gets 32 random bytes in master.key with mode 0600 and keeps them", func(t *testing.T) {
		info, err := os.Stat(filepath.Join(w.config, "master.key"))
		if err != nil || info.Size() != 32 || info.Mode() != fs.FileMode(0o600) {
			t.Fatal(info, err)
		}
		if n := strings.Count(w.log.String(), "the master key changed"); n != 0 {
			t.Fatal("the second start made another key")
		}
	})
	w.step(t, "DBW records the key id of this key in secret_meta", func(t *testing.T) {
		exit, _, stderr := command("master-key", "show", "--config-dir", w.config)
		if exit != 0 {
			t.Fatal(stderr)
		}
		w.kill()
		defer w.start()
		id := w.database(false, "SELECT master_key_id FROM secret_meta")
		if len(id) != 16 || !strings.Contains(stderr, "key id "+id) {
			t.Fatal(id, stderr)
		}
	})
	w.step(t, "LOG has one line with the setup code, which is only in memory", func(t *testing.T) {
		starts := strings.Count(w.log.String(), "msg=ready")
		if n := len(codeLine.FindAllString(w.log.String(), -1)); n != starts {
			t.Fatalf("%d code lines for %d starts", n, starts)
		}
		code = w.setupCode()
		w.kill()
		defer func() { w.start(); code = w.setupCode() }()
		if got := w.database(false, "SELECT setup_code_hash, setup_code_expires_at FROM hub_settings"); got != "NULL|NULL" {
			t.Fatal(got)
		}
	})
	w.step(t, "UI GET setup/status says needs_setup, https and suggested_public_url", func(t *testing.T) {
		got := b.want(200, "GET", "/api/v1/setup/status", "")
		if got.at("needs_setup") != true || got.at("https") != false || got.text("suggested_public_url") != w.url {
			t.Fatal(got.raw)
		}
	})
	w.step(t, "a wrong code is 401 invalid_setup_code under the setup rate class", func(t *testing.T) {
		got := b.want(401, "POST", "/api/v1/setup/recovery-key", `{"setup_code":"0000-0000-0000"}`)
		if got.text("code") != "invalid_setup_code" || got.header.Get("RateLimit-Limit") != "10" {
			t.Fatal(got.raw, got.header)
		}
	})
	w.step(t, "over HTTPS from a trusted proxy the recovery key is shown", func(t *testing.T) {
		secure := map[string]string{"X-Forwarded-Proto": "https", "Origin": "https://" + strings.TrimPrefix(w.url, "http://")}
		got := b.want(200, "POST", "/api/v1/setup/recovery-key", `{"setup_code":"`+code+`"}`, secure)
		recovery = got.text("recovery_key")
		if got.text("delivery") != "shown" || len(recovery) < 52 || got.text("key_id") == "" {
			t.Fatal(got.raw)
		}
		if again := b.want(200, "POST", "/api/v1/setup/recovery-key", `{"setup_code":"`+code+`"}`, secure); again.text("recovery_key") != recovery {
			t.Fatal("a reload shows another key")
		}
	})
	w.step(t, "over plain HTTP the key stays on the hub and delivery is cli", func(t *testing.T) {
		got := b.want(200, "POST", "/api/v1/setup/recovery-key", `{"setup_code":"`+code+`"}`)
		if got.at("recovery_key") != nil || got.text("delivery") != "cli" || strings.Contains(got.raw, recovery[:9]) {
			t.Fatal(got.raw)
		}
	})
	w.step(t, "CLI hw master-key show prints the same recovery key while the hub runs", func(t *testing.T) {
		exit, stdout, stderr := command("master-key", "show", "--config-dir", w.config)
		if exit != 0 || strings.TrimSpace(stdout) != recovery {
			t.Fatal(exit, stderr)
		}
	})
	w.step(t, "POST setup/bootstrap that fails validation is 422 and makes no user", func(t *testing.T) {
		got := b.want(422, "POST", "/api/v1/setup/bootstrap", w.bootstrapBody(code, "not a url", "Mars/Olympus"))
		if got.text("code") != "validation_failed" || len(got.list("errors")) != 2 {
			t.Fatal(got.raw)
		}
		if me := b.call("GET", "/api/v1/me", ""); me.status != 401 {
			t.Fatal(me.raw)
		}
	})
	var created answer
	w.step(t, "POST setup/bootstrap answers 201 with the user, a CSRF token and the cookie", func(t *testing.T) {
		created = b.want(201, "POST", "/api/v1/setup/bootstrap", w.bootstrapBody(code, w.url, "Europe/Berlin"))
		if created.text("user", "role") != "admin" || created.text("csrf_token") == "" || created.text("session", "id") == "" ||
			!strings.HasPrefix(created.header.Get("Set-Cookie"), "hw_session=") {
			t.Fatal(created.raw, created.header)
		}
	})
	w.step(t, "DBW wrote the admin, the settings, the session and setup.completed together", func(t *testing.T) {
		w.kill()
		defer w.start()
		got := w.database(false, `SELECT u.role, u.created_via, h.public_url, h.timezone, h.setup_completed_at IS NOT NULL, h.setup_code_hash IS NULL,
			(SELECT count(*) FROM sessions), (SELECT count(*) FROM audit_events WHERE action = 'setup.completed') FROM users u, hub_settings h`)
		if got != "admin|bootstrap|"+w.url+"|Europe/Berlin|1|1|1|1" {
			t.Fatal(got)
		}
	})
	w.step(t, "UI GET me says can_write", func(t *testing.T) {
		if got := b.want(200, "GET", "/api/v1/me", ""); got.at("permissions", "can_write") != true {
			t.Fatal(got.raw)
		}
	})
	w.step(t, "UI GET hub/status has an onboarding list with nothing done", func(t *testing.T) {
		got := b.want(200, "GET", "/api/v1/hub/status", "")
		for _, step := range []string{"host_added", "channel_tested", "heartbeat_configured", "s3_configured", "backup_succeeded"} {
			if got.at("onboarding", step) != false {
				t.Fatal(step, got.raw)
			}
		}
	})
	w.step(t, "after the admin exists POST setup/bootstrap is 404 setup_completed", func(t *testing.T) {
		if got := b.want(404, "POST", "/api/v1/setup/bootstrap", w.bootstrapBody(code, w.url, "Europe/Berlin")); got.text("code") != "setup_completed" {
			t.Fatal(got.raw)
		}
	})
	w.step(t, "CLI hw bootstrap-token while the hub runs exits 1 and says stop the hub first", func(t *testing.T) {
		exit, stdout, stderr := command("bootstrap-token", "--config-dir", w.config, "--data-dir", w.data)
		if exit != 1 || stdout != "" || !strings.Contains(stderr, "stop the hub first") {
			t.Fatal(exit, stderr)
		}
	})
	w.step(t, "CLI hw bootstrap-token with a user refuses and says this version cannot reset a password", func(t *testing.T) {
		w.terminate()
		exit, stdout, stderr := command("bootstrap-token", "--config-dir", w.config, "--data-dir", w.data)
		if exit == 0 || stdout != "" || !strings.Contains(stderr, "cannot reset a password") {
			t.Fatal(exit, stderr)
		}
	})
}

func TestDiagram1_WrongCodesAndTheCommandLineCode(t *testing.T) {
	w := newWorld(t)
	w.start()
	b := w.browser()
	guess := func(address string) answer {
		return b.call("POST", "/api/v1/setup/recovery-key", `{"setup_code":"0000-0000-0000"}`, map[string]string{"X-Forwarded-For": address})
	}

	w.step(t, "five wrong codes lock one address with 429", func(t *testing.T) {
		for i := range 5 {
			if got := guess("203.0.113.5"); got.status != 401 {
				t.Fatal(i, got.raw)
			}
		}
		if got := guess("203.0.113.5"); got.status != 429 || got.header.Get("Retry-After") == "" {
			t.Fatal(got.status, got.raw)
		}
	})
	w.step(t, "ten wrong codes from anywhere end the code, with setup.code_rotated and one WARN", func(t *testing.T) {
		code := w.setupCode()
		for i := range 5 {
			if got := guess(fmt.Sprintf("203.0.113.%d", 10+i)); got.status != 401 {
				t.Fatal(i, got.raw)
			}
		}
		if got := b.call("POST", "/api/v1/setup/recovery-key", `{"setup_code":"`+code+`"}`, map[string]string{"X-Forwarded-For": "203.0.113.99"}); got.status != 401 {
			t.Fatal("the code still works", got.status)
		}
		warned := 0
		for line := range strings.Lines(w.log.String()) {
			if strings.Contains(line, "level=WARN") && strings.Contains(line, "setup code") {
				warned++
			}
		}
		w.terminate()
		if got := w.database(false, "SELECT count(*) FROM audit_events WHERE action = 'setup.code_rotated'"); got != "1" || warned != 1 {
			t.Fatal(got, warned, w.log.String())
		}
	})

	var code string
	w.step(t, "CLI hw bootstrap-token with the hub stopped saves a hash and prints the code", func(t *testing.T) {
		exit, stdout, stderr := command("bootstrap-token", "--config-dir", w.config, "--data-dir", w.data)
		code = strings.TrimSpace(stdout)
		if exit != 0 || len(code) != 14 {
			t.Fatal(exit, stderr)
		}
		if got := w.database(false, "SELECT setup_code_hash IS NOT NULL, setup_code_expires_at > 0 FROM hub_settings"); got != "1|1" {
			t.Fatal(got)
		}
	})
	w.step(t, "the next start waits for that code, does not print it and accepts it", func(t *testing.T) {
		before := len(codeLine.FindAllString(w.log.String(), -1))
		w.start()
		if !strings.Contains(w.log.String(), "waiting for the code from hw bootstrap-token") || strings.Contains(w.log.String(), code) ||
			len(codeLine.FindAllString(w.log.String(), -1)) != before {
			t.Fatal(w.log.String())
		}
		w.pass(time.Minute)
		w.browser().want(201, "POST", "/api/v1/setup/bootstrap", w.bootstrapBody(code, w.url, "UTC"))
	})
}

func TestDiagram1_APublicHTTPAddressIsWarnedAbout(t *testing.T) {
	w := newWorld(t)
	w.start()
	w.browser().want(201, "POST", "/api/v1/setup/bootstrap", w.bootstrapBody(w.setupCode(), "http://hub.example.test", "UTC"))
	w.eventually("no warning about plain HTTP", func() bool {
		return strings.Contains(w.log.String(), "public_url is plain HTTP on a public address")
	})
}

func TestDiagram1_ABadKeyVariableStopsTheStart(t *testing.T) {
	w := newWorld(t, "HOSTWATCH_MASTER_KEY=not-a-key")
	p := w.launch()
	select {
	case <-p.exited:
	case <-time.After(30 * time.Second):
		t.Fatal("still running")
	}
	if p.cmd.ProcessState.ExitCode() == 0 || !strings.Contains(w.log.String(), "HOSTWATCH_MASTER_KEY") || strings.Contains(w.log.String(), "not-a-key") {
		t.Fatal(w.log.String())
	}
}
