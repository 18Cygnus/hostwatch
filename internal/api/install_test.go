package api

import (
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestH4_6_OneLinerAndComposeSurviveHostileValues(t *testing.T) {
	f := newFleet(t)
	group := f.group(t, "g'\"$(touch pwned)`touch pwned`\n; touch pwned")
	for _, public := range []string{
		hubURL,
		"https://hub.example.test:8443",
		`http://a'$(touch pwned)';touch pwned;#`,
		"http://a`touch pwned`\"$(touch pwned)\ntouch pwned",
	} {
		f.setPublicURL(t, hubURL)
		admin := f.sessionFor(t, "ada@example.test", "admin")
		f.exec(t, "UPDATE hub_settings SET public_url = ?", public)
		f.clock.Advance(6 * time.Minute)
		rec := f.do(request{method: "POST", url: "/api/v1/enrollment-tokens", as: cred{csrf: admin.csrf},
			body: `{"default_group_id":"` + group.ID + `"}`, peer: "127.0.0.1:1",
			header: map[string]string{"Cookie": cookieName(public) + "=" + admin.cookie, "Origin": "http://localhost", "Host": "evil.example"}})
		made := into[createdToken](t, rec, 201)
		line, compose := made.Install.OneLiner, made.Install.DockerCompose

		dir := t.TempDir()
		for name, body := range map[string]string{
			"curl": "#!/bin/sh\nfor a in \"$@\"; do printf '%s\\000' \"$a\"; done >curl.args\nprintf 'printf \"%%s\\\\n\" \"$@\" >sh.args\\n'\n",
			"sudo": "#!/bin/sh\nexec \"$@\"\n",
		} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		for _, flags := range []string{"-nc", "-c"} {
			cmd := osexec.Command("sh", flags, line)
			cmd.Dir, cmd.Env = dir, []string{"PATH=" + dir + ":/usr/bin:/bin"}
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%q: sh %s %q: %v %s", public, flags, line, err, out)
			}
		}
		got, _ := os.ReadFile(filepath.Join(dir, "curl.args"))
		args, _ := os.ReadFile(filepath.Join(dir, "sh.args"))
		want := "--token\n" + made.Secret + "\n"
		plain := strings.HasPrefix(public, "http://")
		if plain {
			want += "--allow-insecure-http\n"
		}
		if strings.Contains(compose, "HW_ALLOW_INSECURE_HTTP: '1'") != plain {
			t.Errorf("%q: %s", public, compose)
		}
		if string(got) != "-fsSL\x00"+public+"/install.sh\x00" || string(args) != want {
			t.Errorf("%q: curl got %q, the script got %q", public, got, args)
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 4 {
			t.Errorf("%q: something else ran: %v", public, entries)
		}
		if strings.Contains(line+compose, "pwned;") != strings.Contains(public, "pwned;") || strings.Contains(line, group.Name) ||
			strings.Contains(compose, "HW_GROUP") || strings.Contains(line, "--group") {
			t.Errorf("%q: the group is in the snippets: %s %s", public, line, compose)
		}
		if made.Install.HubURL != public || made.Install.InstallScriptURL != public+"/install.sh" || *made.Install.Group != group.Name ||
			strings.Contains(line+compose, "evil.example") {
			t.Errorf("%+v", made.Install)
		}
	}
}

func TestAC_AGENT_32_ComposeSnippet(t *testing.T) {
	f := newFleet(t)
	made := f.token(t, `{}`)
	for _, want := range []string{
		"/hostwatch-agent:dev", "network_mode: host", "read_only: true", `cap_drop: ["ALL"]`,
		"HW_HUB_URL: '" + hubURL + "'", "HW_TOKEN: '" + made.Secret + "'", "HW_ALLOW_INSECURE_HTTP: '1'",
		"volumes:\n      - hostwatch-agent-data:/var/lib/hostwatch-agent\n      - /proc:/host/proc:ro\n      - /:/host/root:ro,rslave\nvolumes:\n",
	} {
		if !strings.Contains(made.Install.DockerCompose, want) {
			t.Error("missing", want, made.Install.DockerCompose)
		}
	}
}
