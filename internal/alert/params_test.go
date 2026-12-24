package alert

import (
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"maps"
	"slices"
	"testing"
)

func apply(t *testing.T, p Params, body string) (bad []string) {
	t.Helper()
	var sent map[string]jsontext.Value
	if err := jsonv2.Unmarshal([]byte(body), &sent); err != nil {
		t.Fatal(body, err)
	}
	for _, f := range Apply(p, sent) {
		bad = append(bad, f.Field+" "+f.Code)
	}
	return bad
}

func metricBase(metric, op string) string {
	return `{"metric":"` + metric + `","op":"` + op + `","threshold":50,"clear":null,"recover_for_seconds":120}`
}

func TestFR_ALERT_03_L1_02_EveryParameterAtItsLimitAndOneBeyond(t *testing.T) {
	cases := []struct {
		kind       Kind
		body, want string
	}{
		{CheckFailing, `{"consecutive_failures":1,"recover_passes":10}`, ""},
		{CheckFailing, `{"consecutive_failures":10,"recover_passes":1}`, ""},
		{CheckFailing, `{"consecutive_failures":0}`, "params.consecutive_failures out_of_range"},
		{CheckFailing, `{"consecutive_failures":11}`, "params.consecutive_failures out_of_range"},
		{CheckFailing, `{"recover_passes":0}`, "params.recover_passes out_of_range"},
		{CheckFailing, `{"recover_passes":11}`, "params.recover_passes out_of_range"},
		{CertExpiry, `{"days_below":1}`, ""},
		{CertExpiry, `{"days_below":90}`, ""},
		{CertExpiry, `{"days_below":0}`, "params.days_below out_of_range"},
		{CertExpiry, `{"days_below":91}`, "params.days_below out_of_range"},
		{CertExpiry, `{"days_below":-5}`, "params.days_below out_of_range"},
		{CertExpiry, `{"days_below":99999}`, "params.days_below out_of_range"},
		{CertExpiry, `{"days_below":99999999999999999999}`, "params.days_below out_of_range"},
		{CertExpiry, `{"days_below":1e1}`, "params.days_below invalid_format"},
		{CertExpiry, `{"days_below":14.5}`, "params.days_below invalid_format"},
		{CertExpiry, `{"days_below":""}`, "params.days_below invalid_format"},
		{CertExpiry, `{"days_below":"14"}`, "params.days_below invalid_format"},
		{CertExpiry, `{"days_below":null}`, "params.days_below invalid_format"},
		{HostRebooted, `{"uptime_below_seconds":30}`, ""},
		{HostRebooted, `{"uptime_below_seconds":3600}`, ""},
		{HostRebooted, `{"uptime_below_seconds":29}`, "params.uptime_below_seconds out_of_range"},
		{HostRebooted, `{"uptime_below_seconds":3601}`, "params.uptime_below_seconds out_of_range"},
		{DiskForecast, `{"fills_within_hours":1,"only_above_pct":1}`, ""},
		{DiskForecast, `{"fills_within_hours":720,"only_above_pct":99}`, ""},
		{DiskForecast, `{"fills_within_hours":0}`, "params.fills_within_hours out_of_range"},
		{DiskForecast, `{"fills_within_hours":721}`, "params.fills_within_hours out_of_range"},
		{DiskForecast, `{"only_above_pct":0}`, "params.only_above_pct out_of_range"},
		{DiskForecast, `{"only_above_pct":100}`, "params.only_above_pct out_of_range"},
		{BackupStale, `{"max_age_hours":2}`, ""},
		{BackupStale, `{"max_age_hours":720}`, ""},
		{BackupStale, `{"max_age_hours":1}`, "params.max_age_hours out_of_range"},
		{BackupStale, `{"max_age_hours":721}`, "params.max_age_hours out_of_range"},
		{MetricThreshold, `{"metric":"cpu","operator":"above","threshold":1}`, ""},
		{MetricThreshold, `{"metric":"cpu","operator":"above","threshold":99,"clear_threshold":99}`, ""},
		{MetricThreshold, `{"metric":"cpu","operator":"above","threshold":99.1}`, "params.threshold out_of_range"},
		{MetricThreshold, `{"metric":"disk","operator":"above","threshold":100}`, "params.threshold out_of_range"},
		{MetricThreshold, `{"metric":"mem_available","operator":"below","threshold":100}`, ""},
		{MetricThreshold, `{"metric":"cpu","operator":"above","threshold":90.5,"clear_threshold":1}`, ""},
		{MetricThreshold, `{"metric":"disk","operator":"above","threshold":0.9}`, "params.threshold out_of_range"},
		{MetricThreshold, `{"metric":"disk","operator":"above","threshold":100.1}`, "params.threshold out_of_range"},
		{MetricThreshold, `{"metric":"disk","operator":"above","threshold":1e400}`, "params.threshold invalid_format"},
		{MetricThreshold, `{"metric":"disk","operator":"above","threshold":1e2}`, "params.threshold invalid_format"},
		{MetricThreshold, `{"metric":"disk","operator":"above","threshold":"9O"}`, "params.threshold invalid_format"},
		{MetricThreshold, `{"metric":"disk","operator":"above","threshold":"NaN"}`, "params.threshold invalid_format"},
		{MetricThreshold, `{"metric":"disk","operator":"above","threshold":null}`, "params.threshold invalid_format"},
		{MetricThreshold, `{"metric":"disk","operator":"above","threshold":-5}`, "params.threshold out_of_range"},
		{MetricThreshold, `{"metric":"disk","operator":"above","threshold":80,"clear_threshold":81}`, "params.clear_threshold out_of_range"},
		{MetricThreshold, `{"metric":"disk","operator":"above","threshold":80,"clear_threshold":0}`, "params.clear_threshold out_of_range"},
		{MetricThreshold, `{"metric":"mem_available","operator":"below","threshold":10,"clear_threshold":10}`, ""},
		{MetricThreshold, `{"metric":"mem_available","operator":"below","threshold":10,"clear_threshold":9}`, "params.clear_threshold out_of_range"},
		{MetricThreshold, `{"metric":"mem_available","operator":"above","threshold":10}`, "params.operator invalid_format"},
		{MetricThreshold, `{"metric":"cpu","operator":"below","threshold":10}`, "params.operator invalid_format"},
		{MetricThreshold, `{"metric":"load","operator":"above","threshold":10}`, "params.metric invalid_format"},
		{MetricThreshold, `{"metric":"cpu","operator":"gt","threshold":10}`, "params.operator invalid_format"},
		{MetricThreshold, `{"metric":"cpu","operator":"above","threshold":10,"recover_for_seconds":0}`, ""},
		{MetricThreshold, `{"metric":"cpu","operator":"above","threshold":10,"recover_for_seconds":7200}`, ""},
		{MetricThreshold, `{"metric":"cpu","operator":"above","threshold":10,"recover_for_seconds":-1}`, "params.recover_for_seconds out_of_range"},
		{MetricThreshold, `{"metric":"cpu","operator":"above","threshold":10,"recover_for_seconds":7201}`, "params.recover_for_seconds out_of_range"},
	}
	for _, c := range cases {
		got := apply(t, Defaults(c.kind), c.body)
		want := []string{c.want}
		if c.want == "" {
			want = nil
		}
		if !slices.Equal(got, want) {
			t.Error(c.kind, c.body, "got", got, "want", want)
		}
	}
}

func TestFR_ALERT_01_1_L1_03_AKindRefusesTheParametersOfAnother(t *testing.T) {
	every := []string{"consecutive_failures", "recover_passes", "metric", "operator", "threshold", "clear_threshold",
		"recover_for_seconds", "fills_within_hours", "only_above_pct", "days_below", "uptime_below_seconds", "max_age_hours",
		"recover_samples", "fail_count", "clear", "nonsense"}
	own := map[Kind][]string{HostOffline: nil, CheckFailing: {"consecutive_failures", "recover_passes"},
		MetricThreshold: {"metric", "operator", "threshold", "clear_threshold", "recover_for_seconds"},
		DiskForecast:    {"fills_within_hours", "only_above_pct"}, CertExpiry: {"days_below"},
		HostRebooted: {"uptime_below_seconds"}, BackupStale: {"max_age_hours"}}
	for kind, mine := range own {
		for _, name := range every {
			if slices.Contains(mine, name) {
				continue
			}
			p := Defaults(kind)
			if kind == MetricThreshold {
				p = &MetricThresholdParams{Metric: "cpu", Op: "gt", Threshold: 50}
			}
			if got := apply(t, p, `{"`+name+`":5}`); !slices.Equal(got, []string{"params." + name + " unknown_field"}) {
				t.Error(kind, name, got)
			}
		}
	}
	for missing, body := range map[string]string{
		"params.metric":    `{"operator":"above","threshold":5}`,
		"params.operator":  `{"metric":"cpu","threshold":5}`,
		"params.threshold": `{"metric":"cpu","operator":"above"}`,
	} {
		if got := apply(t, Defaults(MetricThreshold), body); !slices.Equal(got, []string{missing + " required"}) {
			t.Error(body, got)
		}
	}
}

func TestFR_ALERT_01_3_ParametersReadBackWithoutChange(t *testing.T) {
	for _, saved := range []struct {
		kind Kind
		data string
	}{
		{HostOffline, `{"recover_samples":3}`},
		{CheckFailing, `{"fail_count":4,"recover_count":5}`},
		{MetricThreshold, `{"metric":"mem_available","op":"lt","threshold":12.5,"clear":20,"recover_for_seconds":60}`},
		{MetricThreshold, metricBase("cpu", "gt")},
		{DiskForecast, `{"horizon_seconds":7200,"min_used_pct":80,"lookback_seconds":3600,"clear_horizon_seconds":50000}`},
		{CertExpiry, `{"days_left":30}`},
		{HostRebooted, `{"uptime_below_seconds":60,"auto_resolve_seconds":900}`},
	} {
		p, err := stored(saved.kind, saved.data)
		if err != nil {
			t.Fatal(err)
		}
		view, err := json.Marshal(p.View())
		if err != nil {
			t.Fatal(err)
		}
		if bad := apply(t, p, string(view)); bad != nil {
			t.Error(saved.kind, bad)
		}
		again, err := jsonv2.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		want := saved.data
		if saved.kind == DiskForecast {
			want = `{"horizon_seconds":7200,"min_used_pct":80,"lookback_seconds":3600,"clear_horizon_seconds":14400}`
		}
		if string(again) != want {
			t.Error(saved.kind, string(again), "want", want)
		}
	}
	if _, err := stored("load", `{}`); err == nil {
		t.Error("an unknown kind was read")
	}
}

func TestFR_ALERT_01_A3_APresetStartsFromTheDefaultsOfItsKind(t *testing.T) {
	for _, preset := range Presets {
		if preset.Unavailable != "" || preset.Kind == MetricThreshold {
			continue
		}
		seeded, err := preset.Decode()
		if err != nil {
			t.Fatal(err)
		}
		if got, want := Defaults(preset.Kind).View(), seeded.View(); !maps.Equal(got, want) {
			t.Error(preset.Key, got, "want", want)
		}
		got, err := jsonv2.Marshal(Defaults(preset.Kind))
		if err != nil || string(got) != preset.Params {
			t.Error(preset.Key, string(got), "want", preset.Params, err)
		}
	}
	if got := Defaults(MetricThreshold).(*MetricThresholdParams).RecoverForSeconds; got != 120 {
		t.Error("recover_for_seconds starts at", got)
	}
}
