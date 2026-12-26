package collect

import (
	"bytes"
	"cmp"
	"context"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/proto"
)

const maxBackwardStep = time.Minute

type Options struct {
	ProcRoot  string
	RootFS    string
	SysRoot   string
	NetIfaces string
	Clock     clock.Clock
	Log       *slog.Logger
}

type Collector struct {
	Options
	statfs  func(string, *syscall.Statfs_t) error
	addrs   func() []netip.Addr
	pending map[string]chan statResult
	recent  map[string][]peak
	warned  map[string]time.Time
	prevAt  time.Time
	prevTS  time.Time
	prevCPU *cpuTimes
	prevNet map[string]netCounters
}

func New(o Options) *Collector {
	o.ProcRoot = cmp.Or(o.ProcRoot, detect("/host/proc", "/proc"))
	o.RootFS = filepath.Clean(cmp.Or(o.RootFS, detect("/host/root", "/")))
	o.SysRoot = cmp.Or(o.SysRoot, "/sys")
	return &Collector{Options: o, statfs: syscall.Statfs, addrs: hostAddrs, pending: map[string]chan statResult{}, recent: map[string][]peak{}, warned: map[string]time.Time{}}
}

func detect(host, fallback string) string {
	if info, err := os.Stat(host); err == nil && info.IsDir() {
		return host
	}
	return fallback
}

func (c *Collector) Collect(ctx context.Context) proto.Sample {
	now := c.Clock.Now()
	ts := now.UTC().Truncate(time.Second)
	if behind := c.prevTS.Sub(ts); behind >= 0 && behind <= maxBackwardStep {
		ts = c.prevTS.Add(time.Second)
	}
	s := proto.Sample{TS: ts}
	if n := int(now.Sub(c.prevAt).Round(time.Second) / time.Second); !c.prevAt.IsZero() && n >= 1 && n <= 3600 {
		s.IntervalSeconds = &n
	}
	c.prevAt, c.prevTS = now, ts
	c.cpu(&s)
	c.memory(&s)
	c.load(&s)
	c.uptime(&s)
	c.net(&s)
	s.Disks = c.disks(ctx)
	return s
}

func (c *Collector) lines(name string) ([]string, error) {
	data, err := os.ReadFile(filepath.Join(c.ProcRoot, name))
	if err != nil {
		return nil, err
	}
	complete := data[:bytes.LastIndexByte(data, '\n')+1]
	return strings.Split(strings.TrimSuffix(string(complete), "\n"), "\n"), nil
}

func (c *Collector) warn(source string, err error) {
	now := c.Clock.Now()
	if last, ok := c.warned[source]; ok && now.Sub(last) < time.Hour {
		return
	}
	c.warned[source] = now
	c.Log.Warn("collect: value unavailable", "source", source, "error", err)
}
