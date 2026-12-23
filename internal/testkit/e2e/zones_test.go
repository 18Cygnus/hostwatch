package e2e

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

type outcome struct {
	hosts, healthy, me  string
	lastTenMinutesEmpty int
}

func fleet(t *testing.T, childZone, hubZone string, stepClock func(w *world, s *scenario)) outcome {
	t.Helper()
	w := newWorld(t, "TZ="+childZone)
	w.start()
	b := w.browser()
	b.want(201, "POST", "/api/v1/setup/bootstrap", w.bootstrapBody(w.setupCode(), w.url, hubZone))
	s := &scenario{w: w, b: b}
	token := b.token()
	for _, name := range []string{"app", "db"} {
		a := w.agent(name, token).start()
		a.reports(time.Minute)
		s.agents = append(s.agents, a)
	}
	w.pass(10 * time.Minute)
	stepClock(w, s)
	w.pass(12 * time.Minute)

	var out outcome
	summary := b.want(200, "GET", "/api/v1/hosts/summary", "")
	out.hosts, out.healthy = summary.text("total"), summary.text("healthy")
	out.me = b.want(200, "GET", "/api/v1/me", "").text("user", "email")
	for _, a := range s.agents {
		series := b.want(200, "GET", "/api/v1/hosts/"+a.credentials().HostID+"/series?metric=cpu_pct&range=1h", "")
		points := series.list("series", "0", "avg")
		if len(points) != 60 {
			t.Fatal(series.raw)
		}
		for _, p := range points[49:59] {
			if p == nil {
				out.lastTenMinutesEmpty++
			}
		}
	}
	for _, a := range s.agents {
		a.stop()
	}
	w.terminate()
	s.whole()
	w.intact()
	if got := w.database(false, "SELECT timezone, (SELECT count(*) FROM hosts) FROM hub_settings"); got != hubZone+"|2" {
		t.Fatal(got)
	}
	return out
}

func (s *scenario) restartAt(offset time.Duration) {
	s.w.t.Helper()
	s.w.kill()
	s.w.offset = offset
	s.w.start()
}

func (s *scenario) allReport(limit time.Duration) {
	s.w.t.Helper()
	for _, a := range s.agents {
		a.reports(limit)
	}
}

func refused(s *scenario) (n int) {
	for _, a := range s.agents {
		n += len(slices.DeleteFunc(a.wire.pushes(), func(e exchange) bool { return !strings.Contains(e.raw, `"code":"invalid_timestamp"`) }))
	}
	return n
}

func TestNFR_18_H6_05_AnotherZoneAndAHubClockThatStepsGiveTheSameResult(t *testing.T) {
	want := fleet(t, "UTC", "UTC", func(w *world, s *scenario) { w.pass(20 * time.Minute) })
	if got := (outcome{"2", "2", email, 0}); want != got {
		t.Fatalf("%+v", want)
	}
	for _, zones := range [][2]string{{"Pacific/Chatham", "America/St_Johns"}, {"America/Los_Angeles", "Asia/Kathmandu"}} {
		got := fleet(t, zones[0], zones[1], func(w *world, s *scenario) {
			w.offset = time.Hour
			w.pass(5 * time.Minute)
			for _, a := range s.agents {
				if last := a.wire.pushes()[len(a.wire.pushes())-1]; last.status != 200 || !last.response.TSReplaced || last.response.ClockSkewMS > -3500_000 {
					t.Fatal("a hub an hour ahead:", last.raw)
				}
			}
			s.restartAt(0)
			s.allReport(2 * time.Minute)
			w.pass(5 * time.Minute)
			s.restartAt(-4 * time.Minute)
			s.allReport(2 * time.Minute)
			w.pass(3 * time.Minute)
			s.restartAt(-time.Hour)
			w.pass(3 * time.Minute)
			if refused(s) == 0 || s.agents[0].warnings("Enable NTP") == 0 {
				t.Fatal("a hub an hour behind refuses the samples and the agent says why", refused(s), s.agents[0].log)
			}
			if me := s.b.call("GET", "/api/v1/me", ""); me.status != 200 {
				t.Fatal("the session is gone while the clock is behind", me.raw)
			}
			s.restartAt(0)
			s.allReport(2 * time.Minute)
		})
		if got != want {
			t.Fatal(fmt.Sprint(zones), fmt.Sprintf("%+v, want %+v", got, want))
		}
	}
}
