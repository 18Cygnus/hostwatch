package config

import (
	"cmp"
	"testing"
)

func TestFR_NOTIF_05_AHeadlineNamesAMountOnlyWhenItIsNotTheRoot(t *testing.T) {
	reading := 91.4
	for want, c := range map[string]struct {
		t    Trouble
		over bool
	}{
		"db disk at 91.4%":                      {Trouble{Metric: "disk", Mount: "/", Reading: &reading}, false},
		"db disk":                               {Trouble{Metric: "disk", Mount: "/"}, true},
		"db disk is no longer filling up":       {Trouble{Metric: "disk", Mount: "/", Kind: "disk_forecast", Eased: "x"}, true},
		"db disk /var at 91.4%":                 {Trouble{Metric: "disk", Mount: "/var", Reading: &reading}, false},
		"db disk /var":                          {Trouble{Metric: "disk", Mount: "/var"}, true},
		"db disk /srv/ is no longer filling up": {Trouble{Metric: "disk", Mount: "/srv/", Kind: "disk_forecast", Eased: "x"}, true},
		"db CPU":                                {Trouble{Metric: "cpu"}, true},
	} {
		c.t.HostName, c.t.Kind = "db", cmp.Or(c.t.Kind, "metric_threshold")
		if got := c.t.Headline(c.over); got != want {
			t.Error(got, "want", want)
		}
	}
}
