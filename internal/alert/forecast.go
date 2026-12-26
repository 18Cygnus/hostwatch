package alert

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/18cygnus/hostwatch/internal/proto"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const (
	forecastWindow = 6 * time.Hour
	forecastPoints = 60
	forecastStale  = 3 * time.Minute
	forecastLimit  = 365 * 24 * time.Hour
	burstSpan      = 20 * time.Minute
	paceSpan       = time.Hour
	forecastCalm   = 5 * time.Minute
	fullPct        = 99
	fullBytes      = 1 << 30
	clearMargin    = 5

	never = time.Duration(math.MaxInt64)
)

type Fill struct {
	Mount   string
	UsedPct float64
	Left    time.Duration
	Soon    time.Duration
	Full    bool
	Near    bool
	Trusted bool
	Growing bool
	Stale   bool
	Fresh   bool
	rate    float64
	pace    float64
}

func until(free, rate float64) time.Duration {
	switch {
	case free <= 0:
		return 0
	case rate > 0 && free/rate <= forecastLimit.Seconds():
		return time.Duration(free / rate * float64(time.Second))
	}
	return never
}

type forecasted struct {
	at    time.Duration
	fills map[string]Fill
}

func (f *Fill) measure(used, free int64) {
	limit := min(used/fullPct, fullBytes)
	f.Full, f.Near = used > 0 && free <= limit, used > 0 && free <= clearMargin*limit
	f.Left = until(float64(free), f.rate)
	f.Soon = f.Left
	if soon := until(float64(free), f.pace); soon <= forecastWindow {
		f.Soon = min(f.Left, soon)
	}
}

func (f *Fill) read(d *proto.Disk) {
	f.UsedPct = storemetrics.UsedPct(d)
	f.measure(*d.UsedBytes, storemetrics.Free(d))
}

func since(points []storemetrics.DiskPoint, ts int64) []storemetrics.DiskPoint {
	at, _ := slices.BinarySearchFunc(points, ts, func(p storemetrics.DiskPoint, ts int64) int { return int(p.TS - ts) })
	return points[at:]
}

func recentHalf(points []storemetrics.DiskPoint) []storemetrics.DiskPoint {
	first, last := points[0].TS, points[len(points)-1].TS
	return since(points, first+(last-first)/2)
}

func judgeable(points []storemetrics.DiskPoint, now time.Time) bool {
	return len(points) >= forecastPoints && now.Unix()-points[len(points)-1].TS <= int64(sampleMaxAge/time.Second) &&
		len(recentHalf(points)) >= forecastPoints/2
}

func bytesPerSecond(points []storemetrics.DiskPoint) float64 {
	var ts, used, spread, along float64
	for _, p := range points {
		ts += float64(p.TS - points[0].TS)
		used += float64(p.Used)
	}
	ts, used = ts/float64(len(points)), used/float64(len(points))
	for _, p := range points {
		from := float64(p.TS-points[0].TS) - ts
		spread += from * from
		along += from * (float64(p.Used) - used)
	}
	if spread == 0 {
		return 0
	}
	return along / spread
}

func spreadOut(points []storemetrics.DiskPoint) bool {
	gained := points[len(points)-1].Used - points[0].Used
	if gained <= 0 {
		return false
	}
	peak, from := points[0].Used, 0
	for i, p := range points {
		for from < i-1 && p.TS-points[from].TS > int64(burstSpan/time.Second) {
			from++
		}
		low := slices.MinFunc(points[from:i+1], func(a, b storemetrics.DiskPoint) int { return cmp.Compare(a.Used, b.Used) }).Used
		peak = max(peak, p.Used)
		if p.Used-low > gained/2 || peak-p.Used > gained/2 {
			return false
		}
	}
	return true
}

func fit(mount string, points []storemetrics.DiskPoint) Fill {
	last := points[len(points)-1]
	f := Fill{Mount: mount, Trusted: spreadOut(points),
		rate: min(bytesPerSecond(points), bytesPerSecond(recentHalf(points))),
		pace: bytesPerSecond(since(points, last.TS-int64(paceSpan/time.Second)))}
	f.Growing = bytesPerSecond(since(points, last.TS-int64(burstSpan/time.Second))) >= f.rate/2
	f.read(&proto.Disk{Mount: mount, TotalBytes: last.Total, UsedBytes: &last.Used, FreeBytes: &last.Free})
	return f
}

func (e *Engine) Forecast(ctx context.Context) error {
	hosts, _, err := storeconfig.IDs(ctx, e.db.Hostwatch.Reader)
	if err != nil {
		return err
	}
	now, next := e.clock.Now(), map[string]forecasted{}
	for _, host := range hosts {
		var mounts map[string][]storemetrics.DiskPoint
		if failed := e.db.Metrics.Reader.Do(ctx, func(tx *sqlitex.Tx) (failed error) {
			mounts, failed = storemetrics.DiskHistory(ctx, tx, host, now.Add(-forecastWindow).Unix(), now.Add(sampleMaxAge).Unix())
			return failed
		}); failed != nil {
			err = errors.Join(err, fmt.Errorf("%s: %w", host, failed))
			continue
		}
		fills := map[string]Fill{}
		for mount, points := range mounts {
			f := fit(mount, points)
			f.Stale = !judgeable(points, now)
			f.Fresh = now.Unix()-points[len(points)-1].TS <= int64(sampleMaxAge/time.Second)
			fills[mount] = f
		}
		next[host] = forecasted{e.timers.Elapsed(), fills}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, host := range hosts {
		if _, ok := next[host]; !ok {
			next[host] = e.forecasts[host]
		}
	}
	e.forecasts = next
	return err
}

func (e *Engine) fills(hostID string) map[string]Fill {
	now := e.timers.Elapsed()
	e.mu.Lock()
	defer e.mu.Unlock()
	if f := e.forecasts[hostID]; now-f.at <= forecastStale {
		return f.fills
	}
	return nil
}

func (e *Engine) FullIn(hostID, mount string) *int64 {
	if e == nil {
		return nil
	}
	switch f := e.fills(hostID)[mount]; {
	case f.Full && f.Fresh:
		return new(int64(0))
	case f.Trusted && !f.Stale && f.Left != never:
		return new(max(1, int64(f.Soon/time.Second)))
	}
	return nil
}

func (p *DiskForecastParams) judge(f Fill, raised bool) verdict {
	horizon, clearAt := time.Duration(p.HorizonSeconds)*time.Second, time.Duration(p.ClearHorizonSeconds)*time.Second
	cleared := f.UsedPct < float64(p.MinUsedPct-clearMargin)
	switch {
	case f.Full || !f.Stale && f.Trusted && f.Growing && f.UsedPct > float64(p.MinUsedPct) && f.Left <= horizon:
		return breach
	case f.Stale && raised && cleared:
		return calm
	case f.Stale:
		return noData
	case f.Near || !cleared && f.Left <= clearAt:
		return between
	}
	return calm
}
