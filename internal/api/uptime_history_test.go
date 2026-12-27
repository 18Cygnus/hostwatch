package api

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
)

func (w *checkWorld) bars(t *testing.T, query string) map[string][]dayState {
	t.Helper()
	page := into[listPage[struct {
		Name    string     `json:"name"`
		History []dayState `json:"history_90d"`
	}]](t, w.get(t, "/api/v1/checks", "/api/v1/checks"+query, w.viewer), 200)
	out := map[string][]dayState{}
	for _, c := range page.Items {
		out[c.Name] = c.History
	}
	return out
}

func TestFR_CHECK_08_10_ARY108_TheListCarriesTheNinetyDayBarOfEveryCheckInTheHubZone(t *testing.T) {
	w := newCheckWorld(t)
	w.exec(t, "UPDATE hub_settings SET timezone = 'Asia/Jakarta'")
	a := w.add(t, "a")
	w.clock.Advance(3 * day)
	b := w.add(t, "b")
	w.clock.Advance(day)
	w.signIn(t)
	midnight := time.Date(2027, 1, 2, 17, 0, 0, 0, time.UTC)
	for i := range 40 {
		w.cycle(t, a.ID, midnight.Add(-time.Hour+time.Duration(i)*time.Second), i > 0, 5, false)
		w.cycle(t, a.ID, midnight.Add(time.Duration(i)*time.Second), i > 1, 5, false)
		w.cycle(t, a.ID, midnight.Add(day+time.Duration(i)*time.Second), true, 5, false)
		w.cycle(t, a.ID, midnight.Add(2*day+time.Duration(i)*time.Second), false, 0, true)
		w.cycle(t, b.ID, midnight.Add(day+time.Duration(i)*time.Second), false, 0, false)
	}
	want := map[string][]dayState{
		"a": {{"2027-01-01", "no_data"}, {"2027-01-02", "partial"}, {"2027-01-03", "down"}, {"2027-01-04", "ok"}, {"2027-01-05", "no_data"}},
		"b": {{"2027-01-04", "down"}, {"2027-01-05", "no_data"}},
	}
	for _, when := range []string{"raw", "rolled up"} {
		got := w.bars(t, "?include=history_90d")
		if len(got) != 2 || !slices.Equal(got["a"], want["a"]) || !slices.Equal(got["b"], want["b"]) {
			t.Fatal(when, got)
		}
		for name, c := range map[string]storeconfig.Check{"a": a, "b": b} {
			if alone := w.check(t, c.ID).History; !slices.Equal(alone, got[name]) {
				t.Fatal(when, name, "the check says", alone, "and the list", got[name])
			}
		}
		w.rollup(t)
	}
}

func TestFR_CHECK_10_ARY108_TheBarsComeOnlyWhenAskedForAndOnlyForTheRowsOfThePage(t *testing.T) {
	w := newCheckWorld(t)
	w.signIn(t)
	for _, name := range []string{"a", "b", "c"} {
		w.add(t, name)
	}
	keys := func(query string) (out []bool) {
		for _, item := range into[listPage[map[string]json.RawMessage]](t, w.get(t, "/api/v1/checks", "/api/v1/checks"+query, w.viewer), 200).Items {
			_, has := item["history_90d"]
			out = append(out, has)
		}
		return out
	}
	for query, want := range map[string][]bool{"": {false, false, false}, "?include=": {false, false, false},
		"?include=history_90d": {true, true, true}, "?include=history_90d&limit=2": {true, true}, "?include=history_90d&q=b": {true}} {
		if got := keys(query); !slices.Equal(got, want) {
			t.Error(query, got)
		}
	}
	for _, query := range []string{"?include=history", "?include=history_90d,uptime", "?include=%00"} {
		if rec := w.get(t, "/api/v1/checks", "/api/v1/checks"+query, w.viewer); rec.Code != 400 {
			t.Error(query, rec.Code, rec.Body)
		}
	}
	next := into[listPage[checkView]](t, w.get(t, "/api/v1/checks", "/api/v1/checks?include=history_90d&limit=2", w.viewer), 200).NextCursor
	if next == nil || len(w.bars(t, "?include=history_90d&limit=2&cursor="+*next)["c"]) != 1 {
		t.Fatal("the next page has its bars too")
	}
}

func TestFR_CHECK_08_10_ARY108_ACheckNewerThanTheHubClockHasAnEmptyBar(t *testing.T) {
	w := newCheckWorld(t)
	w.signIn(t)
	c := w.add(t, "a", func(c *storeconfig.Check) { c.CreatedAt += int64(3 * day / time.Second) })
	for _, rec := range []string{
		w.get(t, "/api/v1/checks", "/api/v1/checks?include=history_90d", w.viewer).Body.String(),
		w.get(t, "/api/v1/checks/{check_id}", "/api/v1/checks/"+c.ID, w.viewer).Body.String(),
	} {
		var got struct {
			History json.RawMessage `json:"history_90d"`
			Items   []struct {
				History json.RawMessage `json:"history_90d"`
			} `json:"items"`
		}
		if err := json.Unmarshal([]byte(rec), &got); err != nil {
			t.Fatal(err)
		}
		if len(got.Items) > 0 {
			got.History = got.Items[0].History
		}
		if string(got.History) != "[]" {
			t.Error(rec)
		}
	}
}

func TestFR_CHECK_08_ARY108_TheDayMedianOfOneCheckIsTheSameOnTheStripAndAboveItsChart(t *testing.T) {
	w := newCheckWorld(t)
	lan := w.group(t, "lan").ID
	c := w.add(t, "a", func(c *storeconfig.Check) { c.GroupID = lan })
	w.clock.Advance(3 * day)
	w.signIn(t)
	now := w.clock.Now()
	for i, cycle := range []struct {
		ago time.Duration
		ok  bool
		ms  int
	}{{20 * time.Hour, true, 100}, {20*time.Hour - time.Second, true, 300}, {19*time.Hour + 30*time.Minute, true, 1000},
		{5 * time.Hour, true, 40}, {5*time.Hour - time.Second, false, 9000}, {time.Hour, true, 70}} {
		w.cycle(t, c.ID, now.Add(-cycle.ago+time.Duration(i)*time.Millisecond), cycle.ok, cycle.ms, false)
	}
	w.rollup(t)
	rec := w.get(t, "/api/v1/checks/{check_id}/series", "/api/v1/checks/"+c.ID+"/series?range=24h", w.viewer)
	var drawn []float64
	for _, v := range into[checkSeriesView](t, rec, 200).Probes[0].Avg {
		if v != nil {
			drawn = append(drawn, *v)
		}
	}
	strip := into[checkSummaryView](t, w.get(t, "/api/v1/checks/summary", "/api/v1/checks/summary?range=24h&group_id="+lan, w.viewer), 200)
	if above := *median(drawn); above != 135 || strip.ResponseMS == nil || *strip.ResponseMS != above {
		t.Fatal(above, strip.ResponseMS, drawn)
	}
}

func TestFR_CHECK_10_ARY108_TheTimeACheckWasPausedIsNotCountedInHowLongItHasBeenDown(t *testing.T) {
	w := newCheckWorld(t)
	w.signIn(t)
	c, other := w.add(t, "a"), w.add(t, "b")
	down := w.clock.Now()
	w.cycle(t, c.ID, down, false, 0, false)
	w.cycle(t, other.ID, down, false, 0, false)
	since := func() time.Time { return *w.check(t, c.ID).Check.StateSince }
	pause := func(paused bool) {
		w.send(t, "PATCH", "/api/v1/checks/{check_id}", "/api/v1/checks/"+c.ID, fmt.Sprintf(`{"paused":%t}`, paused), 200)
	}
	w.clock.Advance(5 * time.Minute)
	pause(true)
	if got := since(); !got.Equal(down) {
		t.Fatal("while paused", got, down)
	}
	w.clock.Advance(3 * day)
	w.signIn(t)
	pause(false)
	if got := w.clock.Now().Sub(since()); got < 5*time.Minute || got > 5*time.Minute+10*time.Second {
		t.Fatal("down for", got)
	}
	if got := *w.check(t, other.ID).Check.StateSince; !got.Equal(down) {
		t.Fatal("another check was moved too", got, down)
	}
	held := since()
	pause(false)
	if got := since(); !got.Equal(held) {
		t.Fatal("resuming a running check moves nothing", got, held)
	}
	pause(true)
	w.clock.Advance(time.Minute)
	after := w.clock.Now().Truncate(time.Second)
	w.metrics(t, "UPDATE check_state SET state_since = ?", after.Unix())
	pause(false)
	if got := since(); !got.Equal(after) {
		t.Fatal("a state entered after the pause began is not moved", got, after)
	}
}
