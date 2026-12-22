package agentapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/agent/client"
	"github.com/18cygnus/hostwatch/internal/proto"
)

func (a *agent) backlog() proto.PushRequest {
	now := a.h.clock.Now()
	ram, cpu, load, total, rate := int64(8<<30), 37.25, 1.75, int64(80<<30), 18200.5
	request := proto.PushRequest{ProtocolVersion: 1, AgentVersion: "0.1.0", SentAt: now, IntervalSeconds: 15,
		Host: proto.HostInfo{Hostname: a.name, Arch: "arm64", Cores: 4, RAMTotalBytes: &ram}}
	for i := range client.Capacity {
		uptime := int64(1_000_000 + i*15)
		sample := proto.Sample{TS: now.Add(time.Duration(i-client.Capacity+1) * 15 * time.Second), CPUPct: &cpu, Load1: &load, Load5: &load, Load15: &load,
			MemTotalBytes: &ram, MemAvailableBytes: &total, SwapTotalBytes: &ram, SwapUsedBytes: &ram, NetRxBps: &rate, NetTxBps: &rate, UptimeSeconds: &uptime}
		sample.MemAvailableBytes = &ram
		for d := range 5 {
			used := int64(40<<30 + d*i)
			sample.Disks = append(sample.Disks, proto.Disk{Mount: fmt.Sprintf("/mnt/volume-%d", d), TotalBytes: total, UsedBytes: &used, FreeBytes: &used})
		}
		request.Samples = append(request.Samples, sample)
	}
	return request
}

func TestH2_07_FR_AGENT_05_ThirtyAgentsReturningAfterFiveMinutesAreStoredWithinTwoSends(t *testing.T) {
	for name, send := range map[string]func(*agent, proto.PushRequest) bool{
		"the hostwatch agent": func(a *agent, request proto.PushRequest) bool {
			c, err := client.New(a.h.server.URL, true)
			if err != nil {
				a.h.t.Error(err)
				return false
			}
			out := c.Push(context.Background(), a.secret, a.id, request)
			return out.Kind == client.Acked && out.Response.Accepted == client.Capacity
		},
		"uncompressed, above the 16 KiB threshold": func(a *agent, request proto.PushRequest) bool {
			var body object
			if err := json.Unmarshal(encode(request), &body); err != nil {
				a.h.t.Error(err)
			}
			body["pad"] = strings.Repeat("a", 16<<10)
			return a.send(encode(body)).num("accepted") == client.Capacity
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHub(t)
			var waiting []*agent
			for i := range 30 {
				waiting = append(waiting, h.enroll(fmt.Sprintf("app%d", i)))
			}
			h.clock.Advance(5 * time.Minute)
			for range 2 {
				var mu sync.Mutex
				var turnedAway []*agent
				var wg sync.WaitGroup
				for _, a := range waiting {
					request := a.backlog()
					wg.Go(func() {
						if !send(a, request) {
							mu.Lock()
							defer mu.Unlock()
							turnedAway = append(turnedAway, a)
						}
					})
				}
				wg.Wait()
				waiting = turnedAway
				h.clock.Advance(5 * time.Second)
			}
			if len(waiting) != 0 {
				t.Fatalf("%d agents still have their samples", len(waiting))
			}
			h.want(h.metrics("SELECT count(*), count(DISTINCT host_id) FROM host_samples"), "600|30")
		})
	}
}
