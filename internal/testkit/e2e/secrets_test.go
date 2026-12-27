package e2e

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"io"
	"io/fs"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/18cygnus/hostwatch/internal/agent/run"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

var (
	issuedSecret  = regexp.MustCompile(`hw[a-z]_[A-Za-z0-9_-]{43}`)
	pathParameter = regexp.MustCompile(`\{[^}]+\}`)
)

var handedOut = map[string][]string{
	"POST /api/v1/setup/recovery-key": {"recovery_key"},
	"POST /api/v1/me/tokens":          {"secret"},
	"POST /api/v1/invites":            {"secret", "url"},
	"POST /api/v1/enrollment-tokens":  {"secret", "install"},
	"POST /api/v1/channels":           {"revealed_topic"},
	"POST /agent/v1/enroll":           {"agent_secret"},
}

const readable = 12

type vault struct {
	t       *testing.T
	fields  map[string]bool
	mu      sync.Mutex
	secrets map[string]string
	places  map[string][]string
	streams []*text
}

func (v *vault) learn(kind, value string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if u, err := url.Parse(value); err == nil && u.Host != "" {
		value = u.RequestURI()
	}
	if len(value) < readable {
		v.t.Errorf("a %s of %d bytes is too short to search for", kind, len(value))
		return
	}
	v.secrets[value] = kind
}

func (v *vault) saw(where, data string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.places[where] = append(v.places[where], data)
}

func (v *vault) read(where string, data []byte) {
	zipped, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		v.saw(where, string(data))
		return
	}
	plain, err := io.ReadAll(zipped)
	if err != nil {
		v.t.Error(where, err)
	}
	for tarred := tar.NewReader(bytes.NewReader(plain)); ; {
		member, err := tarred.Next()
		if errors.Is(err, io.EOF) {
			return
		}
		if err != nil {
			v.saw(where, string(plain))
			return
		}
		entry, err := io.ReadAll(tarred)
		if err != nil {
			v.t.Error(where, err)
		}
		v.saw("archive", member.Name+"\n"+string(entry))
	}
}

func eachString(value any, key string, found func(key, value string)) {
	switch here := value.(type) {
	case map[string]any:
		for k, inner := range here {
			eachString(inner, k, found)
		}
	case []any:
		for _, inner := range here {
			eachString(inner, key, found)
		}
	case string:
		found(key, here)
	}
}

func (v *vault) sent(body []byte) {
	var value any
	if json.Unmarshal(body, &value) == nil {
		eachString(value, "", func(key, s string) {
			if v.fields[key] {
				v.learn(key, s)
			}
		})
	}
}

func (v *vault) answered(route string, header http.Header, data []byte) {
	for _, secret := range issuedSecret.FindAllString(string(data), -1) {
		v.learn(secret[:4], secret)
	}
	var body map[string]any
	if json.Unmarshal(data, &body) == nil {
		for _, field := range handedOut[route] {
			if s, ok := body[field].(string); ok && field != "url" {
				v.learn(field, s)
			}
			delete(body, field)
		}
		rest, err := json.Marshal(body, json.Deterministic(true))
		if err != nil {
			v.t.Fatal(err)
		}
		data = rest
	}
	var head strings.Builder
	header.Write(&head)
	v.saw("answer", route+"\n"+head.String())
	v.read("answer", data)
}

type recording struct {
	v    *vault
	base http.RoundTripper
}

func (r recording) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.GetBody != nil {
		body, err := req.GetBody()
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(body)
		if err != nil {
			return nil, err
		}
		r.v.sent(data)
	}
	res, err := r.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	for _, cookie := range res.Cookies() {
		if cookie.Value != "" {
			r.v.learn("session", cookie.Value)
		}
	}
	header := res.Header.Clone()
	header.Del("Set-Cookie")
	if req.URL.Path == "/api/v1/stream" {
		heard := &text{}
		r.v.streams = append(r.v.streams, heard)
		res.Body = struct {
			io.Reader
			io.Closer
		}{io.TeeReader(res.Body, heard), res.Body}
		return res, nil
	}
	data, err := io.ReadAll(res.Body)
	res.Body.Close()
	res.Body = io.NopCloser(bytes.NewReader(data))
	r.v.answered(req.Method+" "+req.URL.Path, header, data)
	return res, err
}

func (v *vault) files(root string, skip ...string) {
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() || slices.Contains(skip, entry.Name()) {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		where := "file"
		if strings.HasSuffix(path, "-wal") {
			where = "wal"
		}
		v.saw("file name", path)
		v.read(where, data)
		return nil
	})
	if err != nil {
		v.t.Fatal(err)
	}
}

func (v *vault) search() {
	pieces := map[string]string{}
	for secret, kind := range v.secrets {
		inHex := hex.EncodeToString([]byte(secret))
		forms := []string{secret, url.QueryEscape(secret), url.PathEscape(secret), strconv.Quote(secret), inHex, strings.ToUpper(inHex)}
		for skipped := range 3 {
			rest := []byte(secret)[skipped:]
			forms = append(forms, base64.RawStdEncoding.EncodeToString(rest), base64.RawURLEncoding.EncodeToString(rest))
		}
		for _, form := range forms {
			for at := range len(form) - readable + 1 {
				pieces[form[at:at+readable]] = kind
			}
		}
	}
	for where, all := range v.places {
		for _, data := range all {
			for at := range len(data) - readable + 1 {
				if kind, found := pieces[data[at:at+readable]]; found {
					v.t.Errorf("part of a %s is readable in a %s: %.300q", kind, where, data[max(0, at-150):at]+"<SECRET>")
					break
				}
			}
		}
	}
}

type destination struct {
	v       *vault
	own     string
	broken  atomic.Bool
	arrived atomic.Int32
}

func (d *destination) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var echo strings.Builder
	echo.WriteString(r.URL.String() + "\n")
	r.Header.Write(&echo)
	header := r.Header.Clone()
	header.Del(d.own)
	var kept strings.Builder
	header.Write(&kept)
	d.v.saw("notification", kept.String()+string(body))
	d.arrived.Add(1)
	if d.broken.Load() {
		w.WriteHeader(http.StatusInternalServerError)
		io.WriteString(w, echo.String()+string(body))
	}
}

func (w *world) serveOnPrivateAddress(h http.Handler) string {
	w.t.Helper()
	listener, err := net.Listen("tcp", privateAddress(w.t)+":0")
	if err != nil {
		w.t.Fatal(err)
	}
	server := &http.Server{Handler: h, ReadHeaderTimeout: time.Minute}
	go server.Serve(listener)
	w.t.Cleanup(func() { server.Close() })
	return "http://" + listener.Addr().String()
}

func contractOfHub(t *testing.T) (contract *openapi3.T, secretFields map[string]bool) {
	t.Helper()
	contract, err := openapi3.NewLoader().LoadFromFile("../../../spec/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	secretFields = map[string]bool{"topic": true}
	for _, schema := range contract.Components.Schemas {
		for name, property := range schema.Value.Properties {
			if property.Value.WriteOnly {
				secretFields[name] = true
			}
		}
	}
	return contract, secretFields
}

func TestAC_SEC_06_AC_SEC_16_NoSecretIsReadableAnywhereFromSetupToRestore(t *testing.T) {
	contract, secretFields := contractOfHub(t)
	v := &vault{t: t, fields: secretFields, secrets: map[string]string{}, places: map[string][]string{}}
	w := newWorld(t, noDNS+"=1")
	signedOut := func() *browser {
		b := w.browser()
		b.client.Transport = recording{v, http.DefaultTransport}
		return b
	}

	s3 := testkit.NewS3(t, w.clock.Now)
	storage := w.serveOnPrivateAddress(s3)
	ntfy, hook, pulse := &destination{v: v, own: "Authorization"}, &destination{v: v, own: "X-Hook-Key"}, &destination{v: v}
	ntfyURL, hookURL, pulseURL := w.serveOnPrivateAddress(ntfy), w.serveOnPrivateAddress(hook), w.serveOnPrivateAddress(pulse)

	w.past(12)
	w.start()
	v.learn("setup code", w.setupCode())
	key, err := os.ReadFile(filepath.Join(w.config, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	v.learn("master key", string(key))

	admin := signedOut()
	secure := map[string]string{"X-Forwarded-Proto": "https", "Origin": "https://" + strings.TrimPrefix(w.url, "http://")}
	admin.want(200, "POST", "/api/v1/setup/recovery-key", `{"setup_code":"`+w.setupCode()+`"}`, secure)
	admin.want(201, "POST", "/api/v1/setup/bootstrap", w.bootstrapBody(w.setupCode(), w.url, "Europe/Berlin"))
	open := func(b *browser) {
		res, err := b.client.Do(b.request("GET", "/api/v1/stream", "", nil))
		if err != nil || res.StatusCode != 200 {
			t.Fatal(res, err)
		}
		t.Cleanup(func() { res.Body.Close() })
		go io.Copy(io.Discard, res.Body)
	}
	open(admin)

	admin.want(200, "PATCH", "/api/v1/hub/settings", `{"allow_private_targets":true}`)
	admin.want(200, "PATCH", "/api/v1/hub/settings", `{"heartbeat_url":"`+pulseURL+`/ping/pulse-path-TESTTESTTEST"}`)
	admin.want(200, "POST", "/api/v1/hub/heartbeat/test", "")
	var channels []string
	for _, body := range []string{
		`{"name":"phone","type":"ntfy","default_urgencies":["wake","today"],"config":{"base_url":"` + ntfyURL + `","topic":"topic-TESTTESTTEST","access_token":"tk_TESTTESTTESTntfy"}}`,
		`{"name":"hook","type":"webhook","default_urgencies":["wake","today"],"config":{"url":"` + hookURL + `/services/path-TESTTESTTEST","format":"slack","header_name":"X-Hook-Key","header_value":"header-TESTTESTTEST"}}`,
		`{"name":"telegram","type":"telegram","default_urgencies":["wake","today"],"config":{"bot_token":"123456789:AAHdqTcvCH1vGWJxfSeofSAs0K5PALDsaw","chat_id":"-1001234567890"}}`,
	} {
		channels = append(channels, admin.want(201, "POST", "/api/v1/channels", body).text("id"))
	}
	for _, id := range channels {
		admin.want(200, "POST", "/api/v1/channels/"+id+"/test", "")
	}
	admin.want(200, "PATCH", "/api/v1/backups/settings", `{"s3_enabled":true,"s3_endpoint":"`+storage+`","s3_bucket":"`+s3.Bucket+
		`","s3_region":"`+testkit.S3Region+`","s3_path_style":true,"s3_access_key":"`+testkit.S3AccessKey+`","s3_secret_key":"`+testkit.S3SecretKey+`"}`)
	admin.want(200, "POST", "/api/v1/backups/test-target", `{"target":"s3"}`)

	link := admin.want(201, "POST", "/api/v1/invites", `{"role":"viewer","email":"eve@example.test"}`).text("secret")
	viewer := signedOut()
	viewer.want(200, "POST", "/api/v1/invites/preview", `{"token":"`+link+`"}`)
	viewer.want(201, "POST", "/api/v1/invites/accept", `{"token":"`+link+`","display_name":"Eve","password":"first viewer passphrase"}`)
	viewer.want(204, "POST", "/api/v1/me/password", `{"current_password":"first viewer passphrase","new_password":"second viewer passphrase"}`)
	open(viewer)
	reads := admin.want(201, "POST", "/api/v1/me/tokens", `{"name":"reads","scope":"read"}`).text("secret")
	writes := admin.want(201, "POST", "/api/v1/me/tokens", `{"name":"writes","scope":"write"}`).text("secret")
	admin.want(201, "POST", "/api/v1/groups", `{"name":"web"}`, map[string]string{"Authorization": "Bearer " + writes})

	enrollment := admin.want(201, "POST", "/api/v1/enrollment-tokens", `{"ttl_seconds":3600}`).text("secret")
	a := w.agent("edge-one", enrollment)
	if err := run.Enroll(context.Background(), a.options, false); err != nil {
		t.Fatal(err)
	}
	a.start().reports(time.Minute)
	admin.want(201, "POST", "/api/v1/checks", `{"name":"site","type":"tcp","target":"`+strings.TrimPrefix(ntfyURL, "http://")+`"}`)
	admin.want(201, "POST", "/api/v1/maintenance-windows", `{"name":"sunday","kind":"weekly","weekdays":["sun"],"start_time":"03:00","duration_minutes":30,"affects":{"rules":"*","hosts":"*"}}`)
	w.pass(2 * time.Minute)
	ntfy.broken.Store(true)
	hook.broken.Store(true)
	pulse.broken.Store(true)
	before := ntfy.arrived.Load()
	a.stop()
	w.until("the dead host is told to both receivers", 10*time.Minute, func() bool { return ntfy.arrived.Load() > before && hook.arrived.Load() > 1 })
	w.pass(2 * time.Minute)
	for _, id := range channels {
		admin.want(200, "POST", "/api/v1/channels/"+id+"/test", "")
	}
	admin.want(200, "POST", "/api/v1/hub/heartbeat/test", "")

	made := admin.want(202, "POST", "/api/v1/backups", "").text("id")
	w.eventually("the backup is made and copied", func() bool {
		got := admin.want(200, "GET", "/api/v1/backups/"+made, "")
		return got.text("status") == "ok" && got.text("s3_status") == "ok"
	})
	admin.want(200, "POST", "/api/v1/backups/"+made+"/verify", "")

	sweep := func(who string, b *browser, header map[string]string) {
		t.Helper()
		for _, path := range slices.Sorted(maps.Keys(contract.Paths.Map())) {
			get := contract.Paths.Value(path).Get
			if get == nil || !strings.HasPrefix(path, "/api/v1/") || get.OperationID == "getStream" {
				continue
			}
			w.pass(time.Second)
			url := path
			if list, _, has := strings.Cut(path, "/{"); has {
				listed := b.call("GET", list, "", header)
				if who != "admin" && listed.status == 403 {
					continue
				}
				url = pathParameter.ReplaceAllString(path, listed.text("items", "0", "id"))
			}
			switch get.OperationID {
			case "getHostSeries":
				url += "?metric=cpu_pct,mem_used_pct&range=1h"
			case "getCheckSeries":
				url += "?range=24h"
			}
			got := b.call("GET", url, "", header)
			testkit.MatchesContract(t, contract, "GET", path, url, got.status, got.header, []byte(got.raw))
			refused := who != "admin" && got.status == 403
			if got.status != 200 && !refused {
				t.Errorf("%s as %s: %d %s", url, who, got.status, got.raw)
			}
		}
	}
	sweep("admin", admin, nil)
	sweep("viewer", viewer, nil)
	sweep("read token", signedOut(), map[string]string{"Authorization": "Bearer " + reads})
	v.files(w.data)

	w.kill()
	archives := w.archives()
	if len(archives) != 1 {
		t.Fatal(archives)
	}
	code, stdout, stderr := command("restore", "--from", archives[0], "--config-dir", w.config, "--data-dir", w.data)
	if code != 0 {
		t.Fatal(code, stderr)
	}
	v.saw("command", stdout+stderr)
	w.start()
	admin.want(401, "GET", "/api/v1/me", "")
	again := signedOut()
	again.want(200, "POST", "/api/v1/auth/login", `{"email":"`+email+`","password":"`+password+`"}`)
	open(again)
	a.start().reports(10 * time.Minute)
	again.want(401, "GET", "/api/v1/me", "", map[string]string{"Authorization": "Bearer " + reads})
	after := again.want(201, "POST", "/api/v1/me/tokens", `{"name":"after","scope":"read"}`).text("secret")
	again.want(201, "POST", "/api/v1/enrollment-tokens", `{"ttl_seconds":3600}`)
	sweep("admin", again, nil)
	sweep("read token", signedOut(), map[string]string{"Authorization": "Bearer " + after})
	v.files(w.data)
	a.stop()
	w.kill()

	v.files(w.data)
	v.files(w.config, "master.key")
	v.files(filepath.Dir(a.creds), filepath.Base(a.creds))
	for _, metrics := range []bool{false, true} {
		for _, table := range strings.Split(w.database(metrics, "SELECT name FROM sqlite_schema WHERE type = 'table'"), "\n") {
			v.saw("column", w.database(metrics, "SELECT * FROM "+table))
		}
	}
	for _, name := range s3.Keys() {
		data, _ := s3.Object(name)
		v.saw("file name", name)
		v.read("s3", data)
	}
	v.saw("log", codeLine.ReplaceAllString(w.log.String(), `msg="setup code for the first admin" setup_code=<printed here> `))
	v.saw("log", a.log.String()+a.out.String())
	for _, exchanged := range a.wire.seen() {
		v.answered("POST "+exchanged.path, nil, []byte(exchanged.raw))
	}
	for _, heard := range v.streams {
		v.saw("stream", heard.String())
	}

	for where, marker := range map[string]string{"file": email, "file name": "hostwatch.db", "wal": "aud_", "column": email, "archive": email, "answer": email, "log": "msg=ready",
		"stream": "event: hello", "notification": "edge-one", "command": email} {
		if !slices.ContainsFunc(v.places[where], func(data string) bool { return strings.Contains(data, marker) }) {
			t.Errorf("the search reads no %s", where)
		}
	}
	if len(s3.Keys()) == 0 {
		t.Error("nothing reached S3")
	}
	kinds := slices.Collect(maps.Values(v.secrets))
	for _, want := range slices.Concat(slices.Collect(maps.Keys(secretFields)),
		[]string{"setup code", "master key", "recovery_key", "session", "secret", "revealed_topic", "agent_secret", "hwa_", "hwe_", "hwi_", "hwt_"}) {
		if !slices.Contains(kinds, want) && !slices.ContainsFunc(slices.Collect(maps.Keys(v.secrets)), func(s string) bool { return strings.HasPrefix(s, want) }) {
			t.Errorf("the scenario never made a %s", want)
		}
	}
	v.search()
}
