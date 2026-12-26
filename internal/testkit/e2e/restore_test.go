package e2e

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/agent/run"
	"github.com/18cygnus/hostwatch/internal/backup"
)

func TestFR_BACKUP_10_11_B3_04_07_TheMachineIsLostAndTheBackupBringsTheHubBack(t *testing.T) {
	w := newWorld(t)
	phone, address := w.phone()
	w.start()
	b := w.admin()
	b.want(200, "PATCH", "/api/v1/hub/settings", `{"allow_private_targets":true}`)
	b.want(201, "POST", "/api/v1/channels", `{"name":"phone","type":"ntfy","default_urgencies":["wake","today"],"config":{"base_url":"`+address+`","topic":"alerts"}}`)
	enrollment := b.want(201, "POST", "/api/v1/enrollment-tokens", `{"ttl_seconds":3600,"auto_ping":false}`).text("secret")
	agents := map[string]*agent{}
	for _, name := range []string{"alive", "diesafter", "backlater"} {
		agents[name] = w.agent(name, enrollment)
		if err := run.Enroll(context.Background(), agents[name].options, false); err != nil {
			t.Fatal(err)
		}
		agents[name].start().reports(time.Minute)
	}
	heard := func() []string {
		titles, _ := phone.messages()
		return titles
	}
	rings := func(n int) {
		t.Helper()
		w.until("the phone rings", 10*time.Minute, func() bool { return len(heard()) >= n })
	}
	w.pass(5 * time.Minute)
	agents["backlater"].stop()
	rings(1)

	b.want(202, "POST", "/api/v1/backups", "")
	w.eventually("the backup is made", func() bool {
		return strings.Contains(w.log.String(), `msg="backup made"`)
	})
	api := b.want(201, "POST", "/api/v1/me/tokens", `{"name":"ci","scope":"read"}`).text("secret")
	hosts := len(b.want(200, "GET", "/api/v1/hosts", "").list("items"))
	agents["backlater"].start()
	rings(2)
	agents["diesafter"].stop()
	rings(3)

	w.kill()
	archives := w.archives()
	if len(archives) != 1 {
		t.Fatal(archives)
	}
	outside := filepath.Join(t.TempDir(), filepath.Base(archives[0]))
	data, err := os.ReadFile(archives[0])
	if err == nil {
		err = os.WriteFile(outside, data, 0o600)
	}
	if err == nil {
		err = os.RemoveAll(w.data)
	}
	if err == nil {
		err = os.Mkdir(w.data, 0o700)
	}
	if err != nil {
		t.Fatal(err)
	}
	w.clock.Advance(72 * time.Hour)
	w.settle()
	before := heard()
	restored, err := backup.Restore(t.Context(), backup.RestoreOptions{Archive: outside, ConfigDir: w.config, DataDir: w.data,
		Clock: w.clock, Lookup: func(string) (string, bool) { return "", false }})
	if err != nil || restored.Key != "" || restored.Hosts != 3 || restored.OldFolder != "" {
		t.Fatal(restored, err)
	}
	w.start()
	back := w.clock.Now()
	b.want(401, "GET", "/api/v1/hosts", "")
	if status := w.browser().call("GET", "/api/v1/hosts", "", map[string]string{"Authorization": "Bearer " + api}).status; status != 401 {
		t.Fatal("the API token from before works:", status)
	}
	again := w.browser()
	again.want(200, "POST", "/api/v1/auth/login", `{"email":"`+email+`","password":"`+password+`"}`)
	status := again.want(200, "GET", "/api/v1/hub/status", "")
	if status.text("restored_at") == "" || status.text("restored_backup_at") == "" || status.text("restore_grace_until") == "" {
		t.Fatal(status.raw)
	}
	if got := len(again.want(200, "GET", "/api/v1/hosts", "").list("items")); got != hosts {
		t.Fatal(got, hosts)
	}
	agents["alive"].reports(10 * time.Minute)
	agents["backlater"].reports(10 * time.Minute)

	w.pass(9*time.Minute - w.clock.Now().Sub(back))
	w.sync()
	for _, title := range heard()[len(before):] {
		if !strings.Contains(title, "Recovered:") {
			t.Fatal("within the grace the phone got", heard()[len(before):])
		}
	}
	w.until("the server that really is down is reported", 8*time.Minute, func() bool {
		return strings.Contains(strings.Join(heard()[len(before):], "\n"), "diesafter")
	})
	w.pass(30 * time.Minute)
	after := heard()[len(before):]
	t.Log("the phone, after the restore:", strings.Join(after, " / "))
	for name, want := range map[string]int{"diesafter": 1, "backlater": 1, "alive": 0} {
		got := 0
		for _, title := range after {
			if strings.Contains(title, name) {
				got++
			}
		}
		if got != want {
			t.Errorf("%d messages about %s, want %d: %q", got, name, want, after)
		}
	}
}
