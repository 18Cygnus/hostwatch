package agentapi_test

import (
	"io"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync"
	"testing"
	"time"
)

const proposed = "hwa_TESTTESTTESTTESTTESTTESTTESTTESTTESTTESTTES"

func proposing(name, secret string) object {
	body := enrollBody(name)
	body["agent_secret"] = secret
	return body
}

func (h *hub) everything() []string {
	h.t.Helper()
	var rows []string
	for _, table := range []string{"hosts", "host_tags", "enrollment_tokens", "audit_events"} {
		rows = append(rows, h.config("SELECT * FROM "+table+" ORDER BY 1, 2")...)
	}
	for _, table := range []string{"hub_events", "host_presence"} {
		rows = append(rows, h.metrics("SELECT * FROM "+table+" ORDER BY 1")...)
	}
	return rows
}

func (h *hub) same(res reply, first reply) {
	h.t.Helper()
	if res.status != http.StatusCreated {
		h.t.Fatalf("%d %s", res.status, res.raw)
	}
	for _, field := range []string{"host_id", "name", "agent_secret", "hub_public_url"} {
		if res.text(field) != first.text(field) {
			h.t.Fatalf("%s: %s, first answer %s", field, res.raw, first.raw)
		}
	}
	h.want([]string{string(encode(res.body["group"])), string(encode(res.body["hints"]))},
		string(encode(first.body["group"])), string(encode(first.body["hints"])))
}

func (h *hub) pushes(secret, name, id string) {
	h.t.Helper()
	a := &agent{h: h, id: id, secret: secret, name: name, ip: h.freshIP()}
	res := a.send(encode(a.body(0, sample(h.clock.Now()))))
	if res.status != http.StatusOK || res.text("host_id") != id {
		h.t.Fatalf("push: %d %s", res.status, res.raw)
	}
	h.clock.Advance(15 * time.Second)
}

func TestFR_AGENT_02_E1_01_ARepeatedEnrollmentReturnsTheSameHostAndChangesNothing(t *testing.T) {
	h := newHub(t)
	h.groups()
	h.settings("public_url = 'https://hub.example.test'")
	token := h.token(tokenOptions{group: production, tags: `["` + tagWeb + `"]`})
	first := h.enrollRaw(token, proposing("app", proposed))
	if first.status != 201 || first.text("agent_secret") != proposed || first.text("name") != "app" {
		t.Fatalf("%d %s", first.status, first.raw)
	}
	before := h.everything()
	h.clock.Advance(time.Minute)
	again := proposing("renamed", proposed)
	again["group"], again["provider"], again["agent_version"] = "Staging", "Hetzner", "9.9.9"
	res := h.enrollRaw(token, again)
	h.same(res, first)
	if res.text("server_time") != stamp(h.clock.Now()) {
		t.Fatalf("%s", res.raw)
	}
	h.want(h.everything(), before...)
	release := hold(h.db.Metrics.Writer.Do)
	h.same(h.enrollRaw(token, again), first)
	release()
	h.want(h.config("SELECT count(*), max(use_count) FROM hosts, enrollment_tokens"), "1|1")
	h.pushes(proposed, "app", first.text("host_id"))
	if logs := h.logs.String(); strings.Contains(logs, proposed) {
		t.Fatal("the secret reached the log")
	}
	for _, row := range h.everything() {
		if strings.Contains(row, proposed) {
			t.Fatal("the secret is stored in clear: ", row)
		}
	}
}

func TestFR_AGENT_02_E1_03_ALateFirstRequestLeavesTheSecretWorking(t *testing.T) {
	h := newHub(t)
	token := h.token(tokenOptions{})
	second := h.enrollRaw(token, proposing("app", proposed))
	h.pushes(proposed, "app", second.text("host_id"))
	late := h.enrollRaw(token, proposing("app", proposed))
	h.same(late, second)
	h.pushes(proposed, "app", second.text("host_id"))
	h.restart()
	h.same(h.enrollRaw(token, proposing("app", proposed)), second)
	h.pushes(proposed, "app", second.text("host_id"))
	h.want(h.config("SELECT count(*) FROM hosts"), "1")
}

func TestFR_AGENT_02_E1_04_TwentyRequestsAtOnceMakeOneHost(t *testing.T) {
	h := newHub(t)
	h.settings("max_hosts = 1")
	token := h.token(tokenOptions{})
	answers := make([]reply, 20)
	var wg sync.WaitGroup
	for i := range answers {
		wg.Go(func() { answers[i] = h.enrollRaw(token, proposing("app", proposed)) })
	}
	wg.Wait()
	for _, res := range answers {
		h.same(res, answers[0])
	}
	h.want(h.config("SELECT count(*), max(name), max(use_count) FROM hosts, enrollment_tokens"), "1|app|1")
	h.want(h.config("SELECT count(*) FROM audit_events"), "1")
	h.want(h.metrics("SELECT count(*) FROM hub_events"), "1")
	h.want(h.metrics("SELECT count(*) FROM host_presence"), "1")
	h.pushes(proposed, "app", answers[0].text("host_id"))
}

func TestFR_AGENT_02_FR_HOST_03_E1_05_TheTokenIsCheckedBeforeTheSecret(t *testing.T) {
	h := newHub(t)
	h.groups()
	token := h.token(tokenOptions{group: production})
	first := h.enrollRaw(token, proposing("app", proposed))
	for code, dead := range map[string]string{
		"enrollment_token_expired": h.token(tokenOptions{ttl: -time.Second}),
		"enrollment_token_revoked": h.token(tokenOptions{revoked: true}),
		"invalid_credentials":      "hwe_TESTTESTTESTunknown",
	} {
		res := h.enrollRaw(dead, proposing("app", proposed))
		refused(h, res, 401, code)
		if strings.Contains(string(res.raw), first.text("host_id")) {
			t.Fatalf("%s", res.raw)
		}
	}

	other := h.token(tokenOptions{group: "grp_01JFDTESTTESTTESTTESTTEST2", tags: `["` + tagWeb + `"]`})
	h.same(h.enrollRaw(other, proposing("app", proposed)), first)
	h.want(h.config("SELECT use_count, last_used_at FROM enrollment_tokens WHERE token_hash = ?", hash(other)), "0|NULL")
	h.want(h.config("SELECT count(*) FROM host_tags"), "0")

	h.settings("max_hosts = 1")
	gone := proposing("app", proposed)
	gone["group"] = "nope"
	h.same(h.enrollRaw(token, gone), first)
	refused(h, h.enrollRaw(token, proposing("b", "hwa_OTHEROTHEROTHEROTHEROTHEROTHEROTHEROTHEROTH")), 409, "max_hosts_reached")
	h.want(h.config("SELECT count(*) FROM hosts"), "1")
}

func TestFR_AGENT_02_AC_SEC_12_E1_06_AMisshapenSecretIsRefusedAndNeverRepeated(t *testing.T) {
	h := newHub(t)
	token := h.token(tokenOptions{})
	body := func(secret any) object {
		b := enrollBody("app")
		b["agent_secret"] = secret
		return b
	}
	tail := proposed[4:]
	for _, secret := range []any{
		nil, "", "hwa_", proposed[:46], proposed + "A", "hwt_" + tail, "HWA_" + tail, tail + "AAAA", " " + proposed, proposed + "\n",
		"hwa_" + tail[:42] + "=", "hwa_" + tail[:42] + "+", "hwa_" + tail[:42] + "/", "hwa_" + tail[:42] + "\x00", "hwa_" + tail[:41] + "é",
		"hwa_" + strings.Repeat("A", 100_000),
	} {
		res := h.enrollRaw(token, body(secret))
		refused(h, res, 422, "validation_failed")
		if text, _ := secret.(string); text != "" && strings.Contains(string(res.raw), strings.TrimSpace(text)) {
			t.Fatalf("the answer repeats the value: %s", res.raw)
		}
	}
	for _, secret := range []any{5, true, []string{proposed}, object{"value": proposed}} {
		res := h.enrollRaw(token, body(secret))
		refused(h, res, 400, "bad_request")
		if strings.Contains(string(res.raw), tail) {
			t.Fatalf("the answer repeats the value: %s", res.raw)
		}
	}
	h.want(h.config("SELECT count(*) FROM hosts"), "0")
	h.want(h.config("SELECT count(*) FROM audit_events"), "0")
	h.want(h.metrics("SELECT count(*) FROM hub_events"), "0")
	if logs := h.logs.String(); strings.Contains(logs, tail[:20]) {
		t.Fatal("a proposed secret reached the log")
	}
}

func TestFR_AGENT_02_FR_HOST_07_E1_08_ADeletedHostComesBackAsANewOne(t *testing.T) {
	h := newHub(t)
	token := h.token(tokenOptions{})
	first := h.enrollRaw(token, proposing("app", proposed))
	h.pushes(proposed, "app", first.text("host_id"))
	h.remove(first.text("host_id"))
	second := h.enrollRaw(token, proposing("app", proposed))
	if second.status != 201 || second.text("host_id") == first.text("host_id") || second.text("name") != "app" {
		t.Fatalf("%d %s", second.status, second.raw)
	}
	h.want(h.metrics("SELECT count(*) FROM host_samples"), "0")
	h.want(h.config("SELECT use_count FROM enrollment_tokens"), "2")
	h.pushes(proposed, "app", second.text("host_id"))
}

func TestFR_AGENT_02_E1_07_AnAgentWithoutTheFieldStillGetsASecretOfItsOwn(t *testing.T) {
	h := newHub(t)
	token := h.token(tokenOptions{})
	first, second := h.enrollRaw(token, enrollBody("app")), h.enrollRaw(token, enrollBody("app"))
	if first.status != 201 || second.status != 201 || first.text("host_id") == second.text("host_id") ||
		first.text("agent_secret") == second.text("agent_secret") || len(first.text("agent_secret")) != len(proposed) {
		t.Fatalf("%s %s", first.raw, second.raw)
	}
}

func TestFR_AGENT_02_FR_HOST_03_E1_05_ATokenRevokedWhileTheBodyIsOnItsWayReturnsNoHost(t *testing.T) {
	h := newHub(t)
	token := h.token(tokenOptions{})
	h.enrollRaw(token, proposing("app", proposed))
	reader, writer := io.Pipe()
	req, err := http.NewRequest("POST", h.server.URL+"/agent/v1/enroll", reader)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Forwarded-For", h.freshIP())
	req.Header.Set("Expect", "100-continue")
	reading := make(chan struct{})
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{Got100Continue: func() { close(reading) }}))
	status := make(chan int, 1)
	go func() {
		res, err := h.server.Client().Do(req)
		if err != nil {
			t.Error(err)
			status <- 0
			return
		}
		res.Body.Close()
		status <- res.StatusCode
	}()
	body := encode(proposing("app", proposed))
	if _, err := writer.Write(body[:1]); err != nil {
		t.Fatal(err)
	}
	<-reading
	h.exec(h.db.Hostwatch, "UPDATE enrollment_tokens SET revoked_at = ?", h.clock.Now().Unix())
	writer.Write(body[1:])
	writer.Close()
	if got := <-status; got != http.StatusUnauthorized {
		t.Fatal(got)
	}
}
