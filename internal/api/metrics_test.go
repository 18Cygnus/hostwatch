package api

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"math/rand/v2"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/ingest"
	"github.com/18cygnus/hostwatch/internal/proto"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

type charts struct {
	*world
	t    *testing.T
	user cred
}

func newCharts(t *testing.T, later time.Duration) charts {
	t.Helper()
	w := newWorld(t, hubURL)
	w.clock.Advance(later)
	log := slog.New(slog.DiscardHandler)
	handlers := AccountHandlers(w.auth, w.clock, log)
	maps.Copy(handlers, InventoryHandlers(w.db, nil, nil, w.clock, log))
	w.handler = w.serve(log, handlers)
	_, viewer := w.people(t)
	return charts{w, t, viewer}
}

func (c charts) now() int64 { return c.clock.Now().Unix() }

func (c charts) host(n int) string {
	c.t.Helper()
	c.exec(c.t, "INSERT INTO hosts (id, name, agent_secret_hash) VALUES (?, ?, ?)", testkit.HostID(n), fmt.Sprintf("h%d", n), fmt.Sprintf("%064d", n))
	return testkit.HostID(n)
}

func (c charts) metrics(query string, args ...any) {
	c.t.Helper()
	if err := c.db.Metrics.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
		_, err := tx.Exec(query, args...)
		return err
	}); err != nil {
		c.t.Fatal(query, err)
	}
}

func (c charts) seen(host string, at int64) {
	c.t.Helper()
	c.metrics(`INSERT INTO host_presence (host_id, first_seen_at, last_seen_at, reported_interval_seconds) VALUES (?, 1, ?, 15)
		ON CONFLICT (host_id) DO UPDATE SET last_seen_at = excluded.last_seen_at`, host, at)
}

func (c charts) sample(host string, ts int64, cpu, tx any) {
	c.t.Helper()
	c.metrics("INSERT INTO host_samples (host_id, ts, agent_ts, cpu_pct, net_tx_bps) VALUES (?1, ?2, ?2, ?3, ?4)", host, ts, cpu, tx)
}

func (c charts) rollup() {
	c.t.Helper()
	ctx, w, now := context.Background(), c.db.Metrics.Writer, c.now()
	if err := storemetrics.RollupMinutes(ctx, w, now, now-48*3600); err != nil {
		c.t.Fatal(err)
	}
	if err := storemetrics.RollupHours(ctx, w, now, now-14*86400); err != nil {
		c.t.Fatal(err)
	}
}

func (c charts) get(path, url string) *httptest.ResponseRecorder {
	c.t.Helper()
	return c.call(c.t, path, request{method: "GET", url: url, as: c.user})
}

func (c charts) series(host, metric, span string) seriesView {
	c.t.Helper()
	return into[seriesView](c.t, c.get("/api/v1/hosts/{host_id}/series", "/api/v1/hosts/"+host+"/series?metric="+metric+"&range="+span), 200)
}

func filled(values []*float64) (at []int) {
	for i, v := range values {
		if v != nil {
			at = append(at, i)
		}
	}
	return at
}

func total(values []*float64) (sum float64) {
	for _, v := range values {
		if v != nil {
			sum += *v
		}
	}
	return sum
}

var ranges = []struct {
	name, source string
	points, step int
}{{"1h", "samples", 60, 60}, {"24h", "rollup_1m", 96, 900}, {"7d", "rollup_1h", 84, 7200}}

func TestFR_METRIC_06_1_H3_05_EveryRangeHasItsFixedPointsAndANewHostIsAllNull(t *testing.T) {
	c := newCharts(t, 1234*time.Second)
	host := c.host(1)
	for _, r := range ranges {
		v := c.series(host, "cpu_pct,samples,disk_used_bytes", r.name)
		if len(v.Buckets) != r.points || int(v.Points) != r.points || int(v.StepSeconds) != r.step || v.Source != r.source || v.NoDataSince != nil {
			t.Fatalf("%s: %+v", r.name, v)
		}
		if !v.From.Equal(v.Buckets[0]) || v.To.Sub(v.From) != time.Duration(r.points*r.step)*time.Second || v.From.Unix()%int64(r.step) != 0 {
			t.Fatal(r.name, v.From, v.To)
		}
		if len(v.Series) != 3 || v.Series[0].Metric != "cpu_pct" || v.Series[0].Unit != "percent" || v.Series[1].Expected != int64(r.step/15) || v.Series[2].Unit != "bytes" {
			t.Fatalf("%s: %+v", r.name, v.Series)
		}
		for _, s := range v.Series {
			if len(s.Avg) != r.points || len(s.Max) != r.points || len(filled(s.Avg)) != 0 || len(filled(s.Max)) != 0 {
				t.Fatal(r.name, s.Metric, "has data", filled(s.Avg))
			}
		}
	}
}

func TestFR_METRIC_06_4_OtherRangesAndMetricsAre400(t *testing.T) {
	c := newCharts(t, 0)
	host := c.host(1)
	for _, query := range []string{"metric=cpu_pct", "metric=cpu_pct&range=2h", "metric=cpu_pct&range=1H", "range=1h", "metric=&range=1h", "metric=cpu_pct,ram&range=1h"} {
		rec := c.get("/api/v1/hosts/{host_id}/series", "/api/v1/hosts/"+host+"/series?"+query)
		if rec.Code != 400 || code(rec) != "bad_request" {
			t.Error(query, rec.Code, rec.Body)
		}
	}
	into[any](t, c.get("/api/v1/hosts/{host_id}/series", "/api/v1/hosts/"+testkit.HostID(2)+"/series?metric=cpu_pct&range=1h"), 404)
	for _, query := range []string{"points=9", "points=121", "points=x", "range=30d", "metric=ram"} {
		if rec := c.get("/api/v1/metrics/sparklines", "/api/v1/metrics/sparklines?"+query); rec.Code != 400 {
			t.Error(query, rec.Code, rec.Body)
		}
	}
}

func TestFR_METRIC_06_2_H3_05_AHostDownForTwentyMinutesLeavesNullsNotZeros(t *testing.T) {
	c := newCharts(t, 3*time.Hour)
	host, last := c.host(1), c.now()-1200
	for ts := last - 7200; ts <= last; ts += 15 {
		c.sample(host, ts, 0, 10)
	}
	c.seen(host, last)
	c.rollup()
	hour := c.series(host, "cpu_pct,net_tx_bps", "1h")
	if got := filled(hour.Series[0].Avg); len(got) != 41 || got[0] != 0 || got[40] != 40 || *hour.Series[0].Avg[40] != 0 || *hour.Series[1].Avg[40] != 10 {
		t.Fatal(got)
	}
	if hour.NoDataSince == nil || hour.NoDataSince.Unix() != last {
		t.Fatal("no_data_since", hour.NoDataSince)
	}
	day := c.series(host, "cpu_pct", "24h")
	if got := filled(day.Series[0].Avg); len(got) == 0 || got[len(got)-1] != 94 || day.NoDataSince == nil {
		t.Fatal(got, day.NoDataSince)
	}
	c.seen(host, c.now())
	if v := c.series(host, "cpu_pct", "1h"); v.NoDataSince != nil {
		t.Fatal("a host that still calls in is not down", v.NoDataSince)
	}
}

func TestFR_METRIC_06_H3_05_SamplesLandInTheBucketThatStartsAtOrBeforeThem(t *testing.T) {
	c := newCharts(t, 10*24*time.Hour+3*time.Hour+90*time.Second)
	for i, r := range ranges {
		host := c.host(i)
		c.seen(host, c.now())
		buckets := c.series(host, "cpu_pct", r.name).Buckets
		edge := buckets[len(buckets)-10].Unix()
		c.sample(host, edge-1, 10, nil)
		c.sample(host, edge, 20, nil)
		c.sample(host, edge+int64(r.step)-1, 40, nil)
		c.sample(host, edge+int64(r.step), 80, nil)
		c.metrics("DELETE FROM metrics_meta")
		c.rollup()
		if r.name == "7d" {
			c.metrics("DELETE FROM metrics_meta WHERE key = 'rollup_1m.watermark'")
		}
		v := c.series(host, "cpu_pct", r.name).Series[0]
		n := len(v.Avg)
		if *v.Avg[n-11] != 10 || *v.Avg[n-10] != 30 || *v.Max[n-10] != 40 || *v.Avg[n-9] != 80 || len(filled(v.Avg)) != 3 {
			t.Fatal(r.name, filled(v.Avg))
		}
		c.metrics("DELETE FROM host_samples")
		c.metrics("DELETE FROM host_rollups_1m")
		c.metrics("DELETE FROM host_rollups_1h")
	}
}

func (c charts) agent(host string) (push func(received, sent, from, to, step int64)) {
	c.t.Helper()
	service, err := ingest.New(context.Background(), c.db, c.clock, slog.New(slog.DiscardHandler))
	if err != nil {
		c.t.Fatal(err)
	}
	return func(received, sent, from, to, step int64) {
		ram := int64(1)
		r := &proto.PushRequest{ProtocolVersion: 1, AgentVersion: "0.1.0", SentAt: time.Unix(sent, 0), IntervalSeconds: int(step),
			Host: proto.HostInfo{Hostname: "h", Cores: 1, RAMTotalBytes: &ram}}
		for ts := from; ts < to; ts += step {
			cpu := 5.0
			r.Samples = append(r.Samples, proto.Sample{TS: time.Unix(ts, 0), CPUPct: &cpu})
		}
		if _, err := service.Push(context.Background(), host, "192.0.2.1", time.Unix(received, 0), r); err != nil {
			c.t.Fatal(err)
		}
	}
}

func TestFR_METRIC_06_H3_05_AShiftedClockAndAPausedHostStillChart(t *testing.T) {
	c := newCharts(t, 3*time.Hour)
	host := c.host(1)
	c.exec(t, "UPDATE hosts SET paused_at = 1")
	push, now := c.agent(host), c.now()
	behind := now - 3600
	push(now, behind, behind-300, behind, 15)
	v := c.series(host, "samples", "1h")
	if got := filled(v.Series[0].Avg); !slices.Equal(got, []int{55, 56, 57, 58, 59}) || total(v.Series[0].Avg) != 20 {
		t.Fatal(got, total(v.Series[0].Avg))
	}
}

func TestFR_METRIC_03_H3_09_The24hAnd7dChartsHoldABufferSentAfterAnOutage(t *testing.T) {
	for name, outage := range map[string]struct{ step, length int64 }{"5 minutes": {15, 300}, "20 minutes": {60, 1200}} {
		t.Run(name, func(t *testing.T) {
			c := newCharts(t, 3*time.Hour+2*time.Minute)
			host, now := c.host(1), c.now()
			push := c.agent(host)
			gone := now - 120 - outage.length
			push(gone, gone, gone-600, gone, outage.step)
			c.rollup()
			c.clock.Advance(2 * time.Hour)
			c.rollup()
			c.clock.Advance(-2 * time.Hour)
			push(now, now, gone, gone+outage.length, outage.step)
			c.clock.Advance(2 * time.Hour)
			c.rollup()
			want := float64((600 + outage.length) / outage.step)
			for _, span := range []string{"24h", "7d"} {
				v := c.series(host, "samples", span)
				if got := total(v.Series[0].Avg); got != want {
					t.Fatalf("%s holds %v samples, want %v", span, got, want)
				}
			}
		})
	}
}

func TestFR_METRIC_06_AnExtremeLoadDoesNotBreakTheAnswer(t *testing.T) {
	c := newCharts(t, 3*time.Hour)
	host := c.host(1)
	c.seen(host, c.now())
	for i := range int64(8) {
		c.metrics("INSERT INTO host_samples (host_id, ts, agent_ts, load1, cpu_pct) VALUES (?1, ?2, ?2, 1e308, 7)", host, c.now()-4000-i*15)
	}
	c.rollup()
	for _, r := range ranges {
		v := c.series(host, "load1,cpu_pct", r.name)
		if r.name != "1h" && total(v.Series[1].Avg) == 0 {
			t.Fatal(r.name, "no data")
		}
		for _, value := range append(v.Series[0].Avg, v.Series[0].Max...) {
			if value != nil && math.IsInf(*value, 0) {
				t.Fatal(r.name)
			}
		}
		into[sparklineView](t, c.get("/api/v1/metrics/sparklines", "/api/v1/metrics/sparklines?metric=load1&range="+r.name), 200)
	}
}

func TestFR_METRIC_06_SparklinesCoverTheHostsInScope(t *testing.T) {
	c := newCharts(t, 3*time.Hour)
	c.exec(t, "INSERT INTO groups (id, name) VALUES ('grp_01AAAAAAAAAAAAAAAAAAAAAAAA', 'db')")
	a, b := c.host(1), c.host(2)
	c.exec(t, "UPDATE hosts SET group_id = 'grp_01AAAAAAAAAAAAAAAAAAAAAAAA' WHERE id = ?", b)
	c.sample(a, c.now()-30, 30, nil)
	c.sample(b, c.now()-30, 60, nil)
	spark := func(query string) sparklineView {
		return into[sparklineView](t, c.get("/api/v1/metrics/sparklines", "/api/v1/metrics/sparklines?"+query), 200)
	}
	v := spark("")
	if v.Metric != "cpu_pct" || v.Range != "24h" || v.Points != 40 || v.StepSeconds != 2160 || len(v.Hosts) != 2 || len(v.Hosts[a]) != 40 {
		t.Fatalf("%+v", v)
	}
	for _, points := range []int{10, 70, 120} {
		for _, r := range ranges {
			v := spark(fmt.Sprintf("range=%s&points=%d", r.name, points))
			if len(v.Hosts[a]) != points || v.To.Sub(v.From) != time.Duration(int64(points)*v.StepSeconds)*time.Second {
				t.Fatal(points, r.name, len(v.Hosts[a]), v.From, v.To)
			}
		}
	}
	hour := spark("range=1h&points=60")
	if got := filled(hour.Hosts[a]); !slices.Equal(got, []int{59}) || *hour.Hosts[a][59] != 30 || *hour.Hosts[b][59] != 60 {
		t.Fatal(got)
	}
	for query, want := range map[string][]string{
		"group_id=grp_01AAAAAAAAAAAAAAAAAAAAAAAA": {b},
		"host_id=" + a:           {a},
		"host_id=" + a + "," + b: {a, b},
		"host_id=" + a + "&group_id=grp_01AAAAAAAAAAAAAAAAAAAAAAAA": {},
	} {
		if got := slices.Sorted(maps.Keys(spark(query).Hosts)); !slices.Equal(got, want) {
			t.Error(query, got, want)
		}
	}
}

func (c charts) summary(query string) summaryView {
	c.t.Helper()
	return into[summaryView](c.t, c.get("/api/v1/hosts/summary", "/api/v1/hosts/summary?"+query), 200)
}

func (c charts) incident(n int, host, urgency, status string) {
	c.t.Helper()
	severity := "warn"
	if urgency == "wake" {
		severity = "crit"
	}
	c.exec(c.t, `INSERT INTO incidents (id, rule_name, rule_kind, urgency, severity, dedup_key, subject_type, host_id, title, status, acked_at, resolved_at, resolve_reason)
		VALUES (?1, 'r', 'k', ?2, ?3, ?1, 'host', ?4, 'Disk almost full', ?5, iif(?5 = 'ack', 1, NULL), iif(?5 = 'resolved', 1, NULL), iif(?5 = 'resolved', 'recovered', NULL))`,
		fmt.Sprintf("inc_%026d", n), urgency, severity, host, status)
}

func TestFR_METRIC_07_1_TheDemoFleet(t *testing.T) {
	c := newCharts(t, time.Hour)
	for n := range 12 {
		host := c.host(n)
		if n == 11 {
			c.seen(host, c.now()-600)
			c.sample(host, c.now()-600, 100, 999_999)
			continue
		}
		c.seen(host, c.now())
		tx := 3_409_090
		if n == 0 {
			tx += 37_500_000 - 11*3_409_090
		}
		c.sample(host, c.now()-600, 1, 1)
		c.sample(host, c.now()-5, 34+n, tx)
	}
	c.incident(1, testkit.HostID(3), "today", "open")
	c.incident(2, testkit.HostID(4), "today", "ack")
	c.incident(3, testkit.HostID(5), "log", "open")
	c.incident(4, testkit.HostID(6), "wake", "resolved")
	got := c.summary("")
	if got.Total != 12 || got.Healthy != 9 || got.Warning != 2 || got.Down != 1 || got.Pending != 0 || got.Paused != 0 ||
		got.AvgCPU == nil || *got.AvgCPU != 39 || got.Egress*8/1e6 != 300 {
		t.Fatalf("%+v %v", got, *got.AvgCPU)
	}
}

func TestFR_METRIC_07_2_3_H3_07_PausedSilentAndEmptyHostsDoNotPullTheAveragesDown(t *testing.T) {
	c := newCharts(t, time.Hour)
	if got := c.summary(""); got != (summaryView{}) {
		t.Fatalf("%+v", got)
	}
	paused, never, offline, unmeasured, measured, waking := c.host(1), c.host(2), c.host(3), c.host(4), c.host(5), c.host(6)
	c.exec(t, "UPDATE hosts SET paused_at = 1 WHERE id = ?", paused)
	c.seen(paused, c.now())
	c.sample(paused, c.now(), 100, 1000)
	c.seen(offline, c.now()-46)
	c.sample(offline, c.now()-46, 100, 1000)
	c.seen(unmeasured, c.now()-45)
	c.sample(unmeasured, c.now()-45, nil, nil)
	got := c.summary("")
	if got.Total != 5 || got.Paused != 1 || got.Pending != 3 || got.Down != 1 || got.Healthy != 1 || got.AvgCPU != nil || got.Egress != 0 {
		t.Fatalf("%+v", got)
	}
	c.seen(measured, c.now())
	c.sample(measured, c.now(), 50, 7)
	c.seen(waking, c.now())
	c.sample(waking, c.now(), 10, 3)
	c.incident(1, waking, "wake", "open")
	got = c.summary("")
	if got.Total != 5 || got.Pending != 1 || got.Down != 2 || got.Healthy != 2 || got.AvgCPU == nil || *got.AvgCPU != 30 || got.Egress != 10 {
		t.Fatalf("%+v", got)
	}
	_ = never

	c.exec(t, "INSERT INTO groups (id, name) VALUES ('grp_01AAAAAAAAAAAAAAAAAAAAAAAA', 'db')")
	c.exec(t, "UPDATE hosts SET group_id = 'grp_01AAAAAAAAAAAAAAAAAAAAAAAA' WHERE id IN (?, ?)", measured, waking)
	c.exec(t, "INSERT INTO tags (id, name) VALUES ('tag_01AAAAAAAAAAAAAAAAAAAAAAAA', 'a'), ('tag_01BBBBBBBBBBBBBBBBBBBBBBBB', 'b')")
	c.exec(t, "INSERT INTO host_tags (host_id, tag_id) VALUES (?1, 'tag_01AAAAAAAAAAAAAAAAAAAAAAAA'), (?1, 'tag_01BBBBBBBBBBBBBBBBBBBBBBBB'), (?2, 'tag_01AAAAAAAAAAAAAAAAAAAAAAAA')", measured, waking)
	for query, total := range map[string]int{
		"group_id=grp_01AAAAAAAAAAAAAAAAAAAAAAAA":                                       2,
		"tag_id=tag_01AAAAAAAAAAAAAAAAAAAAAAAA":                                         2,
		"tag_id=tag_01AAAAAAAAAAAAAAAAAAAAAAAA,tag_01BBBBBBBBBBBBBBBBBBBBBBBB":          1,
		"tag_id=tag_01BBBBBBBBBBBBBBBBBBBBBBBB&group_id=grp_01CCCCCCCCCCCCCCCCCCCCCCCC": 0,
	} {
		if got := c.summary(query); got.Total != total {
			t.Error(query, got.Total, total)
		}
	}
}

func TestFR_METRIC_06_3_AReportIsInTheLastHourBucketAtOnce(t *testing.T) {
	for _, second := range []time.Duration{0, 1, 14, 16, 59} {
		c := newCharts(t, time.Hour+second*time.Second)
		host := c.host(1)
		c.seen(host, c.now())
		for ts := c.now() - 300; ts <= c.now(); ts += 15 {
			c.sample(host, ts, 1, nil)
		}
		avg := c.series(host, "cpu_pct", "1h").Series[0].Avg
		if avg[len(avg)-1] == nil {
			t.Fatal("second", int(second), "the newest bucket is empty while the host reports")
		}
	}
}

func TestFR_METRIC_06_P2_04_AHugeDiskDoesNotBreakTheFleet(t *testing.T) {
	c := newCharts(t, 3*time.Hour)
	huge, small := c.host(1), c.host(2)
	for _, host := range []string{huge, small} {
		c.seen(host, c.now())
	}
	for i := range int64(60) {
		for host, bytes := range map[string]int64{huge: 2e18, small: 2000} {
			for _, ago := range []int64{300, 7200} {
				c.metrics("INSERT INTO host_samples (host_id, ts, agent_ts, disk_used_pct, disk_used_bytes, disk_total_bytes) VALUES (?1, ?2, ?2, 50, ?3, ?3 * 2)",
					host, c.now()-ago-i*15, bytes)
			}
		}
	}
	c.rollup()
	for _, r := range ranges {
		for _, host := range []string{huge, small} {
			c.series(host, "disk_used_bytes", r.name)
		}
		v := into[sparklineView](t, c.get("/api/v1/metrics/sparklines", "/api/v1/metrics/sparklines?metric=disk_used_bytes&range="+r.name), 200)
		if total(v.Hosts[huge]) < 1e18 {
			t.Fatal(r.name, total(v.Hosts[huge]))
		}
	}
}

func TestFR_METRIC_06_P2_03_TheNewestBucketHasDataAndHeartbeatsFollowTheInterval(t *testing.T) {
	for _, interval := range []int{10, 60} {
		c := newCharts(t, 10*24*time.Hour+30*time.Second)
		host := c.host(1)
		c.seen(host, c.now())
		c.metrics("UPDATE host_presence SET reported_interval_seconds = ?", interval)
		for ts := c.now() - 3*3600; ts <= c.now(); ts += int64(interval) {
			c.sample(host, ts, 1, nil)
		}
		c.rollup()
		for _, r := range ranges {
			s := c.series(host, "samples", r.name).Series[0]
			if s.Avg[r.points-1] == nil || s.Expected != int64(r.step/interval) {
				t.Fatalf("interval %d, %s: newest %v, expected_per_bucket %d", interval, r.name, s.Avg[r.points-1], s.Expected)
			}
		}
	}
}

type observation [6]*float64

const rawSamples = `SELECT ts, cpu_pct, mem_used_pct, mem_avail_pct, load1, net_rx_bps, net_tx_bps FROM host_samples WHERE host_id = ? ORDER BY ts`

var observedNames = []string{"cpu_pct", "mem_used_pct", "mem_avail_pct", "load1", "net_rx_bps", "net_tx_bps"}

func (c charts) observations(host string) (at []int64, values []observation) {
	c.t.Helper()
	if err := c.db.Metrics.Reader.Do(context.Background(), func(tx *sqlitex.Tx) error {
		rows, err := tx.Query(rawSamples, host)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var ts int64
			var v observation
			if err := rows.Scan(&ts, &v[0], &v[1], &v[2], &v[3], &v[4], &v[5]); err != nil {
				return err
			}
			at, values = append(at, ts), append(values, v)
		}
		return rows.Err()
	}); err != nil {
		c.t.Fatal(err)
	}
	return at, values
}

func close6(a, b float64) bool { return math.Abs(a-b) <= 1e-9*math.Abs(b)+1e-9 }

func TestFR_METRIC_06_H3_01_P2_02_EveryChartEqualsADirectCountOfTheRawSamples(t *testing.T) {
	c := newCharts(t, 5*24*time.Hour+17*time.Minute+23*time.Second)
	r := rand.New(rand.NewPCG(42, 7))
	host := c.host(1)
	c.seen(host, c.now())
	sometimes := func(most float64) any {
		if r.IntN(5) == 0 {
			return nil
		}
		return r.Float64() * most
	}
	for ts := c.now() - 34*3600; ts < c.now(); ts += 5 + r.Int64N(90) {
		var total, available any
		if r.IntN(6) > 0 {
			total, available = 8<<30, r.Int64N(8<<30)
		}
		whole := func(v any) any {
			if f, ok := v.(float64); ok {
				return int64(f)
			}
			return nil
		}
		c.metrics(`INSERT INTO host_samples (host_id, ts, agent_ts, cpu_pct, load1, mem_total_bytes, mem_available_bytes, net_rx_bps, net_tx_bps)
			VALUES (?1, ?2, ?2, ?3, ?4, ?5, ?6, ?7, ?8)`, host, ts, sometimes(100), sometimes(9), total, available, whole(sometimes(1e6)), whole(sometimes(1e8)))
	}
	c.rollup()
	at, values := c.observations(host)
	closed := (c.now() - 60) / 60 * 60
	visible := map[string]int64{"1h": math.MaxInt64, "24h": closed, "7d": closed / 3600 * 3600}
	for _, span := range ranges {
		v := c.series(host, strings.Join(observedNames, ",")+",samples", span.name)
		filledBuckets := 0
		for b, start := range v.Buckets {
			var sum, most, n [6]float64
			total := 0.0
			for i, ts := range at {
				if ts < start.Unix() || ts >= start.Unix()+v.StepSeconds || ts >= visible[span.name] {
					continue
				}
				total++
				for m, value := range values[i] {
					if value != nil {
						if n[m] == 0 || *value > most[m] {
							most[m] = *value
						}
						sum[m], n[m] = sum[m]+*value, n[m]+1
					}
				}
			}
			if got := v.Series[6].Avg[b]; (got == nil) != (total == 0) || got != nil && *got != total {
				t.Fatal(span.name, "samples in bucket", b, got, total)
			}
			if total > 0 {
				filledBuckets++
			}
			for m, name := range observedNames {
				avg, peak := v.Series[m].Avg[b], v.Series[m].Max[b]
				if (avg == nil) != (n[m] == 0) || avg != nil && !close6(*avg, sum[m]/n[m]) {
					t.Fatal(span.name, name, "average of bucket", b, avg, sum[m]/n[m], n[m])
				}
				if name == "mem_avail_pct" && span.name != "1h" {
					continue
				}
				if (peak == nil) != (n[m] == 0) || peak != nil && !close6(*peak, most[m]) {
					t.Fatal(span.name, name, "max of bucket", b, peak, most[m])
				}
			}
		}
		if filledBuckets < 10 {
			t.Fatal(span.name, "only", filledBuckets, "buckets to compare")
		}
	}
}
