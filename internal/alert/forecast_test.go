package alert

import (
	"math"
	"testing"
	"time"

	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
)

const gb = 1 << 30

func line(minutes int, pct func(minute int) float64) []storemetrics.DiskPoint {
	out := make([]storemetrics.DiskPoint, minutes)
	for i := range out {
		used := int64(pct(i) * gb)
		out[i] = storemetrics.DiskPoint{TS: int64(i) * 60, Used: used, Free: 100*gb - used, Total: 100 * gb}
	}
	return out
}

func linear(from, perHour float64) func(int) float64 {
	return func(m int) float64 { return from + perHour*float64(m)/60 }
}

func TestFR_METRIC_08_1_L8_1_LinearGrowthIsFullWhenTheLineReachesTheSize(t *testing.T) {
	for name, c := range map[string]struct {
		points []storemetrics.DiskPoint
		hours  float64
	}{
		"one hour of data":    {line(61, linear(50, 1)), 49},
		"six hours of data":   {line(360, linear(50, 1)), 100 - 50 - 359.0/60},
		"with noise":          {line(360, func(m int) float64 { return 50 + 2*float64(m)/60 + 0.3*math.Sin(float64(m)) }), 19},
		"steps every half":    {line(360, func(m int) float64 { return 60 + float64(m/30) }), 29.0 / 2},
		"steps every hour":    {line(360, func(m int) float64 { return 60 + 2*float64(m/60) }), 30.0 / 2},
		"steps every two":     {line(360, func(m int) float64 { return 60 + 4*float64(m/120) }), 32.0 / 2},
		"a log on a climb":    {line(360, func(m int) float64 { return 20 + 6*float64(m)/60 + 4*float64(m%60)/60 }), (100 - 59.9) / 6},
		"grew, then a bigger": {enlarged(line(360, linear(50, 2)), 180), (200 - 62) / 2.0},
	} {
		got := fit("/var", c.points)
		if !got.Trusted || math.Abs(got.Left.Hours()-c.hours) > c.hours/8 {
			t.Errorf("%s: trusted %v, full in %.1f h, want %.1f", name, got.Trusted, got.Left.Hours(), c.hours)
		}
		if got.Mount != "/var" {
			t.Error(name, got.Mount)
		}
	}
}

func enlarged(points []storemetrics.DiskPoint, at int) []storemetrics.DiskPoint {
	for i := at; i < len(points); i++ {
		points[i].Total, points[i].Free = 200*gb, 200*gb-points[i].Used
	}
	return points
}

func TestFR_METRIC_08_2_L8_1_AFlatOrFallingDiskIsNeverFull(t *testing.T) {
	for name, points := range map[string][]storemetrics.DiskPoint{
		"flat":    line(360, linear(80, 0)),
		"falling": line(360, linear(90, -1)),
		"empty":   line(360, linear(0, 0)),
		"at full": line(360, linear(100, 0)),
	} {
		got := fit("/", points)
		if got.Trusted {
			t.Error(name, "trusted")
		}
		if name != "at full" && got.Left != never {
			t.Error(name, "full in", got.Left)
		}
		if name == "at full" && got.Left != 0 {
			t.Error(name, "a full disk has no time left, got", got.Left)
		}
	}
}

func TestFR_METRIC_08_L8_1_ASawtoothIsNotAForecast(t *testing.T) {
	for _, period := range []int{5, 17, 30, 59, 60, 61, 90, 120, 180, 300} {
		for _, amplitude := range []float64{2, 10, 25} {
			for phase := 0; phase < period; phase += 1 + period/20 {
				for _, minutes := range []int{360, 120} {
					if minutes < period+period/2 {
						continue
					}
					got := fit("/", line(minutes, func(m int) float64 { return 70 + amplitude*float64((m+phase)%period)/float64(period) }))
					if got.Trusted {
						t.Fatalf("period %d min, amplitude %.0f, phase %d, %d points: forecast %.1f h", period, amplitude, phase, minutes, got.Left.Hours())
					}
				}
			}
		}
	}
}

func TestFR_METRIC_08_L8_1_ABurstThatIsNotSpreadOutIsNotAForecast(t *testing.T) {
	for _, long := range []int{1, 5, 10, 20, 30, 38} {
		for ago := 0; ago+long < 360; ago++ {
			for _, height := range []float64{5, 25} {
				start := 360 - ago - long
				stays := func(m int) float64 { return 70 + height*min(max(float64(m-start)/float64(long), 0), 1) }
				if got := fit("/", line(360, stays)); got.Trusted {
					t.Fatalf("a %d minute burst of %.0f%% that ended %d minutes ago: forecast %.1f h", long, height, ago, got.Left.Hours())
				}
				gone := func(m int) float64 {
					if m >= start+long && ago > 0 {
						return 70
					}
					return stays(m)
				}
				if got := fit("/", line(360, gone)); got.Trusted {
					t.Fatalf("a %d minute backup of %.0f%% removed %d minutes ago: forecast %.1f h", long, height, ago, got.Left.Hours())
				}
			}
		}
	}
}

func TestFR_METRIC_08_L8_1_TheSlowerOfTheWindowAndItsRecentHalfIsTheRate(t *testing.T) {
	slowed := fit("/", line(360, func(m int) float64 { return 50 + 6*float64(min(m, 180))/60 + float64(max(m-180, 0))/60 }))
	if h := slowed.Left.Hours(); math.Abs(h-(100-71)/1.0) > 1 {
		t.Error("growth that slowed is judged by the slower recent half, got", h)
	}
	faster := fit("/", line(360, func(m int) float64 { return 50 + float64(min(m, 180))/60 + 6*float64(max(m-180, 0))/60 }))
	if h := faster.Left.Hours(); h < (100-71)/6.0+1 {
		t.Error("growth that sped up is judged by the whole window, got", h)
	}
	stopped := fit("/", line(360, func(m int) float64 { return 50 + 8*float64(min(m, 170))/60 }))
	if stopped.Left != never {
		t.Error("growth that stopped three hours ago is not full, got", stopped.Left)
	}
}

func TestFR_METRIC_08_L8_ExtremeSizesStayNumbers(t *testing.T) {
	huge := int64(math.MaxInt64)
	for name, used := range map[string]func(i int) (int64, int64){
		"the largest disk filling fast": func(i int) (int64, int64) { return huge / 400 * int64(i), huge },
		"the largest disk full":         func(int) (int64, int64) { return huge, huge },
		"the largest jumps":             func(i int) (int64, int64) { return huge * int64(i%2), huge },
		"one byte in six hours":         func(i int) (int64, int64) { return int64(i / 200), huge },
		"one byte disk":                 func(int) (int64, int64) { return 0, 1 },
	} {
		points := make([]storemetrics.DiskPoint, 360)
		for i := range points {
			points[i].TS = int64(i) * 60
			points[i].Used, points[i].Total = used(i)
			points[i].Free = points[i].Total - points[i].Used
		}
		got := fit("/", points)
		if got.Left < 0 || math.IsNaN(got.UsedPct) || got.UsedPct < 0 || got.UsedPct > 100 || got.Left != never && got.Left > forecastLimit {
			t.Error(name, got)
		}
		if name == "the largest jumps" && got.Trusted {
			t.Error("jumps are trusted", got)
		}
		if name == "one byte in six hours" && got.Left != never {
			t.Error("a byte is not a forecast of", got.Left)
		}
		if name == "the largest disk filling fast" && (!got.Trusted || got.Left > time.Hour) {
			t.Error(name, got)
		}
	}
}

func TestFR_METRIC_08_3_L8_2_TooFewPointsIsNoForecast(t *testing.T) {
	now := time.Unix(360*60, 0)
	recent := func(n int) []storemetrics.DiskPoint {
		return line(360, linear(50, 2))[360-n:]
	}
	gap := append(line(60, linear(50, 2)), recent(29)...)
	for name, c := range map[string]struct {
		points []storemetrics.DiskPoint
		known  bool
	}{
		"59 points":                  {recent(59), false},
		"60 points":                  {recent(60), true},
		"none":                       {nil, false},
		"newest older than 10 min":   {line(350, linear(50, 1)), false},
		"newest 10 min old":          {line(351, linear(50, 1)), true},
		"a gap and little after it":  {gap, false},
		"a gap and enough after it":  {append(line(60, linear(50, 2)), recent(30)...), true},
		"three hours missing inside": {append(line(90, linear(50, 1)), line(360, linear(50, 1))[270:]...), true},
	} {
		if got := judgeable(c.points, now); got != c.known {
			t.Error(name, got)
		}
	}
}

func TestFR_ALERT_05_L8_8_TheTimeLeftIsSaidInMinutesUnderTwoHoursThenHoursThenDays(t *testing.T) {
	for left, want := range map[time.Duration]string{0: "under 10 minutes", 9*time.Minute + 59*time.Second: "under 10 minutes",
		10 * time.Minute: "about 10 minutes", 16 * time.Minute: "about 20 minutes", 59 * time.Minute: "about 60 minutes",
		time.Hour: "about 60 minutes", 90 * time.Minute: "about 90 minutes", 2*time.Hour - time.Second: "about 120 minutes",
		2 * time.Hour: "about 2 hours", 150 * time.Minute: "about 3 hours", 47 * time.Hour: "about 47 hours",
		48 * time.Hour: "about 2 days", 720 * time.Hour: "about 30 days"} {
		if got := roughly(left); got != want {
			t.Errorf("%v: %q, want %q", left, got, want)
		}
	}
}

func TestFR_METRIC_08_L8_FullIsOnePercentButNeverMoreThanAGigabyte(t *testing.T) {
	for _, c := range []struct {
		used, free int64
		full, near bool
	}{
		{99 * gb, 1 * gb, true, true},
		{99*gb - 1, 1*gb + 1, false, true},
		{95 * gb, 5 * gb, false, false},
		{96 * gb, 4 * gb, false, true},
		{10000 * gb, 1 * gb, true, true},
		{10000 * gb, 1*gb + 1, false, true},
		{10000 * gb, 5 * gb, false, true},
		{10000 * gb, 5*gb + 1, false, false},
		{10000 * gb, 90 * gb, false, false},
		{0, 0, false, false},
	} {
		var f Fill
		if f.measure(c.used, c.free); f.Full != c.full || f.Near != c.near {
			t.Error(c, f.Full, f.Near)
		}
	}
}

func TestFR_METRIC_08_L8_1_AJumpAcrossAHoleInTheDataIsStillAJump(t *testing.T) {
	var points []storemetrics.DiskPoint
	for i, p := range line(360, linear(70, 0.1)) {
		switch {
		case i >= 180 && i < 240:
		case i >= 240:
			p.Used, p.Free = p.Used+10*gb, p.Free-10*gb
			points = append(points, p)
		default:
			points = append(points, p)
		}
	}
	if fit("/", points).Trusted {
		t.Error("ten points of growth between two readings an hour apart are trusted")
	}
}

func TestFR_ALERT_05_L8_8_TheUsageSaidIsRoundedNotCut(t *testing.T) {
	for v, want := range map[float64]string{76.54: "76.5%", 76.55001: "76.6%", 99.96: "100%"} {
		if got := rounded(v); got != want {
			t.Error(v, got)
		}
	}
}
