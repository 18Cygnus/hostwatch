package alert

import (
	"testing"

	"github.com/18cygnus/hostwatch/internal/store/readmodel"
)

func TestFR_ALERT_04_A7_AValueAtTheClearLevelHasRecovered(t *testing.T) {
	level := func(v float64) *float64 { return &v }
	above := func(clear *float64) *MetricThresholdParams {
		return &MetricThresholdParams{Metric: "cpu", Op: "gt", Threshold: 85, Clear: clear}
	}
	below := func(clear *float64) *MetricThresholdParams {
		return &MetricThresholdParams{Metric: "mem_available", Op: "lt", Threshold: 10, Clear: clear}
	}
	for _, c := range []struct {
		params            *MetricThresholdParams
		value             float64
		breached, cleared bool
	}{
		{above(level(75)), 85.1, true, false},
		{above(level(75)), 85, false, false},
		{above(level(75)), 75.1, false, false},
		{above(level(75)), 75, false, true},
		{above(level(75)), 0, false, true},
		{above(nil), 85, false, true},
		{above(nil), 85.1, true, false},
		{below(level(15)), 9.9, true, false},
		{below(level(15)), 10, false, false},
		{below(level(15)), 14.9, false, false},
		{below(level(15)), 15, false, true},
		{below(level(15)), 100, false, true},
		{below(nil), 10, false, true},
		{below(nil), 9.9, true, false},
	} {
		latest := &readmodel.Latest{CPUPct: &c.value, MemAvailPct: &c.value}
		value, breached := c.params.Breach(latest)
		again, cleared := c.params.Cleared(latest)
		if value != c.value || again != c.value || breached != c.breached || cleared != c.cleared {
			t.Error(c.params.Op, c.params.Clear != nil, c.value, "breached", breached, "cleared", cleared)
		}
	}
	for _, p := range []*MetricThresholdParams{above(nil), below(nil), {Metric: "disk", Op: "gt", Threshold: 90}} {
		if _, breached := p.Breach(&readmodel.Latest{}); breached {
			t.Error(p.Metric, "breached without a value")
		}
		if _, cleared := p.Cleared(&readmodel.Latest{}); cleared {
			t.Error(p.Metric, "recovered without a value")
		}
	}
}
