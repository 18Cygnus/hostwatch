package api

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/proto"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func (c charts) disks(host string, ts int64, used map[string]int64) {
	c.t.Helper()
	if err := c.db.Metrics.Writer.Do(c.t.Context(), func(tx *sqlitex.Tx) error {
		var disks []proto.Disk
		for mount, n := range used {
			disks = append(disks, proto.Disk{Mount: mount, TotalBytes: 100, UsedBytes: &n})
		}
		return storemetrics.InsertDisks(c.t.Context(), tx, host, ts, disks)
	}); err != nil {
		c.t.Fatal(err)
	}
}

func seriesAvg(t *testing.T, v seriesView, metric string) (out []float64) {
	t.Helper()
	i := slices.IndexFunc(v.Series, func(s metricSeries) bool { return s.Metric == metric })
	if i < 0 {
		t.Fatal("no series", metric)
	}
	for _, value := range v.Series[i].Avg {
		if value != nil {
			out = append(out, *value)
		}
	}
	return out
}

func TestFR_METRIC_06_ARY118_TheDiskSeriesOfOneMountComesFromItsMinutePoints(t *testing.T) {
	c := newCharts(t, 10*24*time.Hour)
	host, other := c.host(1), c.host(2)
	start := c.now() - c.now()%7200
	for ts := start - 3*3600; ts <= start; ts += 60 {
		c.disks(host, ts, map[string]int64{"/": 20, "/data disk?&": 60, "/var": 90})
		c.disks(other, ts, map[string]int64{"/": 77})
		c.metrics("INSERT INTO host_samples (host_id, ts, agent_ts, cpu_pct, disk_used_pct, disk_used_bytes) VALUES (?1, ?2, ?2, 5, 99, 99)", host, ts)
	}
	c.seen(host, start)
	c.rollup()
	for span, points := range map[string]int{"1h": 60, "24h": 96, "7d": 84} {
		for mount, want := range map[string]float64{"%2F": 20, "%2Fdata+disk%3F%26": 60, "%2Fvar": 90} {
			v := c.series(host, "cpu_pct,disk_used_pct,disk_used_bytes&mount="+mount, span)
			pct, bytes := seriesAvg(t, v, "disk_used_pct"), seriesAvg(t, v, "disk_used_bytes")
			if len(pct) == 0 || pct[0] != want || slices.Max(pct) != want || len(bytes) == 0 || bytes[0] != want || len(v.Buckets) != points {
				t.Error(span, mount, pct, bytes, len(v.Buckets))
			}
			if span == "24h" && (len(pct) < 12 || len(pct) > 13) {
				t.Error("three hours of points fill", len(pct), "buckets of 24h")
			}
			if span == "7d" && len(pct) > 3 {
				t.Error("three hours of points fill", len(pct), "buckets of 7d")
			}
			if cpu := seriesAvg(t, v, "cpu_pct"); len(cpu) != 0 && cpu[0] != 5 {
				t.Error("cpu changed with a mount", cpu)
			}
		}
		if got := seriesAvg(t, c.series(host, "disk_used_pct&mount=%2Fgone", span), "disk_used_pct"); len(got) != 0 {
			t.Error(span, "a mount never reported has points", got)
		}
		if got := seriesAvg(t, c.series(host, "disk_used_pct&mount=", span), "disk_used_pct"); len(got) != 0 {
			t.Error(span, "an empty mount reads the fullest disk", got)
		}
		if got := seriesAvg(t, c.series(host, "disk_used_pct", span), "disk_used_pct"); len(got) == 0 || got[0] != 99 {
			t.Error(span, "without a mount it is still the fullest disk", got)
		}
	}
}

func TestFR_METRIC_08_ARY118_HostsSayWhichDisksComeFromTheFileManager(t *testing.T) {
	f := newFleet(t)
	id := f.enroll(t, f.invite(t, ""), "db").HostID
	if err := f.db.Metrics.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
		return storemetrics.InsertDisks(t.Context(), tx, id, f.clock.Now().Unix(), []proto.Disk{
			{Mount: "/", TotalBytes: 100, UsedBytes: new(int64(10))}, {Mount: "/run/media/arya/WD", TotalBytes: 100, UsedBytes: new(int64(99))}})
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.push(t, id); err != nil {
		t.Fatal(err)
	}
	said := map[string]bool{}
	for _, d := range f.host(t, id).Latest.Disks {
		said[d.Mount] = d.FileManager
	}
	if !said["/run/media/arya/WD"] || said["/"] {
		t.Fatal(said)
	}
	body := f.get(t, "/api/v1/hosts/{host_id}", "/api/v1/hosts/"+id, f.viewer).Body.String()
	if strings.Count(body, `"file_manager":true`) != 1 || strings.Contains(body, `"file_manager":false`) {
		t.Fatal(body)
	}
}

func TestFR_METRIC_06_ARY118_TheSeriesOfOneMountHasTheAverageAndTheHighestOfEachBucket(t *testing.T) {
	c := newCharts(t, 10*24*time.Hour)
	host := c.host(1)
	start := c.now() - c.now()%7200 - 7200
	for i, used := range []int64{20, 60, 40} {
		c.disks(host, start+int64(i)*60, map[string]int64{"/data": used})
	}
	c.seen(host, start)
	for _, span := range []string{"24h", "7d"} {
		s := c.series(host, "disk_used_pct&mount=%2Fdata", span).Series[0]
		i := slices.IndexFunc(s.Avg, func(v *float64) bool { return v != nil })
		if i < 0 || *s.Avg[i] != 40 || *s.Max[i] != 60 {
			t.Error(span, i, s.Avg, s.Max)
		}
	}
}
