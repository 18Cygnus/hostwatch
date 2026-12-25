package alert

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/proto"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type zzVol struct {
	name            string
	total, reserved float64
	noFree          bool
	base, rate      float64
	since           int
	sawP            int
	sawH, noise     float64
	burstLeft       int
	burst           float64
	hidden          int
	used            float64
	hist            []zzTruth
	lastRead        int
	clean           bool
}

type zzTruth struct {
	used, free, rate float64
	full, near, read bool
}

type zzOpened struct {
	mount string
	at    int
	ended int
}

type zzSim struct {
	t       *testing.T
	w       *world
	r       *rand.Rand
	h       *simHost
	vols    []*zzVol
	m       int
	log     []string
	p       DiskForecastParams
	hold    int
	disturb int
	latched bool
	booted  int
	off     int
	jobOff  int
	last    map[string]*zzOpened
	seen    map[string]string
	bad     []string
	quiet   int
}

type zzStat struct{ opens, fullOpens, recovered, timed, textOff, rawOff, mixed, wrongCalm, unlinked int }

var zzPcts = []float64{0, 0, 0.5, 2, 4, 6, 8, 10, 15, 20, 40, 80}

func (s *zzSim) say(f string, a ...any) {
	s.log = append(s.log, fmt.Sprintf("%d:%02d ", s.m/60, s.m%60)+fmt.Sprintf(f, a...))
}
func (s *zzSim) violate(f string, a ...any) {
	x := fmt.Sprintf(f, a...)
	s.say("!!! %s", x)
	s.bad = append(s.bad, x)
}

func (v *zzVol) cap() float64 { return v.total * (1 - v.reserved) }

func (v *zzVol) step(s *zzSim) {
	if v.burstLeft > 0 {
		v.burstLeft--
		v.base += v.burst
		if v.burstLeft == 0 {
			v.since = s.m
		}
	}
	v.base = min(max(v.base+v.rate, 0), v.cap())
	saw := 0.0
	if v.sawP > 0 {
		saw = v.sawH * float64(s.m%v.sawP) / float64(v.sawP)
	}
	v.used = min(max(v.base+saw+v.noise*s.r.NormFloat64(), 0), v.cap())
	if v.hidden > 0 {
		v.hidden--
	}
	u := int64(v.used)
	free := int64(v.cap()) - u
	if v.noFree {
		free = int64(v.total) - u
	}
	limit := min(u/99, 1<<30)
	rate := v.rate
	if v.burstLeft > 0 {
		rate += v.burst
	}
	if v.used >= v.cap() {
		rate = 0
	}
	v.hist = append(v.hist, zzTruth{float64(u), float64(free), rate, u > 0 && free <= limit, u > 0 && free <= 5*limit, false})
}

func (v *zzVol) disk() proto.Disk {
	u := int64(v.used)
	d := proto.Disk{Mount: v.name, TotalBytes: int64(v.total), UsedBytes: &u}
	if !v.noFree {
		f := int64(v.cap()) - u
		d.FreeBytes = &f
	}
	return d
}

func (v *zzVol) pct() float64 { return 100 * v.used / v.total }

func (t zzTruth) left() float64 {
	if t.rate <= 0 {
		return math.Inf(1)
	}
	return t.free / t.rate * 60
}

func (s *zzSim) act() {
	r := s.r
	v := s.vols[r.Intn(len(s.vols))]
	switch k := r.Intn(100); {
	case k < 34:
		x := zzPcts[r.Intn(len(zzPcts))]
		v.rate, v.since = x/100*v.total/60, s.m
		s.say("%s rate %.1f%%/h at %.1f%%", v.name, x, v.pct())
	case k < 46:
		drop := (3 + r.Float64()*60) / 100 * v.total
		v.base, v.since = max(v.base-drop, 0), s.m
		if r.Intn(2) == 0 {
			v.rate = 0
		}
		s.say("%s cleaned %.0f%% rate now %.1f%%/h", v.name, drop/v.total*100, v.rate*6000/v.total)
	case k < 54:
		n := 1 + r.Intn(90)
		v.burstLeft, v.burst, v.since = n, (3+r.Float64()*30)/100*v.total/float64(n), s.m
		s.say("%s burst +%.0f%% in %d min from %.1f%%", v.name, v.burst*float64(n)/v.total*100, n, v.pct())
	case k < 66:
		v.hidden = 2 + r.Intn(60)
		if r.Intn(4) == 0 {
			v.hidden = 60 + r.Intn(500)
		}
		s.say("%s unreadable for %d min at %.1f%%", v.name, v.hidden, v.pct())
		if r.Intn(3) == 0 {
			v.base, v.since = r.Float64()*v.cap(), s.m
			s.say("%s comes back as another disk, %.1f%%", v.name, 100*v.base/v.total)
		}
	case k < 70:
		v.total *= 1.1 + r.Float64()
		v.since = s.m
		s.say("%s grown to %.0f GiB", v.name, v.total/(1<<30))
	case k < 76:
		if v.sawP == 0 {
			v.sawP, v.sawH = 10+r.Intn(200), r.Float64()*0.2*v.total
		} else {
			v.sawP = 0
		}
		v.since = s.m
		s.say("%s saw %d min %.0f%%", v.name, v.sawP, v.sawH/v.total*100)
	case k < 80:
		v.noise = r.Float64() * 0.005 * v.total
		if r.Intn(2) == 0 {
			v.noise = 0
		}
		v.since = s.m
		s.say("%s noise %.2f%%", v.name, v.noise/v.total*100)
	case k < 86:
		s.off = 1 + r.Intn(60)
		s.say("host silent for %d min", s.off)
	case k < 90:
		s.w.restart()
		s.disturb = s.m
		s.booted = s.m
		s.say("hub restarted")
	case k < 93:
		s.jobOff = 1 + r.Intn(15)
		s.say("forecast job stuck for %d min", s.jobOff)
	case k < 95:
		d := time.Duration(r.Intn(1200)-300) * time.Second
		s.w.clock.Jump(d)
		s.disturb = s.m
		for _, v := range s.vols {
			v.since = s.m
		}
		s.say("hub clock jumps %s", d)
	case k < 97:
		if len(s.w.column("SELECT id FROM incidents WHERE status = 'open'")) > 0 {
			s.w.resolve("disk_will_fill", "web")
			s.latched = true
			s.say("marked resolved")
		}
	default:
		v.base = min(v.base, v.cap())
		v.base, v.rate, v.since = v.cap()*(0.985+0.015*r.Float64()), 0, s.m
		s.say("%s set to %.2f%% of room", v.name, 100*v.base/v.cap())
	}
}

func (s *zzSim) minute(st *zzStat) {
	w := s.w
	s.m++
	for _, v := range s.vols {
		v.step(s)
	}
	push := func() {
		if s.off > 0 {
			s.off--
			s.disturb = s.m
			return
		}
		sample := w.reading(s.h)
		sample.Disks = nil
		for _, v := range s.vols {
			if v.hidden == 0 {
				sample.Disks = append(sample.Disks, v.disk())
				v.hist[len(v.hist)-1].read, v.lastRead = true, s.m
			}
		}
		if err := w.db.Metrics.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
			return storemetrics.InsertDisks(context.Background(), tx, s.h.id, sample.TS.Unix(), sample.Disks)
		}); err != nil {
			s.t.Fatal(err)
		}
		w.metric("UPDATE host_presence SET first_seen_at = coalesce(first_seen_at, ?1), last_seen_at = ?1, reported_interval_seconds = 60 WHERE host_id = ?2", w.clock.Now().Unix(), s.h.id)
		w.engine.Poke(s.h.id, sample)
		w.evaluate(false)
	}
	fit := func() {
		if s.jobOff > 0 {
			s.jobOff--
			s.disturb = s.m
			return
		}
		w.forecast()
	}
	first := s.r.Intn(29) + 1
	w.clock.Advance(time.Duration(first) * time.Second)
	if s.r.Intn(2) == 0 {
		push()
		fit()
	} else {
		fit()
		push()
	}
	w.clock.Advance(time.Duration(30-first) * time.Second)
	w.evaluate(true)
	w.clock.Advance(30 * time.Second)
	w.evaluate(true)
	s.check(st)
}

func (s *zzSim) vol(name string) *zzVol {
	for _, v := range s.vols {
		if v.name == name {
			return v
		}
	}
	return nil
}

func (s *zzSim) calmNow(v *zzVol, t zzTruth) bool {
	return !t.near && (t.left() > float64(s.p.ClearHorizonSeconds) || 100*t.used/v.total < float64(s.p.MinUsedPct-5))
}

func (s *zzSim) check(st *zzStat) {
	rows := s.w.column("SELECT id || '|' || status || ' ' || coalesce(resolve_reason, '-') || '|' || note || '|' || lede FROM incidents ORDER BY rowid")
	open := false
	for _, row := range rows {
		f := strings.SplitN(row, "|", 4)
		id, status, mount, lede := f[0], f[1], strings.TrimPrefix(f[2], "Mount: "), f[3]
		active := strings.HasPrefix(status, "open")
		open = open || active
		old := s.seen[id]
		if old == status {
			continue
		}
		s.seen[id] = status
		v := s.vol(mount)
		if old == "" {
			s.say("OPENED %s", lede)
			s.opened(st, v, lede)
		}
		if status == "resolved recovered" {
			st.recovered++
			s.say("RECOVERED %s", mount)
			if age := s.m - v.lastRead; age > 10 {
				s.violate("recovered while %s was not read for %d min", mount, age)
			} else if age > 2 {
				st.unlinked++
				s.violate("recovered while %s was not read for %d min (short)", mount, age)
			}
			for _, o := range s.vols {
				if t := o.hist[len(o.hist)-1]; t.full && (t.read || o.lastRead > s.booted && s.m-o.lastRead < 340) {
					s.violate("recovered while %s is full (%.2f%%, free %.0f MiB, read %v)", o.name, o.pct(), t.free/(1<<20), t.read)
				}
			}
			if t := v.hist[len(v.hist)-1]; t.left() < float64(s.p.HorizonSeconds) && v.pct() > float64(s.p.MinUsedPct) {
				st.wrongCalm++
			}
		}
	}
	if open {
		s.latched = false
	}
	s.missed(open)
}

func (s *zzSim) opened(st *zzStat, v *zzVol, lede string) {
	st.opens++
	now := v.hist[len(v.hist)-1]
	full := strings.Contains(lede, "almost no space")
	if full {
		st.fullOpens++
	}
	pct := number(s.t, strings.Split(lede[strings.LastIndexAny(lede[:strings.Index(lede, "%")], " (")+1:], "%")[0])
	close := false
	for i := 1; i <= min(12, len(v.hist)); i++ {
		t := v.hist[len(v.hist)-i]
		close = close || math.Abs(100*t.used/v.total-pct) < 0.11 && t.read
	}
	if !close {
		s.violate("the message says %v%%, %s was at %.2f%%", pct, v.name, v.pct())
	}
	if s.m-v.lastRead > 10 {
		s.violate("opened on a mount not read for %d min", s.m-v.lastRead)
	}
	if full && !func() bool {
		for i := 1; i <= 12 && i <= len(v.hist); i++ {
			if v.hist[len(v.hist)-i].full {
				return true
			}
		}
		return false
	}() {
		s.violate("called full at %.0f MiB free", now.free/(1<<20))
	}
	if !full {
		grew := false
		low := math.Inf(1)
		for i := 1; i <= 40 && i <= len(v.hist); i++ {
			grew = grew || v.hist[len(v.hist)-i].rate > 0
			low = min(low, v.hist[len(v.hist)-i].used)
		}
		if !grew && v.sawP == 0 && v.noise == 0 {
			s.violate("opened as filling, %s has not grown for 40 min", v.name)
		}
		if v.rate > 0 && v.sawP == 0 && v.noise == 0 && v.burstLeft == 0 && s.m-v.since >= 60 && v.hidden == 0 && now.read && v.used < v.cap() {
			truth := now.left()
			if raw := s.w.engine.FullIn(s.h.id, v.name); raw != nil {
				st.timed++
				steady := true
				for i := 1; i <= 375 && i <= len(v.hist); i++ {
					o := v.hist[len(v.hist)-i]
					steady = steady && o.rate <= now.rate*1.01 && (i == 1 || o.used <= v.hist[len(v.hist)-i+1].used)
				}
				if !steady {
					st.mixed++
				}
				if e := float64(*raw)/truth - 1; (math.Abs(e) > 0.25 && steady || e > 0.25) && math.Abs(float64(*raw)-truth) > 180 {
					st.rawOff++
					s.violate("full in %d s, truth %.0f s (%+.0f%%), growing the same for %d min", *raw, truth, e*100, s.m-v.since)
				}
			}
			said := lede[strings.Index(lede, "full in ")+8 : strings.Index(lede, " at the current")]
			var n float64
			var unit string
			if said == "under an hour" {
				if truth > 4500 {
					st.textOff++
					s.say("text: %s, truth %.0f s", said, truth)
				}
			} else if fmt.Sscanf(said, "about %f %s", &n, &unit); n > 0 {
				secs := n * 3600
				if strings.HasPrefix(unit, "day") {
					secs *= 24
				}
				if e := secs/truth - 1; math.Abs(e) > 0.25 {
					st.textOff++
					s.say("text: %s, truth %.0f s (%+.0f%%)", said, truth, e*100)
				}
			}
		}
	}
	if prev := s.last[v.name]; prev != nil {
		calm, best := 0, 0
		for i := prev.at; i < len(v.hist); i++ {
			if i > prev.at && v.hist[i-1].used-v.hist[i].used > 0.029*v.total {
				best = 99
			}
			if s.calmNow(v, v.hist[i]) {
				calm++
				best = max(best, calm)
			} else {
				calm = 0
			}
		}
		if best < 5 && !prev.clear() && v.sawP == 0 && v.noise == 0 && s.w.column("SELECT coalesce(resolve_reason, '-') FROM incidents ORDER BY rowid DESC LIMIT 1 OFFSET 1")[0] == "recovered" {
			s.violate("a second incident for %s, the trouble since %d:%02d never ended (longest calm %d min)", v.name, prev.at/60, prev.at%60, best)
		}
	}
	s.last[v.name] = &zzOpened{mount: v.name, at: len(v.hist) - 1}
}

func (o *zzOpened) clear() bool { return false }

func (s *zzSim) missed(open bool) {
	full, safe := false, true
	n := s.hold/60 + 8
	for _, v := range s.vols {
		run := len(v.hist) > n
		for i := 1; run && i <= n; i++ {
			t := v.hist[len(v.hist)-i]
			run = t.full && t.read
		}
		full = full || run
		for i := 1; i <= 375 && safe; i++ {
			safe = i < len(v.hist) && s.calmNow(v, v.hist[len(v.hist)-i]) && v.hist[len(v.hist)-i].read && v.sawP == 0 && v.noise == 0 && v.burstLeft == 0
		}
	}
	if s.m-s.disturb <= n+3 {
		return
	}
	if full && !open && !s.latchedNow() {
		s.violate("a mount is full and read for %d min, nothing is open", n)
		s.disturb = s.m + 60
	}
	if safe && open && s.m-s.disturb > 20+s.hold/60 {
		s.violate("everything is safe and read for over 6 h, still open")
		s.disturb = s.m + 600
	}
}

func (s *zzSim) latchedNow() bool {
	return len(s.w.column("SELECT id FROM incidents WHERE manual_latch = 1")) > 0
}

func (s *zzSim) run(seed int64, st *zzStat) {
	w, r := s.w, s.r
	w.exec("DELETE FROM incidents")
	w.exec("DELETE FROM hosts")
	w.metric("DELETE FROM host_disks_1m")
	w.metric("DELETE FROM host_presence")
	w.metric("DELETE FROM hub_events")
	clear(w.hosts)
	w.restart()
	s.h = w.host("web")
	s.last, s.seen = map[string]*zzOpened{}, map[string]string{}
	s.p = DiskForecastParams{HorizonSeconds: 14400, MinUsedPct: 70, ClearHorizonSeconds: 28800}
	s.hold = 300
	if r.Intn(5) < 2 {
		s.hold = []int{0, 60, 300, 600, 900}[r.Intn(5)]
		s.p.HorizonSeconds = 3600 * (1 + r.Intn(24))
		s.p.ClearHorizonSeconds = s.p.HorizonSeconds * (1 + r.Intn(3))
		s.p.MinUsedPct = 40 + r.Intn(50)
	}
	w.only("disk_will_fill")
	w.exec("UPDATE alert_rules SET for_seconds = ?, params_json = ? WHERE preset_key = 'disk_will_fill'", s.hold,
		fmt.Sprintf(`{"horizon_seconds":%d,"min_used_pct":%d,"clear_horizon_seconds":%d}`, s.p.HorizonSeconds, s.p.MinUsedPct, s.p.ClearHorizonSeconds))
	s.say("seed %d: for %d s, horizon %d h, above %d%%, clear %d h", seed, s.hold, s.p.HorizonSeconds/3600, s.p.MinUsedPct, s.p.ClearHorizonSeconds/3600)
	for i := range 1 + r.Intn(3) {
		gib := math.Pow(10, 0.5+r.Float64()*3.5)
		v := &zzVol{name: []string{"/", "/data", "/srv"}[i], total: gib * (1 << 30), noFree: r.Intn(6) == 0}
		if r.Intn(2) == 0 {
			v.reserved = 0.05
		}
		v.base = v.cap() * (0.3 + 0.65*r.Float64())
		if r.Intn(2) == 0 {
			v.rate = zzPcts[r.Intn(len(zzPcts)-3)] / 100 * v.total / 60
		}
		if r.Intn(8) == 0 {
			v.noise = 0.002 * v.total
		}
		s.vols = append(s.vols, v)
		s.say("%s %.0f GiB reserved %.0f%% noFree %v at %.1f%%, %.1f%%/h, noise %.1f%%", v.name, gib, v.reserved*100, v.noFree, 100*v.base/v.total, v.rate*6000/v.total, v.noise/v.total*100)
	}
	long, next := 60*(6+r.Intn(18)), 30+r.Intn(120)
	for s.m < long && len(s.bad) == 0 {
		if s.m == next {
			s.act()
			next += 1 + r.Intn(110)
			if r.Intn(6) == 0 {
				next += 400
			}
		}
		s.minute(st)
	}
}

func TestZZL8Fuzz(t *testing.T) {
	seed, _ := strconv.ParseInt(os.Getenv("ZZ_SEED"), 10, 64)
	runs, _ := strconv.Atoi(os.Getenv("ZZ_RUNS"))
	budget, _ := time.ParseDuration(os.Getenv("ZZ_FOR"))
	trace := os.Getenv("ZZ_TRACE") != ""
	if budget == 0 {
		budget = time.Hour
	}
	workers, end := 4, time.Now().Add(budget)
	if trace {
		workers = 1
	}
	for k := range workers {
		t.Run(strconv.Itoa(k), func(t *testing.T) {
			t.Parallel()
			var st zzStat
			w := newWorld(t)
			w.t = zzQuiet{t}
			kinds, done := map[string]int{}, 0
			for i := k; i < runs && time.Now().Before(end); i += workers {
				n := seed + int64(i)
				s := &zzSim{t: t, w: w, r: rand.New(rand.NewSource(n))}
				s.run(n, &st)
				done++
				if len(s.bad) > 0 {
					kind := strings.Map(func(r rune) rune {
						if r >= '0' && r <= '9' {
							return -1
						}
						return r
					}, s.bad[0])
					kinds[kind]++
					if kinds[kind] <= 3 {
						t.Errorf("SEED %d: %s\n%s", n, s.bad[0], strings.Join(s.log, "\n"))
					}
				} else if trace {
					t.Log(strings.Join(s.log, "\n"))
				}
			}
			t.Logf("done %d %+v", done, st)
			for kind, n := range kinds {
				t.Logf("KIND %d x %s", n, kind)
			}
		})
	}
}

type zzQuiet struct{ testing.TB }

func (zzQuiet) Log(...any) {}
