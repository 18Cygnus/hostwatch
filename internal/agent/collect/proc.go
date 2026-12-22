package collect

import (
	"cmp"
	"errors"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/18cygnus/hostwatch/internal/proto"
)

const maxNetBps = 1e12

var (
	errUnparsed = errors.New("missing or unexpected content")

	virtualPrefixes = []string{"docker", "br-", "veth", "cni", "flannel", "virbr", "tun", "tap", "wg", "tailscale", "zt"}
)

type cpuTimes [8]uint64

type netCounters struct{ rx, tx uint64 }

func (c *Collector) cpu(s *proto.Sample) {
	prev := c.prevCPU
	c.prevCPU = c.readCPU()
	if prev == nil || c.prevCPU == nil {
		return
	}
	var idle, total uint64
	for i, v := range c.prevCPU {
		if v <= prev[i] {
			continue
		}
		total += v - prev[i]
		if i == 3 || i == 4 {
			idle += v - prev[i]
		}
	}
	if total > 0 {
		pct := 100 * float64(total-idle) / float64(total)
		s.CPUPct = &pct
	}
}

func (c *Collector) readCPU() *cpuTimes {
	lines, err := c.lines("stat")
	for _, line := range lines {
		f := strings.Fields(line)
		if len(f) < 5 || f[0] != "cpu" {
			continue
		}
		var t cpuTimes
		for i, field := range f[1:min(len(f), len(t)+1)] {
			if t[i], err = strconv.ParseUint(field, 10, 64); err != nil {
				c.warn("stat", err)
				return nil
			}
		}
		return &t
	}
	c.warn("stat", cmp.Or(err, errUnparsed))
	return nil
}

func (c *Collector) memory(s *proto.Sample) {
	lines, err := c.lines("meminfo")
	values := map[string]int64{}
	for _, line := range lines {
		f := strings.Fields(line)
		if len(f) != 3 || f[2] != "kB" {
			continue
		}
		if n, err := strconv.ParseInt(f[1], 10, 64); err == nil && n >= 0 && n <= math.MaxInt64/1024 {
			values[f[0]] = n * 1024
		}
	}
	value := func(key string) *int64 {
		if v, ok := values[key]; ok {
			return &v
		}
		return nil
	}
	s.MemTotalBytes, s.MemAvailableBytes, s.SwapTotalBytes = value("MemTotal:"), value("MemAvailable:"), value("SwapTotal:")
	if s.MemTotalBytes != nil && s.MemAvailableBytes != nil && *s.MemAvailableBytes > *s.MemTotalBytes {
		s.MemAvailableBytes = nil
	}
	if free := value("SwapFree:"); free != nil && s.SwapTotalBytes != nil && *free <= *s.SwapTotalBytes {
		used := *s.SwapTotalBytes - *free
		s.SwapUsedBytes = &used
	}
	if s.MemTotalBytes == nil || s.MemAvailableBytes == nil || s.SwapUsedBytes == nil {
		c.warn("meminfo", cmp.Or(err, errUnparsed))
	}
}

func (c *Collector) numbers(name string, n int) []float64 {
	lines, err := c.lines(name)
	var out []float64
	if err == nil {
		for _, field := range strings.Fields(lines[0]) {
			v, err := strconv.ParseFloat(field, 64)
			if len(out) == n || err != nil || !(v >= 0 && v < math.MaxInt64) {
				break
			}
			out = append(out, v)
		}
	}
	if len(out) == n {
		return out
	}
	c.warn(name, cmp.Or(err, errUnparsed))
	return nil
}

func (c *Collector) load(s *proto.Sample) {
	if v := c.numbers("loadavg", 3); v != nil {
		s.Load1, s.Load5, s.Load15 = &v[0], &v[1], &v[2]
	}
}

func (c *Collector) uptime(s *proto.Sample) {
	if v := c.numbers("uptime", 1); v != nil {
		seconds := int64(v[0])
		s.UptimeSeconds = &seconds
	}
}

func (c *Collector) net(s *proto.Sample) {
	prev := c.prevNet
	c.prevNet = c.readNet()
	sameInterfaces := maps.EqualFunc(prev, c.prevNet, func(_, _ netCounters) bool { return true })
	if s.IntervalSeconds == nil || len(c.prevNet) == 0 || !sameInterfaces {
		return
	}
	rate := func(of func(netCounters) uint64) *float64 {
		var sum float64
		for name, now := range c.prevNet {
			if of(now) < of(prev[name]) {
				return nil
			}
			sum += float64(of(now) - of(prev[name]))
		}
		if bps := sum / float64(*s.IntervalSeconds); bps <= maxNetBps {
			return &bps
		}
		return nil
	}
	s.NetRxBps = rate(func(n netCounters) uint64 { return n.rx })
	s.NetTxBps = rate(func(n netCounters) uint64 { return n.tx })
}

func (c *Collector) readNet() map[string]netCounters {
	lines, err := c.lines("net/dev")
	only := strings.FieldsFunc(c.NetIfaces, func(r rune) bool { return r == ',' || r == ' ' })
	all, physical := map[string]netCounters{}, map[string]netCounters{}
	for _, line := range lines {
		name, rest, _ := strings.Cut(line, ":")
		name = strings.TrimSpace(name)
		f := strings.Fields(rest)
		if len(f) < 16 {
			continue
		}
		rx, rxErr := strconv.ParseUint(f[0], 10, 64)
		tx, txErr := strconv.ParseUint(f[8], 10, 64)
		virtual := name == "lo" || slices.ContainsFunc(virtualPrefixes, func(p string) bool { return strings.HasPrefix(name, p) })
		if rxErr != nil || txErr != nil || (len(only) == 0 && virtual) || (len(only) > 0 && !slices.Contains(only, name)) {
			continue
		}
		all[name] = netCounters{rx, tx}
		link := filepath.Join(c.SysRoot, "class/net", name)
		if exists(link+"/device") && !exists(link+"/master/device") {
			physical[name] = all[name]
		}
	}
	if len(only) == 0 && len(physical) > 0 {
		return physical
	}
	if len(all) == 0 {
		c.warn("net/dev", cmp.Or(err, errUnparsed))
	}
	return all
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
