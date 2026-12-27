package agentapi_test

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	production = "grp_01JFDTESTTESTTESTTESTTEST1"
	other      = "grp_01JFDTESTTESTTESTTESTTEST2"
	tagWeb     = "tag_01JFDTESTTESTTESTTESTTEST1"
)

func (h *hub) groups() {
	h.t.Helper()
	h.exec(h.db.Hostwatch, "INSERT INTO groups (id, name) VALUES (?, 'Production'), (?, 'Staging')", production, other)
	h.exec(h.db.Hostwatch, "INSERT INTO tags (id, name) VALUES (?, 'web')", tagWeb)
}

func TestAC_AGENT_01_FR_AGENT_02_AC_SEC_13_EnrollStoresOnlyTheHashAndTheTokenDefaults(t *testing.T) {
	h := newHub(t)
	h.groups()
	token := h.token(tokenOptions{group: production, tags: `["` + tagWeb + `", "tag_01JFDGONEGONEGONEGONEGONE00"]`})
	body := enrollBody("app-jkt-03")
	body["provider"], body["region"] = "Oracle", "Jakarta"
	res := h.enrollRaw(token, body)
	if res.status != http.StatusCreated {
		t.Fatalf("%d %s", res.status, res.raw)
	}
	secret, id := res.text("agent_secret"), res.text("host_id")
	if !strings.HasPrefix(secret, "hwa_") || len(secret) != 47 || !strings.HasPrefix(id, "hst_") {
		t.Fatalf("secret or id: %s", res.raw)
	}
	if fmt.Sprint(res.body["group"]) != fmt.Sprintf("map[id:%s name:Production]", production) {
		t.Fatalf("group: %v", res.body["group"])
	}
	hints := res.body["hints"].(object)
	if res.text("server_time") != stamp(h.clock.Now()) || hints["interval_seconds"] != 15.0 || hints["min_agent_version"] != "0.1.0-alpha.1" || hints["latest_agent_version"] == "" {
		t.Fatalf("response: %s", res.raw)
	}
	h.want(h.config("SELECT name, group_id, agent_secret_hash, provider, region, os, arch, cores, ram_total_bytes, disk_total_bytes, address, agent_version FROM hosts WHERE id = ?", id),
		strings.Join([]string{"app-jkt-03", production, hash(secret), "Oracle", "Jakarta", "Ubuntu 24.04", "arm64", "4", "8589934592", "85899345920", "203.0.113.17", "0.1.0"}, "|"))
	h.want(h.config("SELECT tag_id FROM host_tags WHERE host_id = ?", id), tagWeb)
	h.want(h.config("SELECT use_count, last_used_at FROM enrollment_tokens"), fmt.Sprintf("1|%d", h.clock.Now().Unix()))
	h.want(h.config("SELECT action, outcome, target_type, target_id, actor_label, ip IS NOT NULL FROM audit_events"), "host.enroll|ok|host|"+id+"|agent:"+id+"|1")
	h.want(h.metrics("SELECT host_id, first_seen_at, last_seen_at FROM host_presence"), fmt.Sprintf("%s|NULL|%d", id, h.clock.Now().Unix()))
	h.want(h.metrics("SELECT kind, host_id, text FROM hub_events"), "host_enrolled|"+id+"|app-jkt-03 enrolled")
	for _, row := range append(h.config("SELECT * FROM hosts"), h.config("SELECT meta_json FROM audit_events")...) {
		if strings.Contains(row, secret) || strings.Contains(row, token) {
			t.Fatalf("a secret is stored in clear: %s", row)
		}
	}
	if logs := h.logs.String(); strings.Contains(logs, secret) || strings.Contains(logs, token) {
		t.Fatal("a secret reached the log")
	}
}

func TestAC_AGENT_02_FR_HOST_03_OneTokenEnrollsTwoHosts(t *testing.T) {
	h := newHub(t)
	token := h.token(tokenOptions{})
	first, second := h.enrollRaw(token, enrollBody("a")), h.enrollRaw(token, enrollBody("b"))
	if first.status != 201 || second.status != 201 || first.text("host_id") == second.text("host_id") {
		t.Fatalf("%s %s", first.raw, second.raw)
	}
	h.want(h.config("SELECT use_count FROM enrollment_tokens"), "2")
}

func TestAC_AGENT_03_AC_SEC_12_DeadTokensCreateNoHost(t *testing.T) {
	h := newHub(t)
	expiring := h.token(tokenOptions{ttl: 15 * time.Minute})
	h.clock.Advance(15 * time.Minute)
	refused(h, h.enrollRaw(expiring, enrollBody("a")), 401, "enrollment_token_expired")
	refused(h, h.enrollRaw(h.token(tokenOptions{revoked: true}), enrollBody("a")), 401, "enrollment_token_revoked")
	refused(h, h.enrollRaw("hwe_TESTTESTTESTunknown", enrollBody("a")), 401, "invalid_credentials")
	refused(h, h.do("POST", "/agent/v1/enroll", "", h.freshIP(), []byte("{")), 401, "invalid_credentials")
	h.want(h.config("SELECT count(*) FROM hosts"), "0")
	h.want(h.config("SELECT action, outcome, json_extract(meta_json, '$.code') FROM audit_events ORDER BY json_extract(meta_json, '$.code'), rowid"),
		"host.enroll_failed|denied|enrollment_token_expired", "host.enroll_failed|denied|enrollment_token_revoked",
		"host.enroll_failed|denied|invalid_credentials", "host.enroll_failed|denied|invalid_credentials")
}

func TestFR_HOST_03_RevocationAppliesToTheNextRequest(t *testing.T) {
	h := newHub(t)
	token := h.token(tokenOptions{})
	if res := h.enrollRaw(token, enrollBody("a")); res.status != 201 {
		t.Fatalf("%s", res.raw)
	}
	h.exec(h.db.Hostwatch, "UPDATE enrollment_tokens SET revoked_at = ?", h.clock.Now().Unix())
	refused(h, h.enrollRaw(token, enrollBody("b")), 401, "enrollment_token_revoked")
}

func TestAC_AGENT_04_FR_HOST_04_NameClashGetsASuffix(t *testing.T) {
	h := newHub(t)
	h.want([]string{h.enroll("app").name, h.enroll("APP").name, h.enroll("app").name}, "app", "app-2", "app-3")
	long := strings.Repeat("a", 80)
	h.want([]string{h.enroll(long).name, h.enroll(long).name}, long[:63], long[:61]+"-2")
	h.want([]string{h.enroll("Web_01.Éxample ?").name}, "web-01.-xample--")
}

func TestFR_HOST_04_GivenNameIsValidated(t *testing.T) {
	h := newHub(t)
	token := h.token(tokenOptions{})
	for _, name := range []string{"Upper", "under_score", "", strings.Repeat("a", 64)} {
		body := enrollBody("app")
		body["name"] = name
		refused(h, h.enrollRaw(token, body), 422, "validation_failed")
	}
	body := enrollBody("app")
	body["name"] = strings.Repeat("a", 63)
	if res := h.enrollRaw(token, body); res.status != 201 {
		t.Fatalf("%s", res.raw)
	}
}

func TestAC_AGENT_05_FR_AGENT_02_GroupByIDOrNameOrTokenDefault(t *testing.T) {
	h := newHub(t)
	h.groups()
	token := h.token(tokenOptions{group: production, tags: `["` + tagWeb + `"]`})
	for _, c := range []struct {
		group any
		want  string
	}{{"sTaGiNg", other}, {other, other}, {"", production}, {nil, production}} {
		body := enrollBody("app")
		body["group"] = c.group
		res := h.enrollRaw(token, body)
		if res.status != 201 || res.body["group"].(object)["id"] != c.want {
			t.Fatalf("group %v: %s", c.group, res.raw)
		}
		h.want(h.config("SELECT tag_id FROM host_tags WHERE host_id = ?", res.text("host_id")), tagWeb)
	}
	body := enrollBody("app")
	body["group"] = "nope"
	refused(h, h.enrollRaw(token, body), 422, "group_not_found")
	h.want(h.config("SELECT count(*) FROM hosts"), "4")
	res := h.enrollRaw(h.token(tokenOptions{}), enrollBody("plain"))
	if res.body["group"].(object)["name"] != "Ungrouped" {
		t.Fatalf("%s", res.raw)
	}
}

func TestAC_AGENT_06_CredentialsDoNotCross(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	token := h.token(tokenOptions{})
	refused(h, h.do("POST", "/agent/v1/push", "", h.freshIP(), encode(a.body(0)), "Authorization", "Basic "+a.secret), 401, "invalid_credentials")
	for _, bearer := range []string{token, "hwt_TESTTESTTESTTEST"} {
		refused(h, h.do("POST", "/agent/v1/push", bearer, h.freshIP(), encode(a.body(0))), 401, "invalid_credentials")
	}
	for _, bearer := range []string{a.secret, "hwt_TESTTESTTESTTEST"} {
		refused(h, h.enrollRaw(bearer, enrollBody("b")), 401, "invalid_credentials")
	}
}

func TestAC_AGENT_33_AC_SEC_12_MaxHosts(t *testing.T) {
	h := newHub(t)
	h.settings("max_hosts = 1")
	h.enroll("a")
	refused(h, h.enrollRaw(h.token(tokenOptions{}), enrollBody("b")), http.StatusConflict, "max_hosts_reached")
	h.want(h.config("SELECT count(*) FROM hosts"), "1")
}

func TestAC_SEC_12_ATokenCannotTouchAnExistingHost(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	before := h.config("SELECT * FROM hosts")
	res := h.enrollRaw(h.token(tokenOptions{}), enrollBody("app"))
	if res.status != 201 || res.text("host_id") == a.id || res.text("agent_secret") == a.secret {
		t.Fatalf("%s", res.raw)
	}
	h.want(h.config("SELECT * FROM hosts WHERE id = ?", a.id), before...)
}

func TestH2_09_ConcurrentEnrollmentsGetUniqueSuffixesAndStayWithinMaxHosts(t *testing.T) {
	h := newHub(t)
	h.settings("max_hosts = 15")
	token := h.token(tokenOptions{})
	statuses := make([]int, 20)
	var wg sync.WaitGroup
	for i := range statuses {
		wg.Go(func() { statuses[i] = h.enrollRaw(token, enrollBody("app")).status })
	}
	wg.Wait()
	slices.Sort(statuses)
	if statuses[14] != 201 || statuses[15] != 409 || statuses[19] != 409 {
		t.Fatalf("statuses: %v", statuses)
	}
	h.want(h.config("SELECT count(*), count(DISTINCT name), max(length(name)) FROM hosts"), "15|15|6")
	h.want(h.config("SELECT use_count FROM enrollment_tokens"), "15")
}

func TestNFR_16_EnrollmentIsLimitedPerIP(t *testing.T) {
	h := newHub(t)
	token := h.token(tokenOptions{})
	var created, limited int
	for range 30 {
		res := h.do("POST", "/agent/v1/enroll", token, "198.51.100.7", encode(enrollBody("app")))
		switch {
		case res.status == 201 && limited == 0:
			created++
		case res.status == 429 && res.header.Get("Retry-After") != "":
			limited++
		}
	}
	if created != 10 || limited != 20 {
		t.Fatalf("created %d limited %d", created, limited)
	}
}

func TestFR_AUTH_09_1_ManyAddressesCannotFillTheAuditWithRefusedEnrollments(t *testing.T) {
	h := newHub(t)
	rows := func() int {
		return len(h.config("SELECT id FROM audit_events WHERE action = 'host.enroll_failed'"))
	}
	fail := func(ip string) {
		refused(h, h.do("POST", "/agent/v1/enroll", "hwe_TESTTESTTESTunknown", ip, nil), 401, "invalid_credentials")
	}
	for range 3 {
		fail(h.freshIP())
	}
	if rows() != 3 {
		t.Fatal("a first refusal from a new address was not recorded: ", rows())
	}
	h.clock.Advance(100 * time.Minute)
	for range 10_000 {
		fail(h.freshIP())
		h.clock.Advance(time.Minute / 10_000)
	}
	if n := rows() - 3; n < 100 || n > 101 {
		t.Fatal("rows written for 10,000 refusals in a minute: ", n)
	}
	fail(h.freshIP())
	before := rows()
	token := h.token(tokenOptions{})
	h.settings("max_hosts = 1")
	h.enroll("app")
	refused(h, h.enrollRaw(token, enrollBody("b")), 409, "max_hosts_reached")
	h.settings("max_hosts = 200")
	unknown := enrollBody("b")
	unknown["group"] = "nope"
	refused(h, h.enrollRaw(token, unknown), 422, "group_not_found")
	if rows() != before {
		t.Fatal("max_hosts and group_not_found are outside the limit: ", rows()-before)
	}
	h.clock.Advance(time.Minute)
	ip := h.freshIP()
	fail(ip)
	fail(ip)
	h.clock.Advance(time.Minute)
	fail(ip)
	if rows() != before+2 {
		t.Fatal("one address is paced to one row a minute and the audit recovers: ", rows()-before)
	}
}
