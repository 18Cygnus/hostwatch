//go:build !race

package alert

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/18cygnus/hostwatch/internal/clock"
)

func TestNFR_07_L8_5_Timing_ForecastingThirtyHostsOfTwentyMountsHoldsNeitherTheWriterNorAnEvaluation(t *testing.T) {
	w := newWorld(t)
	w.only("disk_will_fill")
	w.exec("UPDATE alert_rules SET for_seconds = 0")
	for i := range 30 {
		h := w.host(fmt.Sprintf("h%02d", i))
		h.up = true
		for m := range 20 {
			w.history(h, fmt.Sprintf("/m%02d", m), 360, func(ago float64) float64 { return 90 - float64(2*(m%3))*ago })
		}
	}
	w.wait(90 * 1e9)
	done := make(chan struct{})
	var forecasts, writes []float64
	go func() {
		defer close(done)
		for range 5 {
			since := clock.Stopwatch()
			if err := w.engine.Forecast(context.Background()); err != nil {
				t.Error(err)
			}
			forecasts = append(forecasts, since().Seconds()*1000)
		}
	}()
	var evaluations []float64
	for running := true; running; {
		since := clock.Stopwatch()
		w.metric("UPDATE host_presence SET last_seen_at = last_seen_at WHERE host_id = 'nobody'")
		writes = append(writes, since().Seconds()*1000)
		since = clock.Stopwatch()
		if err := w.engine.Evaluate(context.Background(), true); err != nil {
			t.Fatal(err)
		}
		evaluations = append(evaluations, since().Seconds()*1000)
		select {
		case <-done:
			running = false
		default:
		}
	}
	slices.Sort(forecasts)
	slices.Sort(writes)
	slices.Sort(evaluations)
	p95 := func(v []float64) float64 { return v[len(v)*95/100] }
	t.Logf("forecast of 216000 points: median %.0f ms, worst %.0f ms; %d evaluations p95 %.2f ms; %d writes p95 %.2f ms",
		forecasts[2], forecasts[4], len(evaluations), p95(evaluations), len(writes), p95(writes))
	if p95(evaluations) > 20 || p95(writes) > 100 || forecasts[4] > 20000 {
		t.Error("too slow")
	}
	if got := w.column("SELECT count(*) FROM incidents")[0]; got != "180" {
		t.Error("incidents", got)
	}
}
