package e2e

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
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
	var dies, returns []string
	stays := []string{"deadbefore-0", "deadbefore-1"}
	for i := range 5 {
		dies = append(dies, fmt.Sprintf("diesafter-%d", i))
	}
	for i := range 10 {
		returns = append(returns, fmt.Sprintf("backlater-%d", i))
	}
	agents := map[string]*agent{}
	each := func(names []string, do func(*agent)) {
		for _, name := range names {
			do(agents[name])
		}
	}
	for _, name := range slices.Concat([]string{"alive"}, dies, returns, stays) {
		w.pass(15 * time.Second)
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
	told := func(from int, names []string, word string) bool {
		_, bodies := phone.messages()
		titles := heard()
		all := strings.Join(titles[from:], "\n") + strings.Join(bodies[from:], "\n")
		return !slices.ContainsFunc(names, func(name string) bool { return !strings.Contains(all, name+" "+word) })
	}
	rings := func(names []string, word string) {
		t.Helper()
		w.until("the phone rings", 10*time.Minute, func() bool { return told(0, names, word) })
	}
	w.pass(2 * time.Minute)
	down := slices.Concat(returns, stays)
	each(down, (*agent).stop)
	rings(down, "stopped reporting")

	b.want(202, "POST", "/api/v1/backups", "")
	manual := regexp.MustCompile(`msg="backup made" backup_id=\S+ trigger=manual path=(\S+)`)
	w.eventually("the backup is made", func() bool { return manual.MatchString(w.log.String()) })
	api := b.want(201, "POST", "/api/v1/me/tokens", `{"name":"ci","scope":"read"}`).text("secret")
	hosts := len(b.want(200, "GET", "/api/v1/hosts", "").list("items"))
	each(returns, func(a *agent) { a.start() })
	w.pass(5 * time.Minute)
	each(dies, (*agent).stop)
	rings(dies, "stopped reporting")

	w.kill()
	archive := manual.FindStringSubmatch(w.log.String())[1]
	outside := filepath.Join(t.TempDir(), filepath.Base(archive))
	data, err := os.ReadFile(archive)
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
	if err != nil || restored.Key != "" || restored.Hosts != 18 || restored.OldFolder != "" {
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
	each(returns, func(a *agent) { a.reports(10 * time.Minute) })

	w.pass(9*time.Minute - w.clock.Now().Sub(back))
	w.sync()
	for _, title := range heard()[len(before):] {
		if !strings.Contains(title, "Recovered:") {
			t.Fatal("within the grace the phone got", heard()[len(before):])
		}
	}
	w.until("the servers that really are down are reported", 8*time.Minute, func() bool { return told(len(before), dies, "stopped reporting") })
	w.pass(10 * time.Minute)
	titles, bodies := phone.messages()
	after := titles[len(before):]
	all := strings.Join(after, "\n") + "\n" + strings.Join(bodies[len(before):], "\n")
	t.Log("the phone, after the restore:", strings.Join(after, " / "))
	for _, name := range dies {
		if strings.Count(all, name+" stopped reporting") != 1 {
			t.Errorf("%s is not told exactly once: %s", name, all)
		}
	}
	for _, name := range stays {
		if strings.Count(all, name+" stopped reporting") > 1 {
			t.Errorf("%s is repeated more than once: %s", name, all)
		}
	}
	if strings.Contains(all, "alive") || len(after) > len(dies)+len(returns)+len(stays) {
		t.Errorf("a burst of %d messages: %q", len(after), after)
	}
}
