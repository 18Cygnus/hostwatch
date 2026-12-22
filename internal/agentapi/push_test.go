package agentapi_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func (a *agent) stored() []string {
	return a.h.metrics("SELECT ts, agent_ts FROM host_samples WHERE host_id = ? ORDER BY ts", a.id)
}

func (a *agent) facts() []string {
	return a.h.config("SELECT os, arch, cores, ram_total_bytes, disk_total_bytes, address, agent_version, updated_at FROM hosts WHERE id = ?", a.id)
}

func (a *agent) lastSampleTS() []string {
	return a.h.metrics("SELECT last_sample_ts FROM host_presence WHERE host_id = ?", a.id)
}

func TestFR_METRIC_02_FR_METRIC_05_AValidPushStoresSamplesDisksAndPresence(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	a.ip = "198.51.100.9"
	h.clock.Advance(time.Minute)
	ts := h.clock.Now()
	res := a.accept(0, sample(ts))
	counts(h, res, 1, 0, 0)
	if res.text("host_id") != a.id || res.text("server_time") != stamp(h.clock.Now()) || res.flag("ts_replaced") || res.flag("paused") || res.num("clock_skew_ms") != 0 {
		t.Fatalf("%s", res.raw)
	}
	h.want(h.metrics(`SELECT ts, agent_ts, cpu_pct, load1, mem_total_bytes, mem_available_bytes, net_rx_bps, net_tx_bps, disk_used_pct,
		disk_used_bytes, disk_total_bytes, disk_worst_mount, uptime_seconds FROM host_samples`),
		fmt.Sprintf("%d|%d|42.5|1.5|8589934592|3221225472|18201|9100|75|150|200|/data|%d", ts.Unix(), ts.Unix(), ts.Unix()-1798761600+1_000_000))
	minute := ts.Unix() - ts.Unix()%60
	h.want(h.metrics("SELECT mount, ts, used_bytes, total_bytes FROM host_disks_1m ORDER BY mount"),
		fmt.Sprintf("/|%d|250|1000", minute), fmt.Sprintf("/data|%d|150|200", minute))
	now := h.clock.Now().Unix()
	h.want(h.metrics("SELECT first_seen_at, last_seen_at, last_sample_ts, reported_interval_seconds, last_remote_ip, last_agent_version, last_uptime_seconds, clock_skew_ms, clock_shift_ms FROM host_presence"),
		fmt.Sprintf("%d|%d|%d|15|198.51.100.9|0.1.0|%d|0|NULL", now, now, ts.Unix(), ts.Unix()-1798761600+1_000_000))
}

func TestAC_AGENT_07_FR_METRIC_02_TheSamePushTwiceStoresOneRow(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	s := sample(h.clock.Now())
	counts(h, a.accept(0, s), 1, 0, 0)
	counts(h, a.accept(0, s), 0, 1, 0)
	h.want([]string{a.sampleCount()}, "1")
}

func TestAC_AGENT_08_AHeartbeatAdvancesPresenceOnly(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	h.clock.Advance(time.Hour)
	counts(h, a.accept(0), 0, 0, 0)
	h.want([]string{a.lastSeen()}, fmt.Sprint(h.clock.Now().Unix()))
	h.want([]string{a.sampleCount()}, "0")
	h.want(a.lastSampleTS(), "NULL")
}

func TestAC_AGENT_09_FR_AGENT_12_ASlowClockIsShiftedToHubTime(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	h.clock.Advance(time.Minute)
	agentNow := h.clock.Now().Add(2*time.Second - 6*time.Minute)
	res := a.accept(-6*time.Minute, sample(agentNow))
	if !res.flag("ts_replaced") || res.num("clock_skew_ms") != -360000 {
		t.Fatalf("%s", res.raw)
	}
	h.want(a.stored(), fmt.Sprintf("%d|%d", h.clock.Now().Unix(), agentNow.Unix()))
	h.want(h.metrics("SELECT clock_skew_ms, clock_shift_ms FROM host_presence"), "-360000|-360000")
}

func TestFR_AGENT_12_BufferedSamplesKeepTheirSpacing(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	agentNow := h.clock.Now().Add(2*time.Second - 6*time.Minute)
	var batch []object
	for i := range 8 {
		batch = append(batch, sample(agentNow.Add(time.Duration(i-7)*15*time.Second)))
	}
	counts(h, a.accept(-6*time.Minute, batch...), 8, 0, 0)
	h.want(h.metrics("SELECT count(*), max(ts) - min(ts), max(ts) FROM host_samples"), fmt.Sprintf("8|105|%d", h.clock.Now().Unix()))
}

func TestAC_AGENT_10_AFutureSampleRejectsTheWholeRequest(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	a.accept(0, sample(h.clock.Now()))
	facts, lastSample := a.facts(), a.lastSampleTS()
	h.clock.Advance(time.Minute)
	body := a.body(time.Hour, sample(h.clock.Now()), sample(h.clock.Now().Add(time.Hour)))
	body["host"].(object)["cores"] = 64
	refused(h, a.send(encode(body)), 400, "invalid_timestamp")
	h.want([]string{a.lastSeen()}, fmt.Sprint(h.clock.Now().Unix()))
	h.want(h.metrics("SELECT clock_skew_ms, clock_shift_ms FROM host_presence"), "3600000|NULL")
	h.want(a.facts(), facts...)
	h.want(a.lastSampleTS(), lastSample...)
	h.want([]string{a.sampleCount()}, "1")

	h.clock.Advance(2 * time.Second)
	counts(h, a.accept(0, sample(h.clock.Now().Add(602*time.Second))), 1, 0, 0)
	refused(h, a.push(0, sample(h.clock.Now().Add(603*time.Second))), 400, "invalid_timestamp")
}

func TestAC_AGENT_11_SamplesPastRetentionAreCountedTooOld(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	counts(h, a.accept(0, sample(h.clock.Now().Add(-72*time.Hour)), sample(h.clock.Now())), 1, 0, 1)
	h.want([]string{a.sampleCount()}, "1")
	edge := h.clock.Now().Add(2*time.Second - 48*time.Hour)
	counts(h, a.accept(0, sample(edge), sample(edge.Add(-time.Second))), 1, 0, 1)
}

func gzipped(data []byte) []byte {
	var out bytes.Buffer
	w := gzip.NewWriter(&out)
	w.Write(data)
	w.Close()
	return out.Bytes()
}

func TestAC_AGENT_12_13_14_FR_METRIC_01_05_RejectedBodiesOnlyAdvanceLastSeen(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	a.accept(0, sample(h.clock.Now()))
	facts, lastSample := a.facts(), a.lastSampleTS()

	with := func(change func(body, s object)) []byte {
		s := sample(h.clock.Now())
		body := a.body(0, s)
		body["host"].(object)["cores"] = 64
		change(body, s)
		return encode(body)
	}
	disks := func(n int) (out []object) {
		for i := range n {
			out = append(out, object{"mount": fmt.Sprintf("/%d", i), "total_bytes": 10, "used_bytes": 1})
		}
		return out
	}
	noise := make([]byte, 80<<10)
	for i := range noise {
		noise[i] = byte((i*2654435761)>>7 ^ i*31)
	}
	type rejection struct {
		name     string
		body     func() []byte
		encoding string
		status   int
		code     string
		field    string
	}
	invalid := func(name, field string, change func(body, s object)) rejection {
		return rejection{name, func() []byte { return with(change) }, "", 422, "validation_failed", field}
	}
	cases := []rejection{
		invalid("percent 120", "samples[0].cpu_pct", func(_, s object) { s["cpu_pct"] = 120 }),
		invalid("available above total", "samples[0].mem_available_bytes", func(_, s object) { s["mem_available_bytes"] = 9 << 30 }),
		invalid("41 samples", "samples", func(b, s object) {
			var many []object
			for range 41 {
				many = append(many, s)
			}
			b["samples"] = many
		}),
		invalid("17 mounts", "samples[0].disks", func(_, s object) { s["disks"] = disks(17) }),
		invalid("9 addresses", "host.addresses", func(b, _ object) { b["host"].(object)["addresses"] = make([]string, 9) }),
		invalid("net above 1e12", "samples[0].net_rx_bps", func(_, s object) { s["net_rx_bps"] = 1e12 + 1 }),
		{"300 KiB", func() []byte { return []byte(`{"x":"` + strings.Repeat("a", 300<<10) + `"}`) }, "", 413, "payload_too_large", ""},
		{"gzip bomb", func() []byte { return gzipped(make([]byte, 50<<20)) }, "gzip", 413, "payload_too_large", ""},
		{"gzip above 64 KiB", func() []byte { return gzipped(noise) }, "gzip", 413, "payload_too_large", ""},
		{"protocol 2", func() []byte { return with(func(b, _ object) { b["protocol_version"] = 2 }) }, "", 426, "unsupported_protocol", ""},
		{"protocol 2 with other types", func() []byte { return []byte(`{"protocol_version":2,"samples":"x"}`) }, "", 426, "unsupported_protocol", ""},
		{"broken JSON", func() []byte { return []byte(`{`) }, "", 400, "bad_request", ""},
		{"trailing data", func() []byte { return append(with(func(object, object) {}), '{', '}') }, "", 400, "bad_request", ""},
		{"duplicate key", func() []byte { return []byte(`{"protocol_version":1,"protocol_version":1}`) }, "", 400, "bad_request", ""},
		{"wrong type", func() []byte { return with(func(_, s object) { s["cpu_pct"] = "high" }) }, "", 400, "bad_request", ""},
		{"other encoding", func() []byte { return with(func(object, object) {}) }, "br", 400, "bad_request", ""},
	}
	for _, c := range cases {
		h.clock.Advance(time.Minute)
		res := a.send(c.body(), "Content-Encoding", c.encoding, "Content-Type", "text/plain")
		if res.status != c.status || res.code() != c.code || res.header.Get("Content-Type") != "application/problem+json" || res.text("request_id") == "" {
			t.Fatalf("%s: %d %s", c.name, res.status, res.raw)
		}
		if c.field != "" {
			errs, _ := res.body["errors"].([]any)
			if len(errs) != 1 || errs[0].(object)["field"] != c.field || errs[0].(object)["code"] == "" {
				t.Fatalf("%s: errors %s", c.name, res.raw)
			}
		}
		h.want([]string{a.lastSeen()}, fmt.Sprint(h.clock.Now().Unix()))
		h.want(a.facts(), facts...)
		h.want(a.lastSampleTS(), lastSample...)
		h.want([]string{a.sampleCount()}, "1")
	}
}

func TestAC_AGENT_13_GzipIsAccepted(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	counts(h, a.send(gzipped(encode(a.body(0, sample(h.clock.Now())))), "Content-Encoding", "GZIP"), 1, 0, 0)
}

func TestAC_AGENT_25_FR_AGENT_09_AnUnknownProtocolGets426(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	h.clock.Advance(time.Minute)
	for _, version := range []any{2, 99, 0, nil} {
		body := a.body(0)
		body["protocol_version"] = version
		refused(h, a.send(encode(body)), 426, "unsupported_protocol")
	}
	h.want([]string{a.lastSeen()}, fmt.Sprint(h.clock.Now().Unix()))
	enroll := enrollBody("b")
	enroll["protocol_version"] = 2
	refused(h, h.enrollRaw(h.token(tokenOptions{}), enroll), 426, "unsupported_protocol")
}

func TestFR_AGENT_09_AnOlderAgentIsAccepted(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	body := a.body(0)
	body["agent_version"] = "0.0.1"
	counts(h, a.send(encode(body)), 0, 0, 0)
	h.want(h.config("SELECT agent_version FROM hosts"), "0.0.1")
}

func TestAC_AGENT_26_UnknownFieldsAreIgnored(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	s := sample(h.clock.Now())
	s["gpu"] = 1
	s["disks"].([]object)[0]["inodes"] = 5
	body := a.body(0, s)
	body["future"], body["host"].(object)["kernel"] = object{"a": 1}, "6.1"
	counts(h, a.send(encode(body)), 1, 0, 0)
}

func TestAC_AGENT_29_APausedHostStillStoresSamples(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	h.exec(h.db.Hostwatch, "UPDATE hosts SET paused_at = ?", h.clock.Now().Unix())
	res := a.accept(0, sample(h.clock.Now()))
	counts(h, res, 1, 0, 0)
	if !res.flag("paused") {
		t.Fatalf("%s", res.raw)
	}
}

func TestAC_AGENT_41_EmptyGroupAndArchAndTheSchemaBounds(t *testing.T) {
	h := newHub(t)
	h.groups()
	body := enrollBody(strings.Repeat("h", 253))
	host := body["host"].(object)
	maps.Copy(host, object{"arch": "", "cores": 4096, "os_name": strings.Repeat("o", 100), "ram_total_bytes": 0, "disk_total_bytes": 0, "addresses": []string{strings.Repeat("1", 64)}})
	body["group"], body["provider"], body["region"], body["agent_version"] = "", strings.Repeat("é", 60), strings.Repeat("r", 60), strings.Repeat("v", 64)
	res := h.enrollRaw(h.token(tokenOptions{group: production}), body)
	if res.status != 201 || res.body["group"].(object)["id"] != production {
		t.Fatalf("%s", res.raw)
	}
	h.want(h.config("SELECT arch, ram_total_bytes, disk_total_bytes, cores, length(provider) FROM hosts"), "NULL|NULL|NULL|4096|60")

	a := &agent{h: h, id: res.text("host_id"), secret: res.text("agent_secret"), name: "app"}
	edge := sample(h.clock.Now())
	maps.Copy(edge, object{"cpu_pct": 100, "interval_seconds": 3600, "net_rx_bps": 1e12, "net_tx_bps": 0, "load1": 0,
		"mem_available_bytes": 8 << 30, "disks": []object{{"mount": strings.Repeat("m", 255), "total_bytes": 1, "used_bytes": 1}}})
	push := a.body(0, edge)
	push["interval_seconds"], push["stats"] = 60, object{"buffered_samples": 20, "dropped_samples": 0, "consecutive_failures": 0}
	push["host"].(object)["arch"] = ""
	counts(h, a.send(encode(push)), 1, 0, 0)
	h.want(h.metrics("SELECT disk_used_pct FROM host_samples"), "100")

	bounds := []func(b object){
		func(b object) { b["interval_seconds"] = 61 },
		func(b object) { b["interval_seconds"] = 9 },
		func(b object) { b["agent_version"] = strings.Repeat("v", 65) },
		func(b object) { b["stats"] = object{"buffered_samples": 21} },
		func(b object) { b["host"].(object)["cores"] = 4097 },
		func(b object) { b["host"].(object)["hostname"] = strings.Repeat("h", 254) },
		func(b object) { b["host"].(object)["os_name"] = strings.Repeat("o", 101) },
		func(b object) { b["host"].(object)["addresses"] = []string{strings.Repeat("1", 65)} },
		func(b object) { b["samples"].([]object)[0]["uptime_seconds"] = -1 },
		func(b object) { b["samples"].([]object)[0]["load15"] = -0.5 },
		func(b object) { b["samples"].([]object)[0]["interval_seconds"] = 3601 },
	}
	for i, change := range bounds {
		h.clock.Advance(2 * time.Second)
		body := a.body(0, sample(h.clock.Now()))
		change(body)
		if res := a.send(encode(body)); res.status != 422 || res.code() != "validation_failed" {
			t.Fatalf("bound %d: %s", i, res.raw)
		}
	}
}

func TestAC_AGENT_41_AbsentDataIsNotZeroAndDoesNotEraseFacts(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	bare := object{"ts": stamp(h.clock.Now()), "cpu_pct": nil}
	body := a.body(0, bare)
	body["host"] = object{"hostname": "renamed", "cores": 8, "ram_total_bytes": 0}
	counts(h, a.send(encode(body)), 1, 0, 0)
	h.want(h.metrics("SELECT cpu_pct, load1, mem_total_bytes, net_rx_bps, disk_used_pct, disk_worst_mount, uptime_seconds FROM host_samples"), "NULL|NULL|NULL|NULL|NULL|NULL|NULL")
	h.want(h.config("SELECT name, os, arch, cores, ram_total_bytes, disk_total_bytes, address FROM hosts"), "app|Ubuntu 24.04|arm64|8|8589934592|85899345920|203.0.113.17")
}

func TestFR_HOST_04_TheAdminNameAndAddressWin(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	h.exec(h.db.Hostwatch, "UPDATE hosts SET name = 'renamed', address = 'db.example.net'")
	a.accept(0)
	h.want(h.config("SELECT name, address FROM hosts"), "renamed|db.example.net")
}

func TestAC_AGENT_20_AC_SEC_12_ADeletedHostLooksLikeAnUnknownSecret(t *testing.T) {
	h := newHub(t)
	a, kept := h.enroll("app"), h.enroll("kept")
	a.accept(0, sample(h.clock.Now()))
	h.remove(a.id)
	deleted := a.push(0, sample(h.clock.Now()))
	unknown := h.do("POST", "/agent/v1/push", "hwa_TESTTESTTESTunknown", h.freshIP(), encode(a.body(0)))
	delete(deleted.body, "request_id")
	delete(unknown.body, "request_id")
	if deleted.status != 401 || unknown.status != 401 || fmt.Sprint(deleted.body) != fmt.Sprint(unknown.body) {
		t.Fatalf("%d %s / %d %s", deleted.status, deleted.raw, unknown.status, unknown.raw)
	}
	h.want(h.metrics("SELECT (SELECT count(*) FROM host_samples), (SELECT count(*) FROM host_disks_1m), (SELECT count(*) FROM host_presence)"), "0|0|1")
	h.want(h.config("SELECT id FROM hosts"), kept.id)
	kept.accept(0)
}

func TestAC_AGENT_21_AHubRestoredToAnOlderStateRejectsTheNewerHost(t *testing.T) {
	h := newHub(t)
	old, newer := h.enroll("old"), h.enroll("newer")
	h.exec(h.db.Hostwatch, "DELETE FROM hosts WHERE id = ?", newer.id)
	h.restart()
	old.accept(0)
	refused(h, newer.push(0), 401, "invalid_credentials")
	again := h.enroll("newer")
	if again.id == newer.id {
		t.Fatal("the old host id came back")
	}
	again.accept(0)
}

func TestFR_METRIC_05_AHostWithoutPresenceGetsARowAtStart(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	h.exec(h.db.Metrics, "DELETE FROM host_presence")
	h.clock.Advance(time.Hour)
	h.restart()
	h.want([]string{a.lastSeen()}, fmt.Sprint(h.clock.Now().Unix()))
}

func TestFR_METRIC_05_LastSeenNeverGoesBack(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	h.clock.Advance(time.Hour)
	a.accept(0)
	seen := a.lastSeen()
	if err := <-h.service.Touch(context.Background(), a.id, h.clock.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	h.want([]string{a.lastSeen()}, seen)
}

func TestNFR_18_ResponseHintsFollowTheSettings(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	h.settings("agent_interval_seconds = 60, public_url = 'https://hub.example.net', retention_samples_hours = 6")
	res := a.accept(0, sample(h.clock.Now().Add(-7*time.Hour)))
	hints := res.body["hints"].(object)
	if strconv.Itoa(int(hints["interval_seconds"].(float64))) != "60" || hints["public_url"] != "https://hub.example.net" || res.num("too_old") != 1 {
		t.Fatalf("%s", res.raw)
	}
}

func TestFR_AGENT_12_ACopyThatStoresNothingLeavesTheUptimeAlone(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	before := sample(h.clock.Now())
	a.accept(0, before)
	h.clock.Advance(time.Minute)
	rebooted := sample(h.clock.Now())
	rebooted["uptime_seconds"] = 10
	a.accept(0, rebooted)
	counts(h, a.accept(0, before), 0, 1, 0)
	a.accept(0)
	h.want(h.metrics("SELECT last_uptime_seconds, last_sample_ts - ? FROM host_presence", h.clock.Now().Unix()), "10|-6")
}

func TestFR_HOST_04_AnAddressSetWhileAPushWaitsIsKept(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	h.exec(h.db.Hostwatch, "UPDATE hosts SET address = NULL")
	body := a.body(0, sample(h.clock.Now()))
	body["agent_version"] = "0.2.0"
	release := hold(h.db.Metrics.Writer.Do)
	defer release()
	answer := make(chan reply)
	go func() { answer <- a.send(encode(body)) }()
	time.Sleep(time.Second)
	h.exec(h.db.Hostwatch, "UPDATE hosts SET address = 'db.example.net'")
	release()
	counts(h, <-answer, 1, 0, 0)
	h.want(h.config("SELECT address, agent_version FROM hosts"), "db.example.net|0.2.0")
}

func TestFR_HOST_07_RevokeSweepsEveryMetricsTableOfTheHost(t *testing.T) {
	h := newHub(t)
	a, kept := h.enroll("app"), h.enroll("kept")
	for _, host := range []*agent{a, kept} {
		host.accept(0, sample(h.clock.Now()))
		for _, table := range []string{"host_rollups_1m", "host_rollups_1h"} {
			h.exec(h.db.Metrics, "INSERT INTO "+table+" (host_id, ts, n) VALUES (?, 60, 1)", host.id)
		}
	}
	h.remove(a.id)
	for _, table := range []string{"host_samples", "host_disks_1m", "host_presence", "host_rollups_1m", "host_rollups_1h"} {
		h.want(h.metrics("SELECT DISTINCT host_id FROM "+table), kept.id)
	}
}

func TestAC_SEC_12_AHostMissingFromTheDatabaseIsForgotten(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	h.exec(h.db.Hostwatch, "DELETE FROM hosts")
	refused(h, a.push(0, sample(h.clock.Now())), 401, "invalid_credentials")
	for _, do := range []func(context.Context, func(*sqlitex.Tx) error) error{
		h.db.Hostwatch.Reader.Do, h.db.Hostwatch.Reader.Do, h.db.Metrics.Writer.Do,
	} {
		defer hold(do)()
	}
	refused(h, a.push(0, sample(h.clock.Now())), 401, "invalid_credentials")
}

func TestFR_HOST_04_FactsThatCannotBeWrittenDoNotFailTheStoredPush(t *testing.T) {
	h := newHub(t)
	a := h.enroll("app")
	h.exec(h.db.Hostwatch, "CREATE TRIGGER no_facts BEFORE UPDATE ON hosts BEGIN SELECT RAISE(ABORT, 'no'); END")
	body := a.body(0, sample(h.clock.Now()))
	body["agent_version"] = "0.2.0"
	counts(h, a.send(encode(body)), 1, 0, 0)
	if !strings.Contains(h.logs.String(), "host facts not updated") {
		t.Fatal("the failure was not logged")
	}
}
