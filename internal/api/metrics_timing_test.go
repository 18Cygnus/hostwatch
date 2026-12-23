//go:build !race

package api

import (
	"slices"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

func TestNFR_06_H3_06_Timing_ReadsOnFullRetentionStayUnder200ms(t *testing.T) {
	c := newCharts(t, time.Hour)
	if err := testkit.Fill(t.Context(), c.db, c.clock.Now(), 30, testkit.FullRetention); err != nil {
		t.Fatal(err)
	}
	p95 := func(name string, urls []string) {
		t.Helper()
		var took []time.Duration
		for _, url := range urls {
			sw := clock.Stopwatch()
			rec := c.do(request{method: "GET", url: url, as: c.user})
			took = append(took, sw())
			if rec.Code != 200 {
				t.Fatal(url, rec.Code, rec.Body)
			}
			c.clock.Advance(2 * time.Second)
		}
		slices.Sort(took)
		worst := took[len(took)*95/100]
		t.Log(name, "p95", worst, "median", took[len(took)/2], "of", len(took))
		if worst > 200*time.Millisecond {
			t.Error(name, "p95", worst)
		}
	}
	for _, r := range ranges {
		var urls []string
		for n := range 90 {
			urls = append(urls, "/api/v1/hosts/"+testkit.HostID(n%30)+"/series?range="+r.name+
				"&metric=cpu_pct,mem_used_pct,load1,net_rx_bps,net_tx_bps,disk_used_pct,samples")
		}
		p95("series "+r.name, urls)
		series := c.series(testkit.HostID(7), "samples", r.name)
		if got := len(filled(series.Series[0].Avg)); got < r.points-12 {
			t.Fatal(r.name, "only", got, "buckets have data")
		}
		p95("sparklines "+r.name, slices.Repeat([]string{"/api/v1/metrics/sparklines?range=" + r.name}, 40))
	}
	p95("summary", slices.Repeat([]string{"/api/v1/hosts/summary"}, 100))
}
