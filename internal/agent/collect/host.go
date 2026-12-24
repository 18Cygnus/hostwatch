package collect

import (
	"cmp"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/18cygnus/hostwatch/internal/proto"
)

func (c *Collector) Host(s proto.Sample) proto.HostInfo {
	var ram int64
	if s.MemTotalBytes != nil {
		ram = *s.MemTotalBytes
	}
	h := proto.HostInfo{Hostname: "unknown", Arch: arch(), RAMTotalBytes: &ram, OSName: c.osName()}
	if lines, err := c.lines("sys/kernel/hostname"); err == nil {
		h.Hostname = cmp.Or(clip(lines[0], 253), h.Hostname)
	}
	lines, err := c.lines("stat")
	if err != nil {
		c.warn("stat", err)
	}
	for _, line := range lines {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		if n, ok := strings.CutPrefix(f[0], "cpu"); ok && n != "" {
			h.Cores++
		}
		if len(f) == 2 && f[0] == "btime" {
			if seconds, err := strconv.ParseInt(f[1], 10, 64); err == nil && seconds > 0 {
				h.BootTime = time.Unix(seconds, 0).UTC()
			}
		}
	}
	h.Cores = min(cmp.Or(h.Cores, runtime.NumCPU()), 4096)
	if len(s.Disks) > 0 {
		var total int64
		for _, d := range s.Disks {
			total += d.TotalBytes
		}
		h.DiskTotalBytes = &total
	}
	h.Addresses = global(c.addrs())
	return h
}

func (c *Collector) MachineID() string {
	data, _ := os.ReadFile(filepath.Join(c.RootFS, "etc", "machine-id"))
	return strings.TrimSpace(string(data))
}

func arch() string {
	switch runtime.GOARCH {
	case "amd64", "arm64":
		return runtime.GOARCH
	case "arm":
		return "armv7"
	}
	return "other"
}

func (c *Collector) osName() *string {
	for _, name := range []string{"etc/os-release", "usr/lib/os-release"} {
		data, err := os.ReadFile(filepath.Join(c.RootFS, name))
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(data), "\n") {
			if v, ok := strings.CutPrefix(line, "PRETTY_NAME="); ok {
				v = clip(strings.Trim(v, `"'`), 100)
				return &v
			}
		}
	}
	return nil
}

func clip(s string, runes int) string {
	r := []rune(strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\x00", ""))
	return string(r[:min(len(r), runes)])
}

func global(all []netip.Addr) []string {
	all = slices.DeleteFunc(all, func(a netip.Addr) bool { return !a.IsGlobalUnicast() })
	rank := func(a netip.Addr) int {
		switch {
		case a.IsPrivate():
			return 2
		case a.Is6():
			return 1
		}
		return 0
	}
	slices.SortFunc(all, func(a, b netip.Addr) int { return cmp.Or(rank(a)-rank(b), a.Compare(b)) })
	var out []string
	for _, a := range slices.Compact(all) {
		out = append(out, a.String())
	}
	return out[:min(len(out), proto.MaxAddresses)]
}

func hostAddrs() []netip.Addr {
	var out []netip.Addr
	interfaces, _ := net.Interfaces()
	for _, i := range interfaces {
		if i.Flags&net.FlagUp == 0 || isVirtual(i.Name) {
			continue
		}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			if p, err := netip.ParsePrefix(a.String()); err == nil {
				out = append(out, p.Addr().Unmap())
			}
		}
	}
	return out
}
