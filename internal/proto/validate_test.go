package proto

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
)

var now = time.Date(2026, 12, 20, 14, 9, 30, 0, time.UTC)

func validHost() HostInfo {
	return HostInfo{Hostname: "app-jkt-03", Arch: "arm64", Cores: 4, RAMTotalBytes: new(int64(8 << 30))}
}

func validPush() *PushRequest {
	return &PushRequest{
		ProtocolVersion: 1, AgentVersion: "0.1.0", SentAt: now, IntervalSeconds: 15, Host: validHost(),
		Samples: []Sample{{TS: now, Disks: []Disk{{Mount: "/", TotalBytes: 100, UsedBytes: new(int64(40))}}}},
	}
}

func validEnroll() *EnrollRequest {
	return &EnrollRequest{ProtocolVersion: 1, AgentVersion: "0.1.0", Host: validHost()}
}

type rule[R interface{ Validate() error }] struct {
	field    string
	ok       []func(R)
	rejected []func(R)
}

func codeOnly(req any) bool {
	switch r := req.(type) {
	case *EnrollRequest:
		return r.Name != nil && (*r.Name == "" || strings.Trim(*r.Name, "abcdefghijklmnopqrstuvwxyz0123456789.-") != "")
	case *PushRequest:
		return r.SentAt.IsZero() || r.Samples == nil || slices.ContainsFunc(r.Samples, func(s Sample) bool {
			return s.TS.IsZero() ||
				s.MemTotalBytes != nil && s.MemAvailableBytes != nil && *s.MemAvailableBytes > *s.MemTotalBytes ||
				slices.ContainsFunc(s.Disks, func(d Disk) bool { return d.UsedBytes != nil && *d.UsedBytes > d.TotalBytes })
		})
	}
	return false
}

func agreesWithSchema(t *testing.T, schema *openapi3.Schema, req interface{ Validate() error }) {
	t.Helper()
	body, err := json.Marshal(req)
	if err != nil || bytes.Contains(body, []byte(`\u0000`)) || codeOnly(req) {
		return
	}
	var value any
	if err := json.Unmarshal(body, &value); err != nil {
		t.Fatal(err)
	}
	code, contract := req.Validate(), schema.VisitJSON(value)
	if (code == nil) != (contract == nil) {
		t.Errorf("Validate %v, openapi %.200v", code, contract)
	}
}

func checkRules[R interface{ Validate() error }](t *testing.T, component string, valid func() R, rules []rule[R]) {
	t.Helper()
	schema := loadSpec(t).Components.Schemas[component].Value
	for _, r := range rules {
		t.Run(r.field, func(t *testing.T) {
			for i, set := range r.ok {
				req := valid()
				set(req)
				agreesWithSchema(t, schema, req)
				if err := req.Validate(); err != nil {
					t.Errorf("accepted case %d: %v", i, err)
				}
			}
			for i, set := range r.rejected {
				req := valid()
				set(req)
				agreesWithSchema(t, schema, req)
				var v *ValidationError
				if err := req.Validate(); !errors.As(err, &v) {
					t.Errorf("rejected case %d: got %v, want *ValidationError", i, err)
				} else if v.Field != r.field {
					t.Errorf("rejected case %d: field %q, want %q", i, v.Field, r.field)
				}
			}
		})
	}
}

func set[R, T any](apply func(R, T), values ...T) (out []func(R)) {
	for _, v := range values {
		out = append(out, func(r R) { apply(r, v) })
	}
	return out
}

func text(n int) string { return strings.Repeat("é", n) }

func hostRules[R interface{ Validate() error }](host func(R) *HostInfo) []rule[R] {
	str := func(apply func(*HostInfo, string), values ...string) []func(R) {
		return set(func(r R, v string) { apply(host(r), v) }, values...)
	}
	num := func(apply func(*HostInfo, *int64), values ...*int64) []func(R) {
		return set(func(r R, v *int64) { apply(host(r), v) }, values...)
	}
	cores := func(values ...int) []func(R) { return set(func(r R, v int) { host(r).Cores = v }, values...) }
	addresses := func(values ...[]string) []func(R) {
		return set(func(r R, v []string) { host(r).Addresses = v }, values...)
	}
	hostname := func(h *HostInfo, v string) { h.Hostname = v }
	osName := func(h *HostInfo, v string) { h.OSName = &v }
	arch := func(h *HostInfo, v string) { h.Arch = v }
	ram := func(h *HostInfo, v *int64) { h.RAMTotalBytes = v }
	disk := func(h *HostInfo, v *int64) { h.DiskTotalBytes = v }
	return []rule[R]{
		{"host.hostname", str(hostname, "a", text(253)), str(hostname, "", text(254), "a\x00")},
		{"host.os_name", str(osName, "", text(100)), str(osName, text(101), "\x00")},
		{"host.arch", str(arch, "", "amd64", "arm64", "armv7", "other"), str(arch, "x86_64")},
		{"host.cores", cores(1, 4096), cores(0, -1, 4097)},
		{"host.ram_total_bytes", num(ram, new(int64(0))), num(ram, nil, new(int64(-1)))},
		{"host.disk_total_bytes", num(disk, nil, new(int64(0))), num(disk, new(int64(-1)))},
		{"host.addresses", addresses(nil, slices.Repeat([]string{"203.0.113.17"}, 8)), addresses(slices.Repeat([]string{"203.0.113.17"}, 9))},
		{"host.addresses[1]", addresses([]string{"::1", text(64)}), addresses([]string{"::1", text(65)}, []string{"::1", "\x00"})},
	}
}

func nullable[T int | int64 | float64](field string, apply func(*Sample, *T), ok, rejected []T) rule[*PushRequest] {
	ptrs := func(values []T) (out []func(*PushRequest)) {
		for _, v := range values {
			out = append(out, func(r *PushRequest) { apply(&r.Samples[0], &v) })
		}
		return out
	}
	return rule[*PushRequest]{"samples[0]." + field, append(ptrs(ok), func(r *PushRequest) { apply(&r.Samples[0], nil) }), ptrs(rejected)}
}

func TestFR_METRIC_01_PushLimits(t *testing.T) {
	nan, inf := math.NaN(), math.Inf(1)
	badFloats := []float64{-0.1, nan, inf, -inf}
	ints := []int64{0, math.MaxInt64}
	floats := []float64{0, math.MaxFloat64}
	neg := []int64{-1}
	rates, badRates := []float64{0, 1e12}, append([]float64{1e12 + 1}, badFloats...)
	sample := func(r *PushRequest) *Sample { return &r.Samples[0] }
	disk := func(r *PushRequest) *Disk { return &r.Samples[0].Disks[0] }
	samples := func(n ...int) []func(*PushRequest) {
		return set(func(r *PushRequest, n int) { r.Samples = slices.Repeat(r.Samples, n) }, n...)
	}
	disks := func(n ...int) []func(*PushRequest) {
		return set(func(r *PushRequest, n int) { sample(r).Disks = slices.Repeat(sample(r).Disks, n) }, n...)
	}
	interval := func(values ...int) []func(*PushRequest) {
		return set(func(r *PushRequest, v int) { r.IntervalSeconds = v }, values...)
	}
	version := func(values ...string) []func(*PushRequest) {
		return set(func(r *PushRequest, v string) { r.AgentVersion = v }, values...)
	}
	stamp := func(apply func(*PushRequest, time.Time), values ...time.Time) []func(*PushRequest) {
		return set(apply, values...)
	}
	sentAt := func(r *PushRequest, v time.Time) { r.SentAt = v }
	ts := func(r *PushRequest, v time.Time) { sample(r).TS = v }
	mount := func(values ...string) []func(*PushRequest) {
		return set(func(r *PushRequest, v string) { disk(r).Mount = v }, values...)
	}
	total := func(values ...int64) []func(*PushRequest) {
		return set(func(r *PushRequest, v int64) { disk(r).TotalBytes, disk(r).UsedBytes = v, new(int64(0)) }, values...)
	}
	used := func(values ...*int64) []func(*PushRequest) {
		return set(func(r *PushRequest, v *int64) { disk(r).UsedBytes = v }, values...)
	}
	free := func(values ...*int64) []func(*PushRequest) {
		return set(func(r *PushRequest, v *int64) { disk(r).FreeBytes = v }, values...)
	}
	stats := func(apply func(*Stats, int), values ...int) []func(*PushRequest) {
		return set(func(r *PushRequest, v int) { apply(&r.Stats, v) }, values...)
	}
	buffered := func(s *Stats, v int) { s.BufferedSamples = v }
	dropped := func(s *Stats, v int) { s.DroppedSamples = v }
	failures := func(s *Stats, v int) { s.ConsecutiveFailures = v }

	rules := []rule[*PushRequest]{
		{"agent_version", version("1", "0.1.0", text(64)), version("", text(65), "\x00")},
		{"sent_at", stamp(sentAt, now), stamp(sentAt, time.Time{})},
		{"interval_seconds", interval(10, 60), interval(0, 9, 61)},
		{"stats.buffered_samples", stats(buffered, 0, 20), stats(buffered, -1, 21)},
		{"stats.dropped_samples", stats(dropped, 0, math.MaxInt), stats(dropped, -1)},
		{"stats.consecutive_failures", stats(failures, 0, math.MaxInt), stats(failures, -1)},
		{"samples", append(samples(0, 1, 40), func(r *PushRequest) { r.Samples = []Sample{} }), append(samples(41), func(r *PushRequest) { r.Samples = nil })},
		{"samples[0].ts", stamp(ts, now), stamp(ts, time.Time{})},
		nullable("interval_seconds", func(s *Sample, v *int) { s.IntervalSeconds = v }, []int{1, 3600}, []int{0, 3601}),
		nullable("cpu_pct", func(s *Sample, v *float64) { s.CPUPct = v }, []float64{0, 100}, []float64{-0.1, 100.1, 120, nan, inf, -inf}),
		nullable("load1", func(s *Sample, v *float64) { s.Load1 = v }, floats, badFloats),
		nullable("load5", func(s *Sample, v *float64) { s.Load5 = v }, floats, badFloats),
		nullable("load15", func(s *Sample, v *float64) { s.Load15 = v }, floats, badFloats),
		nullable("net_rx_bps", func(s *Sample, v *float64) { s.NetRxBps = v }, rates, badRates),
		nullable("net_tx_bps", func(s *Sample, v *float64) { s.NetTxBps = v }, rates, badRates),
		nullable("mem_total_bytes", func(s *Sample, v *int64) { s.MemTotalBytes = v }, ints, neg),
		nullable("mem_available_bytes", func(s *Sample, v *int64) { s.MemAvailableBytes = v }, ints, neg),
		nullable("swap_total_bytes", func(s *Sample, v *int64) { s.SwapTotalBytes = v }, ints, neg),
		nullable("swap_used_bytes", func(s *Sample, v *int64) { s.SwapUsedBytes = v }, ints, neg),
		nullable("uptime_seconds", func(s *Sample, v *int64) { s.UptimeSeconds = v }, ints, neg),
		nullable("mem_available_bytes", func(s *Sample, v *int64) { s.MemTotalBytes, s.MemAvailableBytes = new(int64(100)), v }, []int64{100}, []int64{101}),
		{"samples[0].disks", disks(0, 16), disks(17)},
		{"samples[0].disks[0].mount", mount("/", text(255)), mount("", text(256), "/\x00")},
		{"samples[0].disks[0].total_bytes", total(1), total(0, -1)},
		{"samples[0].disks[0].used_bytes", used(new(int64(0)), new(int64(100))), used(nil, new(int64(-1)), new(int64(101)))},
		{"samples[0].disks[0].free_bytes", free(nil, new(int64(0))), free(new(int64(-1)))},
	}
	rules = append(rules, hostRules(func(r *PushRequest) *HostInfo { return &r.Host })...)
	checkRules(t, "AgentPushRequest", validPush, rules)
}

func TestFR_METRIC_01_ErrorCodes(t *testing.T) {
	for name, c := range map[string]struct {
		set         func(*PushRequest)
		field, code string
	}{
		"empty string":   {func(r *PushRequest) { r.AgentVersion = "" }, "agent_version", "required"},
		"zero time":      {func(r *PushRequest) { r.SentAt = time.Time{} }, "sent_at", "required"},
		"nil array":      {func(r *PushRequest) { r.Samples = nil }, "samples", "required"},
		"nil pointer":    {func(r *PushRequest) { r.Host.RAMTotalBytes = nil }, "host.ram_total_bytes", "required"},
		"nil used":       {func(r *PushRequest) { r.Samples[0].Disks[0].UsedBytes = nil }, "samples[0].disks[0].used_bytes", "required"},
		"number":         {func(r *PushRequest) { r.IntervalSeconds = 9 }, "interval_seconds", "out_of_range"},
		"cross field":    {func(r *PushRequest) { r.Samples[0].Disks[0].UsedBytes = new(int64(101)) }, "samples[0].disks[0].used_bytes", "out_of_range"},
		"long string":    {func(r *PushRequest) { r.Host.Hostname = text(254) }, "host.hostname", "too_long"},
		"too many items": {func(r *PushRequest) { r.Samples = slices.Repeat(r.Samples, 41) }, "samples", "too_long"},
		"too many addrs": {func(r *PushRequest) { r.Host.Addresses = make([]string, 9) }, "host.addresses", "too_long"},
		"unknown choice": {func(r *PushRequest) { r.Host.Arch = "x86_64" }, "host.arch", "invalid_format"},
		"NUL character":  {func(r *PushRequest) { r.Samples[0].Disks[0].Mount = "/\x00" }, "samples[0].disks[0].mount", "invalid_format"},
	} {
		t.Run(name, func(t *testing.T) {
			req := validPush()
			c.set(req)
			var v *ValidationError
			if err := req.Validate(); !errors.As(err, &v) || v.Field != c.field || v.Code != c.code {
				t.Fatalf("got %+v, want %s %s", err, c.field, c.code)
			}
		})
	}
	for value, code := range map[string]string{"": "invalid_format", "App": "invalid_format", strings.Repeat("a", 64): "too_long"} {
		req := validEnroll()
		req.Name = &value
		var v *ValidationError
		if err := req.Validate(); !errors.As(err, &v) || v.Code != code {
			t.Errorf("name %q: got %+v, want %s", value, err, code)
		}
	}
}

func TestFR_METRIC_01_ErrorNamesTheSampleAndDisk(t *testing.T) {
	req := validPush()
	req.Samples = slices.Repeat(req.Samples, 3)
	req.Samples[2].Disks = []Disk{req.Samples[0].Disks[0], {Mount: "/data", TotalBytes: 1}}
	err := req.Validate()
	if want := "samples[2].disks[1].used_bytes: "; err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Fatalf("got %v, want prefix %q", err, want)
	}
}

func TestFR_METRIC_01_EnrollLimits(t *testing.T) {
	str := func(apply func(*EnrollRequest, *string), values ...string) (out []func(*EnrollRequest)) {
		out = append(out, func(r *EnrollRequest) { apply(r, nil) })
		for _, v := range values {
			out = append(out, func(r *EnrollRequest) { apply(r, &v) })
		}
		return out
	}
	bad := func(apply func(*EnrollRequest, *string), values ...string) []func(*EnrollRequest) {
		return str(apply, values...)[1:]
	}
	name := func(r *EnrollRequest, v *string) { r.Name = v }
	group := func(r *EnrollRequest, v *string) { r.Group = v }
	provider := func(r *EnrollRequest, v *string) { r.Provider = v }
	region := func(r *EnrollRequest, v *string) { r.Region = v }
	version := func(values ...string) []func(*EnrollRequest) {
		return set(func(r *EnrollRequest, v string) { r.AgentVersion = v }, values...)
	}
	rules := []rule[*EnrollRequest]{
		{"agent_version", version("1", "0.1.0", text(64)), version("", text(65), "\x00")},
		{"name", str(name, "a", "app-2.example", strings.Repeat("a", 63)), bad(name, "", strings.Repeat("a", 64), "App", "a_b", "a b", "é")},
		{"group", str(group, "", text(60)), bad(group, text(61), "\x00")},
		{"provider", str(provider, "", text(60)), bad(provider, text(61), "\x00")},
		{"region", str(region, "", text(60)), bad(region, text(61), "\x00")},
	}
	rules = append(rules, hostRules(func(r *EnrollRequest) *HostInfo { return &r.Host })...)
	checkRules(t, "AgentEnrollRequest", validEnroll, rules)
}

func TestFR_AGENT_09_UnsupportedProtocol(t *testing.T) {
	for _, v := range []int{0, -1, 2} {
		push, enroll := validPush(), validEnroll()
		push.ProtocolVersion, enroll.ProtocolVersion = v, v
		push.Samples, enroll.AgentVersion = nil, ""
		for _, req := range []interface{ Validate() error }{push, enroll} {
			if err := req.Validate(); !errors.Is(err, ErrUnsupportedProtocol) {
				t.Errorf("%T version %d: %v", req, v, err)
			}
		}
	}
}

func TestFR_AGENT_12_SentAtMayCarryMilliseconds(t *testing.T) {
	var r PushRequest
	body := `{"protocol_version":1,"agent_version":"0.1.0","sent_at":"2027-01-01T00:00:00.123Z","interval_seconds":15,` +
		`"host":{"hostname":"app","cores":1,"ram_total_bytes":1},"samples":[]}`
	if err := Decode(strings.NewReader(body), "", &r); err != nil {
		t.Fatal(err)
	}
	if err := r.Validate(); err != nil || r.SentAt.Nanosecond() != 123000000 {
		t.Fatal(r.SentAt, err)
	}
}
