package agentapi_test

import (
	"bytes"
	"encoding/json"
	"mime"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/18cygnus/hostwatch/internal/testkit"
)

func contract(t testing.TB) *openapi3.T {
	t.Helper()
	doc, err := openapi3.NewLoader().LoadFromFile("../../spec/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func matches(t testing.TB, doc *openapi3.T, path string, r reply) {
	t.Helper()
	response := doc.Paths.Value(path).Post.Responses.Status(r.status)
	if response == nil {
		t.Fatalf("%s: status %d is not in the contract: %s", path, r.status, r.raw)
	}
	mediaType := r.header.Get("Content-Type")
	content := response.Value.Content[mediaType]
	if content == nil {
		t.Fatalf("%s %d: media type %q is not in the contract", path, r.status, mediaType)
	}
	var body any
	if err := json.Unmarshal(r.raw, &body); err != nil {
		t.Fatalf("%s %d: %v", path, r.status, err)
	}
	if err := content.Schema.Value.VisitJSON(body, openapi3.EnableJSONSchema2020()); err != nil {
		t.Fatalf("%s %d: %v\n%s", path, r.status, err, r.raw)
	}
	if extra := testkit.Unwritten(body, content.Schema.Value); len(extra) > 0 {
		t.Fatalf("%s %d: fields the contract does not name %q\n%s", path, r.status, extra, r.raw)
	}
}

func TestContract_AgentResponsesMatchOpenAPI(t *testing.T) {
	const enrollPath, pushPath = "/agent/v1/enroll", "/agent/v1/push"
	doc := contract(t)
	h := newHub(t)
	seen := map[string]bool{}
	check := func(path string, r reply) {
		t.Helper()
		matches(t, doc, path, r)
		if r.status == http.StatusUnauthorized && r.header.Get("WWW-Authenticate") != `Bearer realm="hostwatch"` {
			t.Fatalf("%s: no challenge", path)
		}
		seen[path[len("/agent/v1/"):]+" "+http.StatusText(r.status)] = true
	}
	token := h.token(tokenOptions{})
	created := h.enrollRaw(token, enrollBody("app"))
	check(enrollPath, created)
	a := &agent{h: h, id: created.text("host_id"), secret: created.text("agent_secret"), name: "app"}
	example := doc.Components.Schemas["AgentEnrollRequest"].Value.Example.(map[string]any)
	example["group"] = nil
	check(enrollPath, h.enrollRaw(token, example))
	check(enrollPath, h.enrollRaw("hwe_TESTTESTTESTunknown", enrollBody("b")))
	check(enrollPath, h.enrollRaw(token, object{"protocol_version": 1}))
	check(enrollPath, h.enrollRaw(token, object{"protocol_version": 2}))
	check(enrollPath, h.do("POST", enrollPath, token, h.freshIP(), []byte("{")))
	check(enrollPath, h.do("POST", enrollPath, token, h.freshIP(), []byte(strings.Repeat(" ", 300<<10))))
	h.settings("max_hosts = 1")
	check(enrollPath, h.enrollRaw(token, enrollBody("c")))
	for range 11 {
		check(enrollPath, h.do("POST", enrollPath, "", "198.51.100.1", nil))
	}

	check(pushPath, a.push(0, sample(h.clock.Now())))
	check(pushPath, a.push(time.Hour, sample(h.clock.Now().Add(time.Hour))))
	body := a.body(0)
	body["interval_seconds"] = 1
	h.clock.Advance(2 * time.Second)
	check(pushPath, a.send(encode(body)))
	check(pushPath, a.send([]byte("{")))
	check(pushPath, a.send([]byte(`{"protocol_version":2}`)))
	h.clock.Advance(time.Minute)
	check(pushPath, a.send([]byte(strings.Repeat(" ", 300<<10))))
	check(pushPath, h.do("POST", pushPath, "hwa_TESTTESTTESTunknown", h.freshIP(), nil))
	for range 6 {
		check(pushPath, a.send(encode(a.body(0))))
	}
	for _, want := range []string{
		"enroll Created", "enroll Bad Request", "enroll Unauthorized", "enroll Conflict", "enroll Request Entity Too Large",
		"enroll Unprocessable Entity", "enroll Upgrade Required", "enroll Too Many Requests",
		"push OK", "push Bad Request", "push Unauthorized", "push Request Entity Too Large", "push Unprocessable Entity",
		"push Upgrade Required", "push Too Many Requests",
	} {
		if !seen[want] {
			t.Errorf("never answered %s", want)
		}
	}
}

func TestFR_HOST_03_InstallScriptAnswerMatchesOpenAPI(t *testing.T) {
	h := newHub(t)
	h.settings("public_url = 'https://hub.example.test'")
	r := h.do("GET", "/install.sh", "", h.freshIP(), nil)
	response := contract(t).Paths.Value("/install.sh").Get.Responses.Status(r.status)
	mediaType, _, err := mime.ParseMediaType(r.header.Get("Content-Type"))
	if err != nil || r.status != http.StatusOK || response.Value.Content[mediaType] == nil || !bytes.HasPrefix(r.raw, []byte("#!/bin/sh\n")) {
		t.Fatal(r.status, r.header, err)
	}
}

func FuzzAgentBodies(f *testing.F) {
	h := newHub(f)
	doc := contract(f)
	token := h.token(tokenOptions{ttl: 1000 * time.Hour})
	h.settings("max_hosts = 10000")
	a := h.enroll("app")
	f.Add(encode(a.body(0, sample(h.clock.Now()))), "")
	f.Add(encode(enrollBody("app")), "")
	f.Add(gzipped(encode(a.body(0))), "gzip")
	f.Add([]byte(`{"protocol_version":1,"sent_at":"0001-01-01T00:00:00Z","samples":[{"ts":"9999-12-31T23:59:59Z"}]}`), "identity")
	f.Fuzz(func(t *testing.T, body []byte, encoding string) {
		if strings.ContainsFunc(encoding, func(r rune) bool { return r < ' ' || r > '~' }) {
			encoding = "br"
		}
		h.clock.Advance(10 * time.Second)
		push := a.send(body, "Content-Encoding", encoding)
		enroll := h.do("POST", "/agent/v1/enroll", token, h.freshIP(), body, "Content-Encoding", encoding)
		for path, r := range map[string]reply{"/agent/v1/push": push, "/agent/v1/enroll": enroll} {
			if r.status >= 500 {
				t.Fatalf("%s: %d %s", path, r.status, r.raw)
			}
			matches(t, doc, path, r)
		}
	})
}
