//go:build !race

package alert

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/18cygnus/hostwatch/internal/clock"
)

func TestNFR_07_L2_07_Timing_AnEvaluationOfThirtyHostsAndFiftyChecksStaysUnderTwentyMilliseconds(t *testing.T) {
	w := newWorld(t)
	w.exec("UPDATE alert_rules SET enabled = 1")
	for i := range 30 {
		h := w.host(fmt.Sprintf("h%02d", i))
		h.up = true
		if i%2 == 0 {
			h.disk, h.cpu = 99, 99
		}
	}
	for i := range 50 {
		c := w.check(fmt.Sprintf("c%02d", i), fmt.Sprintf("h%02d", i%30))
		c.runs, c.failing = true, i%2 == 0
	}
	w.wait(30 * 60e9)
	for name, tick := range map[string]bool{"tick": true, "poke": false} {
		var took []float64
		for range 200 {
			w.engine.Poke(w.hosts["h01"].id, w.reading(w.hosts["h01"]))
			since := clock.Stopwatch()
			if err := w.engine.Evaluate(context.Background(), tick); err != nil {
				t.Fatal(err)
			}
			took = append(took, since().Seconds()*1000)
		}
		slices.Sort(took)
		t.Logf("%s: median %.2f ms, p95 %.2f ms, worst %.2f ms, with %s incidents", name, took[100], took[190], took[199],
			w.column("SELECT count(*) FROM incidents")[0])
		if took[190] > 20 {
			t.Error(name, "p95 above 20 ms:", took[190])
		}
	}
}

func manyRules(t testing.TB) *world {
	t.Helper()
	w := newWorld(t)
	w.only()
	for range 200 {
		w.newRule("metric_threshold", "today", `{"metric":"cpu","op":"gt","threshold":90,"recover_for_seconds":0}`, 0)
	}
	for i := range 30 {
		w.host(fmt.Sprintf("h%02d", i)).up = true
	}
	w.wait(2 * 60e9)
	return w
}

func (w *world) hot() {
	w.t.Helper()
	for i := range 10 {
		w.host(fmt.Sprintf("h%02d", i)).cpu = 99
	}
	w.wait(2 * 60e9)
}

func (w *world) evaluateOneReport(tick bool) float64 {
	w.t.Helper()
	w.engine.Poke(w.hosts["h29"].id, w.reading(w.hosts["h29"]))
	since := clock.Stopwatch()
	w.evaluate(tick)
	return since().Seconds() * 1000
}

func TestNFR_02_K3_01_Timing_TwoHundredRulesOnThirtyHostsAreEvaluatedInMilliseconds(t *testing.T) {
	w := manyRules(t)
	measure := func(state string, most float64) {
		for name, tick := range map[string]bool{"tick": true, "poke": false} {
			var took []float64
			for range 40 {
				took = append(took, w.evaluateOneReport(tick))
			}
			slices.Sort(took)
			t.Logf("%s, %s: median %.2f ms, p95 %.2f ms, with %s incidents", state, name, took[20], took[38],
				w.column("SELECT count(*) FROM incidents")[0])
			if took[20] > most {
				t.Errorf("%s, %s: median %.2f ms, above %.0f ms", state, name, took[20], most)
			}
		}
	}
	measure("calm", 25)
	w.hot()
	measure("2000 alerts open", 60)
}

func BenchmarkNFR_02_K3_01_TwoHundredRulesOnThirtyHosts(b *testing.B) {
	w := manyRules(b)
	for _, state := range []string{"calm", "open2000"} {
		if state != "calm" {
			w.t = b
			w.hot()
		}
		for _, tick := range []bool{true, false} {
			b.Run(fmt.Sprintf("%s/tick=%v", state, tick), func(b *testing.B) {
				w.t = b
				for b.Loop() {
					w.evaluateOneReport(tick)
				}
			})
		}
	}
}
