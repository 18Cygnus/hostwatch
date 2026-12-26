package alert

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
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
	unheardPct     = 50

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
	Pushed  bool
	rate    float64
	pace    float64
}

type space struct {
	used, free, total int64
	gone              bool
}

type pushed struct {
	at     time.Duration
	mounts map[string]space
}

func spaces(s *proto.Sample, before map[string]space) map[string]space {
	out := map[string]space{}
	for mount, last := range before {
		out[mount] = space{last.used, last.free, last.total, true}
	}
	for _, d := range s.Disks {
		if d.UsedBytes != nil {
			out[d.Mount] = space{*d.UsedBytes, *cmp.Or(d.FreeBytes, new(d.TotalBytes-*d.UsedBytes)), d.TotalBytes, false}
		}
	}
	return out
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
	fills []Fill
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
	f := Fill{Mount: mount, UsedPct: 100 * float64(last.Used) / float64(last.Total), Trusted: spreadOut(points),
		rate: min(bytesPerSecond(points), bytesPerSecond(recentHalf(points))),
		pace: bytesPerSecond(since(points, last.TS-int64(paceSpan/time.Second)))}
	f.Growing = bytesPerSecond(since(points, last.TS-int64(burstSpan/time.Second))) >= f.rate/2
	f.measure(last.Used, last.Total-last.Used)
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
		var fills []Fill
		for _, mount := range slices.Sorted(maps.Keys(mounts)) {
			f := fit(mount, mounts[mount])
			f.Stale = !judgeable(mounts[mount], now)
			fills = append(fills, f)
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
	for host, last := range e.spaces {
		maps.DeleteFunc(last.mounts, func(mount string, s space) bool {
			return s.gone && !slices.ContainsFunc(next[host].fills, func(f Fill) bool { return f.Mount == mount })
		})
	}
	maps.DeleteFunc(e.spaces, func(host string, _ pushed) bool { _, known := next[host]; return !known })
	return err
}

func (e *Engine) fills(hostID string) []Fill {
	now := e.timers.Elapsed()
	e.mu.Lock()
	defer e.mu.Unlock()
	f, last := e.forecasts[hostID], e.spaces[hostID]
	if now-f.at > forecastStale {
		return nil
	}
	fills := slices.Clone(f.fills)
	for i := range fills {
		s, heard := last.mounts[fills[i].Mount]
		switch {
		case !heard:
			fills[i].Stale, fills[i].Near = true, fills[i].Near || fills[i].UsedPct >= unheardPct
		case now-last.at <= sampleMaxAge:
			fills[i].Pushed, fills[i].Stale = !s.gone, fills[i].Stale || s.gone
			fills[i].UsedPct = 100 * float64(s.used) / float64(s.total)
			fills[i].measure(s.used, s.free)
		}
	}
	return fills
}

func (e *Engine) FullIn(hostID, mount string) *int64 {
	if e == nil {
		return nil
	}
	for _, f := range e.fills(hostID) {
		switch {
		case f.Mount != mount:
		case f.Full && f.judged():
			return new(int64(0))
		case f.Trusted && !f.Stale && f.Left != never:
			return new(max(1, int64(f.Soon/time.Second)))
		}
	}
	return nil
}

func (f Fill) judged() bool { return !f.Stale || f.Full && f.Pushed }

func (p *DiskForecastParams) judge(fills []Fill, held string) (v verdict, soonest Fill) {
	cleared := func(f Fill) bool { return f.Mount == held && f.Pushed && f.UsedPct < float64(p.MinUsedPct-clearMargin) }
	if !slices.ContainsFunc(fills, func(f Fill) bool { return f.judged() || cleared(f) }) {
		return noData, Fill{}
	}
	v = calm
	horizon, clearAt := time.Duration(p.HorizonSeconds)*time.Second, time.Duration(p.ClearHorizonSeconds)*time.Second
	for _, f := range fills {
		if f.Full {
			f.Soon = 0
		}
		switch {
		case f.judged() && (f.Full || f.Trusted && f.Growing && f.UsedPct > float64(p.MinUsedPct) && f.Left <= horizon):
			if v != breach || f.Soon < soonest.Soon {
				v, soonest = breach, f
			}
		case v == calm && (f.Near || f.UsedPct >= float64(p.MinUsedPct-clearMargin) && f.Left <= clearAt):
			v = between
			if f.Stale {
				v = noData
			}
		}
	}
	if v != breach && held != "" && !slices.ContainsFunc(fills, func(f Fill) bool { return f.Mount == held && !f.Stale || cleared(f) }) {
		v = noData
	}
	return v, soonest
}
