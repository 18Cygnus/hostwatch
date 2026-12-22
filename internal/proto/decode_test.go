package proto

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"encoding/json/v2"
	"errors"
	"hash/crc32"
	"math/rand/v2"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

func pushJSON(t testing.TB) []byte {
	t.Helper()
	body, err := json.Marshal(validPush())
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func gz(t testing.TB, parts ...[]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	for _, p := range parts {
		w := gzip.NewWriter(&buf)
		if _, err := w.Write(p); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
	}
	return buf.Bytes()
}

func padded(t testing.TB, size int) []byte {
	t.Helper()
	body := pushJSON(t)
	return append(body, bytes.Repeat([]byte(" "), size-len(body))...)
}

func decodePush(body []byte, encoding string) (*PushRequest, error) {
	var req PushRequest
	return &req, Decode(bytes.NewReader(body), encoding, &req)
}

func allocated(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

func bomb(t testing.TB, mebibytes int) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	chunk := make([]byte, 1<<20)
	flush := func() int {
		if _, err := w.Write(chunk); err != nil {
			t.Fatal(err)
		}
		if err := w.Flush(); err != nil {
			t.Fatal(err)
		}
		return buf.Len()
	}
	first, second := flush(), flush()
	out := append(buf.Bytes()[:first:first], bytes.Repeat(buf.Bytes()[first:second], mebibytes-1)...)
	var sum uint32
	for range mebibytes {
		sum = crc32.Update(sum, crc32.IEEETable, chunk)
	}
	out = binary.LittleEndian.AppendUint32(append(out, 0x03, 0x00), sum)
	return binary.LittleEndian.AppendUint32(out, uint32(mebibytes<<20))
}

func TestAC_AGENT_13_BodyLimitAfterDecompression(t *testing.T) {
	exact, over, big := padded(t, MaxBodyBytes), padded(t, MaxBodyBytes+1), padded(t, 300<<10)
	for name, c := range map[string]struct {
		body     []byte
		encoding string
		want     error
	}{
		"exact":         {exact, "", nil},
		"exact gzip":    {gz(t, exact), "gzip", nil},
		"one over":      {over, "", ErrTooLarge},
		"one over gzip": {gz(t, over), "gzip", ErrTooLarge},
		"300 KiB":       {big, "identity", ErrTooLarge},
		"50 MiB bomb":   {bomb(t, 50), "gzip", ErrTooLarge},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := decodePush(c.body, c.encoding); !errors.Is(err, c.want) || (c.want == nil && err != nil) {
				t.Fatalf("got %v, want %v", err, c.want)
			}
		})
	}
}

func TestAC_AGENT_13_RejectionAllocatesUnder2MiB(t *testing.T) {
	const budget = 2 << 20
	member := gz(t, nil)
	for name, body := range map[string][]byte{
		"1 GiB bomb":              bomb(t, 1<<10),
		"endless empty members":   bytes.Repeat(member, 8*MaxBodyBytes/len(member)),
		"members adding to 3 MiB": bytes.Repeat(gz(t, make([]byte, 64<<10)), 48),
	} {
		t.Run(name, func(t *testing.T) {
			var err error
			used := allocated(func() { _, err = decodePush(body, "gzip") })
			if !errors.Is(err, ErrTooLarge) {
				t.Fatalf("got %v, want ErrTooLarge", err)
			}
			if used > budget {
				t.Fatalf("allocated %d bytes, budget %d", used, budget)
			}
			t.Logf("compressed %d bytes, allocated %d bytes", len(body), used)
		})
	}
}

func TestAC_AGENT_13_HugeArraysStayUnder2MiB(t *testing.T) {
	array := func(prefix, element, suffix string) []byte {
		n := (MaxBodyBytes - len(prefix) - len(suffix) - len(element)) / (len(element) + 1)
		return []byte(prefix + strings.Repeat(element+",", n) + element + suffix)
	}
	body := string(pushJSON(t))
	head, _, _ := strings.Cut(body, `"samples":[`)
	for field, plain := range map[string][]byte{
		"samples":          array(head+`"samples":[`, `{}`, `]}`),
		"samples[0].disks": array(head+`"samples":[{"ts":"2026-12-20T14:09:30Z","disks":[`, `{}`, `]}]}`),
		"host.addresses":   array(`{"protocol_version":1,"agent_version":"0.1.0","sent_at":"2026-12-20T14:09:30Z","interval_seconds":15,"samples":[],"host":{"hostname":"a","cores":4,"ram_total_bytes":1,"addresses":[`, `""`, `]}}`),
	} {
		t.Run(field, func(t *testing.T) {
			compressed := gz(t, plain)
			var req *PushRequest
			var err error
			used := allocated(func() { req, err = decodePush(compressed, "gzip") })
			if err != nil {
				t.Fatal(err)
			}
			if used > 2<<20 {
				t.Fatalf("allocated %d bytes for %d compressed", used, len(compressed))
			}
			var v *ValidationError
			if err := req.Validate(); !errors.As(err, &v) || v.Field != field {
				t.Fatalf("got %v, want field %s", err, field)
			}
			t.Logf("compressed %d bytes, allocated %d bytes", len(compressed), used)
		})
	}
}

func TestAC_AGENT_13_MalformedBodies(t *testing.T) {
	body := pushJSON(t)
	compressed := gz(t, body)
	badSum := slices.Clone(compressed)
	badSum[len(badSum)-5] ^= 1
	with := func(old, new string) []byte { return bytes.Replace(body, []byte(old), []byte(new), 1) }
	for name, c := range map[string]struct {
		body     []byte
		encoding string
	}{
		"empty":                    {nil, ""},
		"empty gzip":               {nil, "gzip"},
		"truncated json":           {body[:len(body)-1], ""},
		"truncated gzip":           {compressed[:len(compressed)/2], "gzip"},
		"gzip without trailer":     {compressed[:len(compressed)-8], "gzip"},
		"gzip bad checksum":        {badSum, "gzip"},
		"gzip then garbage":        {append(slices.Clone(compressed), "garbage!!!"...), "gzip"},
		"plain sent as gzip":       {body, "gzip"},
		"unknown encoding":         {body, "br"},
		"stacked encodings":        {gz(t, compressed), "gzip, gzip"},
		"second value":             {append(slices.Clone(body), " {}"...), ""},
		"trailing garbage":         {append(slices.Clone(body), 'x'), ""},
		"two documents in members": {gz(t, body, body), "gzip"},
		"duplicate key":            {with(`{`, `{"protocol_version":1,`), ""},
		"duplicate nested key":     {with(`"cores":4`, `"cores":4,"cores":4`), ""},
		"duplicate unknown key":    {with(`{`, `{"x":1,"x":1,`), ""},
		"invalid utf-8":            {with(`app-jkt-03`, "app\xff"), ""},
		"string for integer":       {with(`"cores":4`, `"cores":"4"`), ""},
		"fraction for integer":     {with(`"cores":4`, `"cores":4.5`), ""},
		"integer overflow":         {with(`"cores":4`, `"cores":1e30`), ""},
		"NaN literal":              {with(`"cores":4`, `"cores":NaN`), ""},
		"float overflow":           {with(`"ts":`, `"cpu_pct":1e400,"ts":`), ""},
		"truncated past the cap":   {[]byte(`{"samples":[` + strings.Repeat(`{},`, 100)), ""},
		"broken element past cap":  {[]byte(`{"samples":[` + strings.Repeat(`{},`, 100) + `{]}`), ""},
		"duplicate key past cap":   {[]byte(`{"samples":[` + strings.Repeat(`{},`, 100) + `{"a":1,"a":1}]}`), ""},
		"bad timestamp":            {with(`"ts":"2026-12-20T14:09:30Z"`, `"ts":"yesterday"`), ""},
		"array body":               {[]byte(`[]`), ""},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := decodePush(c.body, c.encoding); !errors.Is(err, ErrMalformed) || errors.Is(err, ErrTooLarge) {
				t.Fatalf("got %v, want ErrMalformed", err)
			}
		})
	}
}

func TestFR_METRIC_01_AcceptedEncodings(t *testing.T) {
	body := pushJSON(t)
	for name, c := range map[string]struct {
		body     []byte
		encoding string
	}{
		"plain":        {body, ""},
		"identity":     {body, "identity"},
		"gzip":         {gz(t, body), "gzip"},
		"upper case":   {gz(t, body), "GZIP"},
		"chained gzip": {gz(t, body[:10], body[10:]), "gzip"},
		"white space":  {append([]byte(" \n"), append(slices.Clone(body), " \n"...)...), ""},
	} {
		t.Run(name, func(t *testing.T) {
			req, err := decodePush(c.body, c.encoding)
			if err != nil {
				t.Fatal(err)
			}
			if err := req.Validate(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestFR_METRIC_01_ReaderErrorStaysInspectable(t *testing.T) {
	cause := errors.New("connection reset")
	for _, encoding := range []string{"", "gzip"} {
		var req PushRequest
		err := Decode(iotest.ErrReader(cause), encoding, &req)
		if !errors.Is(err, cause) || !errors.Is(err, ErrMalformed) {
			t.Errorf("%q: %v", encoding, err)
		}
	}
}

func TestAC_AGENT_12_OutOfRangeSampleIsRejected(t *testing.T) {
	for field, sample := range map[string]string{
		"samples[1].cpu_pct":             `{"ts":"2026-12-20T14:09:45Z","cpu_pct":120}`,
		"samples[1].mem_available_bytes": `{"ts":"2026-12-20T14:09:45Z","mem_total_bytes":100,"mem_available_bytes":101}`,
	} {
		body := strings.Replace(string(pushJSON(t)), `}]}]}`, `}]},`+sample+`]}`, 1)
		req, err := decodePush([]byte(body), "")
		if err != nil {
			t.Fatal(err)
		}
		var v *ValidationError
		if err := req.Validate(); !errors.As(err, &v) || v.Field != field {
			t.Errorf("got %v, want field %s", err, field)
		}
	}
}

func TestAC_AGENT_14_FortyOneSamplesAreRejected(t *testing.T) {
	for n, ok := range map[int]bool{40: true, 41: false, 42: false} {
		push := validPush()
		push.Samples = slices.Repeat(push.Samples, n)
		body, err := json.Marshal(push)
		if err != nil {
			t.Fatal(err)
		}
		req, err := decodePush(body, "")
		if err != nil {
			t.Fatal(err)
		}
		var v *ValidationError
		err = req.Validate()
		if ok != (err == nil) || !ok && (!errors.As(err, &v) || v.Field != "samples") {
			t.Errorf("%d samples: %v", n, err)
		}
	}
}

func TestAC_AGENT_26_UnknownFieldsAreIgnored(t *testing.T) {
	body := pushJSON(t)
	for _, c := range [][2]string{
		{`{`, `{"new_envelope":{"a":[1,null]},"PROTOCOL_VERSION":9,`},
		{`"host":{`, `"host":{"kernel":"6.8",`},
		{`"ts":`, `"temp_c":41.5,"CPU_PCT":120,"ts":`},
		{`"mount":`, `"fstype":"ext4","mount":`},
	} {
		body = bytes.Replace(body, []byte(c[0]), []byte(c[1]), 1)
	}
	req, err := decodePush(body, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := req.Validate(); err != nil {
		t.Fatal(err)
	}
	if req.Samples[0].CPUPct != nil || req.ProtocolVersion != 1 {
		t.Fatalf("unknown fields were not ignored: %+v", req)
	}
}

func TestAC_AGENT_26_NullAndMissingMeanNoData(t *testing.T) {
	body := string(pushJSON(t))
	for _, c := range [][2]string{
		{`"ts":`, `"cpu_pct":null,"ts":`},
		{`"disks":[{"mount":"/","total_bytes":100,"used_bytes":40}]`, `"disks":null`},
		{`"cores":4`, `"addresses":null,"cores":4`},
	} {
		if !strings.Contains(body, c[0]) {
			t.Fatalf("fixture lacks %s", c[0])
		}
		body = strings.Replace(body, c[0], c[1], 1)
	}
	req, err := decodePush([]byte(body), "")
	if err != nil {
		t.Fatal(err)
	}
	if err := req.Validate(); err != nil {
		t.Fatal(err)
	}
	if req.Samples[0].CPUPct != nil || req.Samples[0].Disks != nil || req.Host.Addresses != nil {
		t.Fatalf("null became data: %+v", req)
	}
}

func TestFR_METRIC_01_OpenAPIExamplesDecodeAndValidate(t *testing.T) {
	doc := loadSpec(t)
	for schema, req := range map[string]interface{ Validate() error }{
		"AgentEnrollRequest": &EnrollRequest{},
		"AgentPushRequest":   &PushRequest{},
	} {
		t.Run(schema, func(t *testing.T) {
			body, err := json.Marshal(doc.Components.Schemas[schema].Value.Example)
			if err != nil {
				t.Fatal(err)
			}
			if err := Decode(strings.NewReader(string(body)), "", req); err != nil {
				t.Fatal(err)
			}
			if err := req.Validate(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestFR_AGENT_09_HintsAndVersionsRoundTrip(t *testing.T) {
	want := PushResponse{ServerTime: now, HostID: "hst_01JFD3X8Q4M2K9Z7V5T1R6N0BC", ClockSkewMS: -360000, TSReplaced: true,
		Hints: Hints{IntervalSeconds: 15, MinAgentVersion: "0.1.0", LatestAgentVersion: "0.2.0", PublicURL: "https://hub.example.net"}}
	body, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	var got PushResponse
	if err := Decode(strings.NewReader(string(body)), "", &got); err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestFR_METRIC_01_HeartbeatEncodesAsEmptyArray(t *testing.T) {
	req := validPush()
	req.Samples = nil
	body, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	var got PushRequest
	if err := Decode(strings.NewReader(string(body)), "", &got); err != nil {
		t.Fatal(err)
	}
	if err := got.Validate(); err != nil {
		t.Fatal(err)
	}
}

func FuzzDecodePush(f *testing.F) {
	body := pushJSON(f)
	f.Add(body, false)
	f.Add(gz(f, body), true)
	f.Add(gz(f, body[:10], body[10:]), true)
	f.Add([]byte(`{"protocol_version":1,"samples":[{"disks":[{}]}]}`), false)
	f.Add([]byte(`{"protocol_version":[]}`), false)
	f.Add([]byte(`{"protocol_version":1,"samples":[`+strings.Repeat(`{},`, MaxSamples+2)+`{}]}`), false)
	f.Fuzz(func(t *testing.T, data []byte, compressed bool) {
		encoding := ""
		if compressed {
			encoding = "gzip"
		}
		req, err := decodePush(data, encoding)
		if err != nil {
			if !errors.Is(err, ErrMalformed) && !errors.Is(err, ErrTooLarge) && !errors.Is(err, ErrUnsupportedProtocol) {
				t.Fatalf("untyped error: %v", err)
			}
			return
		}
		if err := req.Validate(); err != nil {
			var v *ValidationError
			if !errors.Is(err, ErrUnsupportedProtocol) && !errors.As(err, &v) {
				t.Fatalf("untyped error: %v", err)
			}
			return
		}
		out, err := json.Marshal(req)
		if err != nil {
			t.Fatalf("valid request does not encode: %v", err)
		}
		if len(out) > MaxBodyBytes {
			return
		}
		again, err := decodePush(out, "")
		if err != nil {
			t.Fatalf("round trip: %v in %s", err, out)
		}
		if err := again.Validate(); err != nil {
			t.Fatalf("round trip: %v in %s", err, out)
		}
	})
}

func TestFR_METRIC_01_MissingRequiredBytesDifferFromZero(t *testing.T) {
	for field, c := range map[string][2]string{
		"host.ram_total_bytes":           {`"ram_total_bytes":8589934592`, `"ram_total_bytes":0`},
		"samples[0].disks[0].used_bytes": {`"used_bytes":40`, `"used_bytes":0`},
	} {
		for name, replacement := range map[string]string{"missing": `"x":0`, "null": strings.Split(c[1], ":")[0] + `:null`, "zero": c[1]} {
			t.Run(field+" "+name, func(t *testing.T) {
				body := bytes.Replace(pushJSON(t), []byte(c[0]), []byte(replacement), 1)
				req, err := decodePush(body, "")
				if err != nil {
					t.Fatal(err)
				}
				err = req.Validate()
				if name == "zero" {
					if err != nil {
						t.Fatal(err)
					}
					return
				}
				var v *ValidationError
				if !errors.As(err, &v) || v.Field != field {
					t.Fatalf("got %v, want field %s", err, field)
				}
			})
		}
	}
}

func TestAC_AGENT_25_UnsupportedProtocolBeforeShape(t *testing.T) {
	const push = `{"protocol_version":2,"samples":{"cpu":[1,2]}}`
	if err := Decode(strings.NewReader(push), "", &PushRequest{}); !errors.Is(err, ErrUnsupportedProtocol) {
		t.Fatalf("v2 push with samples object: %v", err)
	}
	for name, c := range map[string]struct {
		body string
		want error
	}{
		"v2 other shape":          {`{"protocol_version":2,"host":[]}`, ErrUnsupportedProtocol},
		"version after bad field": {`{"host":[],"protocol_version":2}`, ErrUnsupportedProtocol},
		"version as string":       {`{"protocol_version":"2"}`, ErrUnsupportedProtocol},
		"version missing":         {`{"host":[]}`, ErrUnsupportedProtocol},
		"v1 other shape":          {`{"protocol_version":1,"host":[]}`, ErrMalformed},
		"v2 truncated":            {`{"protocol_version":2,"host":[`, ErrMalformed},
		"v2 duplicate key":        {`{"protocol_version":2,"host":[],"host":[]}`, ErrMalformed},
		"v2 trailing data":        {`{"protocol_version":2,"host":[]} {}`, ErrMalformed},
		"not an object":           {`[{"protocol_version":2}]`, ErrMalformed},
	} {
		t.Run(name, func(t *testing.T) {
			for _, req := range []any{&PushRequest{}, &EnrollRequest{}} {
				err := Decode(strings.NewReader(c.body), "", req)
				if !errors.Is(err, c.want) || errors.Is(err, ErrMalformed) != (c.want == ErrMalformed) {
					t.Errorf("%T: got %v, want %v", req, err, c.want)
				}
			}
		})
	}
}

func TestFR_AGENT_09_BrokenResponseIsNotAProtocolError(t *testing.T) {
	err := Decode(strings.NewReader(`{"accepted":{}}`), "", &PushResponse{})
	if !errors.Is(err, ErrMalformed) || errors.Is(err, ErrUnsupportedProtocol) {
		t.Fatalf("got %v", err)
	}
}

func TestFR_METRIC_01_CompressedLimit(t *testing.T) {
	first, empty := gz(t, pushJSON(t)), gz(t, nil)
	fill := MaxGzipBytes - len(first)
	body := append(first, bytes.Repeat(empty, fill/len(empty)-2)...)
	stream := func(size int) []byte {
		var last bytes.Buffer
		w := gzip.NewWriter(&last)
		w.Extra = make([]byte, size-len(body)-len(empty)-2)
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		return append(slices.Clone(body), last.Bytes()...)
	}
	for size, want := range map[int]error{MaxGzipBytes: nil, MaxGzipBytes + 1: ErrTooLarge} {
		data := stream(size)
		if len(data) != size {
			t.Fatalf("built %d bytes, want %d", len(data), size)
		}
		if _, err := decodePush(data, "gzip"); !errors.Is(err, want) || (want == nil && err != nil) {
			t.Errorf("%d compressed bytes: got %v, want %v", size, err, want)
		}
	}
}

func largestPush() *PushRequest {
	random := rand.New(rand.NewPCG(1, 2))
	big := func() *int64 { return new(random.Int64N(1 << 50)) }
	rate := func() *float64 { return new(random.Float64() * 1e12) }
	mounts := make([]string, MaxDisks)
	for i := range mounts {
		name := []byte("/mnt/")
		for len(name) < 255 {
			name = append(name, byte('a'+random.IntN(26)))
		}
		mounts[i] = string(name)
	}
	push := validPush()
	push.Samples = nil
	for i := range MaxSamples {
		sample := Sample{
			TS: now.Add(time.Duration(i) * time.Second), IntervalSeconds: new(15), CPUPct: new(random.Float64() * 100),
			Load1: rate(), Load5: rate(), Load15: rate(), NetRxBps: rate(), NetTxBps: rate(),
			MemTotalBytes: new(int64(1 << 50)), MemAvailableBytes: big(), SwapTotalBytes: big(), SwapUsedBytes: big(), UptimeSeconds: big(),
		}
		for _, mount := range mounts {
			sample.Disks = append(sample.Disks, Disk{Mount: mount, TotalBytes: 1 << 50, UsedBytes: big(), FreeBytes: big()})
		}
		push.Samples = append(push.Samples, sample)
	}
	return push
}

func TestFR_METRIC_01_LargestPushFits(t *testing.T) {
	body, err := json.Marshal(largestPush())
	if err != nil {
		t.Fatal(err)
	}
	for encoding, sent := range map[string][]byte{"": body, "gzip": gz(t, body)} {
		req, err := decodePush(sent, encoding)
		if err != nil {
			t.Fatalf("%q, %d bytes: %v", encoding, len(sent), err)
		}
		if err := req.Validate(); err != nil {
			t.Fatalf("%q: %v", encoding, err)
		}
		if len(req.Samples) != MaxSamples || len(req.Samples[MaxSamples-1].Disks) != MaxDisks {
			t.Fatalf("%q: samples or disks were dropped", encoding)
		}
		t.Logf("%q: %d bytes", encoding, len(sent))
	}
}
