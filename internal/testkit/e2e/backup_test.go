package e2e

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func (w *world) past(hour int) {
	w.t.Helper()
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		w.t.Fatal(err)
	}
	now := w.clock.Now().In(berlin)
	next := time.Date(now.Year(), now.Month(), now.Day(), hour, 0, 30, 0, berlin)
	if !next.After(now) {
		next = next.AddDate(0, 0, 1)
	}
	w.advance(next.Sub(now))
}

func (w *world) archives() []string {
	w.t.Helper()
	got, err := filepath.Glob(filepath.Join(w.data, "backups", "backup-*"))
	if err != nil {
		w.t.Fatal(err)
	}
	return got
}

func unpack(t *testing.T, path string) map[string][]byte {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zipped, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for tarred := tar.NewReader(zipped); ; {
		h, err := tarred.Next()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		if out[h.Name], err = io.ReadAll(tarred); err != nil {
			t.Fatal(err)
		}
	}
}

func (w *world) phone() (*receiver, string) {
	w.t.Helper()
	phone := &receiver{}
	listener, err := net.Listen("tcp", privateAddress(w.t)+":0")
	if err != nil {
		w.t.Fatal(err)
	}
	server := &http.Server{Handler: phone, ReadHeaderTimeout: time.Minute}
	go server.Serve(listener)
	w.t.Cleanup(func() { server.Close() })
	return phone, "http://" + listener.Addr().String()
}

func TestFR_BACKUP_02_03_AC_SEC_20_B7_TheNightlyArchiveOpensInASecondHubAndHoldsNoUsableSecret(t *testing.T) {
	w := newWorld(t)
	_, phone := w.phone()
	w.past(12)
	w.start()
	b := w.admin()
	b.want(200, "PATCH", "/api/v1/hub/settings", `{"allow_private_targets":true}`)
	b.want(201, "POST", "/api/v1/channels", `{"name":"phone","type":"ntfy","default_urgencies":["wake"],
		"config":{"base_url":"`+phone+`","topic":"hostwatch-VERYPRIVATE","access_token":"tk_plainchannelsecret"}}`)
	b.want(201, "POST", "/api/v1/groups", `{"name":"kept-group"}`)
	enrollment := b.token()
	api := b.want(201, "POST", "/api/v1/me/tokens", `{"name":"ci","scope":"read"}`).text("secret")
	groups := b.want(200, "GET", "/api/v1/groups", "").raw
	channels := fmt.Sprint(b.want(200, "GET", "/api/v1/channels", "").list("items"))
	if len(w.archives()) != 0 {
		t.Fatal(w.archives())
	}
	live, err := b.client.Do(b.request("GET", "/api/v1/stream", "", nil))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { live.Body.Close() })
	heard := &text{}
	go io.Copy(heard, live.Body)
	w.eventually("the stream is open", func() bool { return strings.Contains(heard.String(), "event: hello") })
	w.past(3)
	w.eventually("the screen is told about the backup", func() bool { return strings.Contains(heard.String(), "event: hub.status_changed") })
	w.eventually("the 03:00 backup is made", func() bool {
		return len(w.archives()) == 1 && strings.HasSuffix(w.archives()[0], ".tar.gz") &&
			strings.Contains(w.log.String(), `msg="backup made"`)
	})
	w.kill()
	if got := w.database(false, "SELECT trigger, status FROM backup_runs"); got != "scheduled|ok" {
		t.Fatal(got)
	}
	archive := w.archives()[0]
	content := unpack(t, archive)
	if len(content) != 2 {
		t.Fatal(len(content))
	}
	var manifest struct {
		MasterKeyID string `json:"master_key_id"`
	}
	if err := json.Unmarshal(content["manifest.json"], &manifest); err != nil || manifest.MasterKeyID == "" ||
		manifest.MasterKeyID != w.database(false, "SELECT master_key_id FROM secret_meta") {
		t.Fatal(manifest, err)
	}
	key, err := os.ReadFile(filepath.Join(w.config, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	session := ""
	for _, cookie := range b.client.Jar.Cookies(b.request("GET", "/", "", nil).URL) {
		session = cookie.Value
	}
	if session == "" {
		t.Fatal("no session cookie")
	}
	plain := bytes.Join([][]byte{content["hostwatch.db"], content["manifest.json"]}, nil)
	for name, secret := range map[string]string{
		"master key": string(key), "master key text": base64.StdEncoding.EncodeToString(key), "password": password,
		"session": session, "enrollment token": enrollment, "API token": api, "channel token": "tk_plainchannelsecret", "topic": "hostwatch-VERYPRIVATE",
	} {
		if secret == "" || bytes.Contains(plain, []byte(secret)) || strings.Contains(w.log.String(), secret) && name != "password" {
			t.Errorf("%s is readable in the archive or the log", name)
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(archive), "master.key")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}

	second := newWorld(t)
	for path, data := range map[string][]byte{
		filepath.Join(second.data, "hostwatch.db"): content["hostwatch.db"],
		filepath.Join(second.config, "master.key"): key,
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	second.address = w.address
	second.start()
	again := second.browser()
	again.want(200, "POST", "/api/v1/auth/login", `{"email":"`+email+`","password":"`+password+`"}`)
	if got := again.want(200, "GET", "/api/v1/groups", "").raw; got != groups {
		t.Fatal(got, groups)
	}
	if got := fmt.Sprint(again.want(200, "GET", "/api/v1/channels", "").list("items")); got != channels {
		t.Fatal(got, channels)
	}
	second.terminate()
	second.intact()
	if got := second.database(false, "SELECT status, error FROM backup_runs"); got != "failed|interrupted" {
		t.Fatal("the run the archive was made from, on a machine without the archive:", got)
	}
}

func TestFR_BACKUP_08_FR_ALERT_13_B1_12_BackupsThatKeepFailingReachThePhoneAndAGoodOneEndsIt(t *testing.T) {
	w := newWorld(t)
	phone, address := w.phone()
	w.start()
	b := w.admin()
	b.want(200, "PATCH", "/api/v1/hub/settings", `{"allow_private_targets":true}`)
	channel := b.want(201, "POST", "/api/v1/channels", `{"name":"phone","type":"ntfy","config":{"base_url":"`+address+`","topic":"alerts"}}`).text("id")
	rule := ""
	for _, r := range b.want(200, "GET", "/api/v1/alert-rules", "").list("items") {
		if r.(map[string]any)["kind"] == "backup_stale" {
			rule = r.(map[string]any)["id"].(string)
		}
	}
	b.want(200, "PATCH", "/api/v1/alert-rules/"+rule, `{"channel_ids":["`+channel+`"]}`)
	w.kill()
	w.alter(false, "UPDATE backup_settings SET local_dir = '/nowhere/unplugged'")
	w.start()
	incidents := func() string {
		w.kill()
		defer w.start()
		return w.database(false, "SELECT status FROM incidents WHERE rule_kind = 'backup_stale'")
	}
	for range 3 {
		w.past(4)
		w.pass(30 * time.Second)
	}
	w.sync()
	if got := incidents(); got != "open" {
		t.Fatalf("after three failed nights: %q", got)
	}
	w.eventually("the phone rings", func() bool {
		w.pass(time.Second)
		got, _ := phone.messages()
		return len(got) == 1 && strings.Contains(got[0], "Backups are stale")
	})
	w.past(4)
	w.pass(30 * time.Second)
	w.kill()
	if got := w.database(false, "SELECT (count(*) >= 3) || ' ' || count(DISTINCT error) || ' ' || min(error) FROM backup_runs WHERE status = 'failed' AND trigger = 'scheduled'"); got != "1 1 folder_missing" {
		t.Fatal(got)
	}
	w.alter(false, "UPDATE backup_settings SET local_dir = 'backups'")
	w.start()
	w.past(4)
	w.pass(30 * time.Second)
	w.eventually("the phone hears it is over", func() bool {
		w.pass(time.Second)
		got, _ := phone.messages()
		return len(got) == 2 && strings.Contains(got[1], "Recovered")
	})
	if got := incidents(); got != "resolved" {
		t.Fatalf("after a good night: %q", got)
	}
}
