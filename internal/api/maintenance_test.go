package api

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/alert"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type windowOut struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Kind     string   `json:"kind"`
	StartsAt string   `json:"starts_at"`
	EndsAt   string   `json:"ends_at"`
	Weekdays []string `json:"weekdays"`
	Start    string   `json:"start_time"`
	Minutes  int      `json:"duration_minutes"`
	Affects  struct {
		Rules  any      `json:"rules"`
		Hosts  any      `json:"hosts"`
		Groups []string `json:"groups"`
	} `json:"affects"`
	Enabled   bool `json:"enabled"`
	ActiveNow bool `json:"active_now"`
	NextRuns  []struct {
		StartsAt string `json:"starts_at"`
		EndsAt   string `json:"ends_at"`
	} `json:"next_runs"`
	CreatedBy *struct {
		DisplayName string `json:"display_name"`
	} `json:"created_by"`
}

const windowsPath = "/api/v1/maintenance-windows"
const windowPath = windowsPath + "/{window_id}"
const everything = `"affects":{"rules":"*","hosts":"*"}`

func (w *watched) window(t *testing.T, body string) windowOut {
	t.Helper()
	return into[windowOut](t, w.send(t, "POST", windowsPath, windowsPath, body, 201), 201)
}

func (w *watched) editWindow(t *testing.T, id, body string, status int) windowOut {
	t.Helper()
	rec := w.send(t, "PATCH", windowPath, windowsPath+"/"+id, body, status)
	if status != 200 {
		return windowOut{}
	}
	return into[windowOut](t, rec, 200)
}

func (w *watched) stamp(after time.Duration) string {
	return w.clock.Now().Add(after).UTC().Format(time.RFC3339)
}

func starts(out windowOut) (all []string) {
	for _, r := range out.NextRuns {
		all = append(all, r.StartsAt)
	}
	return all
}

func TestFR_ALERT_09_AWindowAnswersWithItsNextThreeRunsInTheHubsTimeZone(t *testing.T) {
	w := newWatched(t, ruleDisk)
	w.exec(t, "UPDATE hub_settings SET timezone = 'Asia/Jakarta'")
	weekly := w.window(t, `{"name":"patching","kind":"weekly","weekdays":["sun","fri"],"start_time":"07:00","duration_minutes":30,`+everything+`}`)
	if !slices.Equal(starts(weekly), []string{"2027-01-01T00:00:00Z", "2027-01-03T00:00:00Z", "2027-01-08T00:00:00Z"}) ||
		!weekly.ActiveNow || !weekly.Enabled || !slices.Equal(weekly.Weekdays, []string{"fri", "sun"}) || weekly.Start != "07:00" ||
		weekly.Minutes != 30 || weekly.StartsAt != "" || weekly.Affects.Rules != "*" || weekly.Affects.Hosts != "*" || weekly.CreatedBy == nil {
		t.Errorf("%+v", weekly)
	}
	from, to := w.stamp(time.Hour), w.stamp(2*time.Hour)
	once := w.window(t, `{"name":"move","kind":"once","starts_at":"`+from+`","ends_at":"`+to+`","enabled":false,"affects":{"rules":[],"hosts":[],"groups":["grp_01JFSEED000000000000000101"]}}`)
	if once.ActiveNow || once.Enabled || len(once.NextRuns) != 1 || once.StartsAt != once.NextRuns[0].StartsAt || once.Weekdays != nil ||
		once.Start != "" || once.Minutes != 0 || len(once.Affects.Groups) != 1 {
		t.Errorf("%+v", once)
	}
	page := into[struct {
		Items []windowOut `json:"items"`
		Next  *string     `json:"next_cursor"`
	}](t, w.get(t, windowsPath, windowsPath+"?limit=1", w.viewer), 200)
	if len(page.Items) != 1 || page.Items[0].ID != weekly.ID || page.Next == nil {
		t.Errorf("%+v", page)
	}
	if got := into[windowOut](t, w.get(t, windowPath, windowsPath+"/"+once.ID, w.viewer), 200); got.Name != "move" {
		t.Errorf("%+v", got)
	}
	w.send(t, "DELETE", windowPath, windowsPath+"/"+once.ID, "", 204)
	w.send(t, "DELETE", windowPath, windowsPath+"/"+once.ID, "", 404)
	w.editWindow(t, once.ID, `{"name":"x"}`, 404)
	if rec := w.get(t, windowPath, windowsPath+"/"+once.ID, w.viewer); rec.Code != 404 {
		t.Error(rec.Code)
	}
	for _, method := range []string{"POST", "PATCH", "DELETE"} {
		path, url := windowPath, windowsPath+"/"+weekly.ID
		if method == "POST" {
			path, url = windowsPath, windowsPath
		}
		body := `{"name":"x","kind":"weekly","weekdays":["sun"],"start_time":"07:00","duration_minutes":30,` + everything + `}`
		if method == "DELETE" {
			body = ""
		}
		if rec := w.call(t, path, request{method: method, url: url, body: body, as: w.viewer}); rec.Code != 403 {
			t.Error(method, rec.Code, rec.Body)
		}
	}
	got := w.strings(t, "SELECT action FROM audit_events WHERE target_type = 'maintenance_window' ORDER BY rowid")
	if !slices.Equal(got, []string{"maintenance.create", "maintenance.create", "maintenance.delete"}) {
		t.Error(got)
	}
}

func TestFR_ALERT_09_AScheduleThatCannotBeMeantIsRefused(t *testing.T) {
	w := newWatched(t, ruleDisk)
	past, soon, later := w.stamp(-time.Hour), w.stamp(time.Hour), w.stamp(2*time.Hour)
	once := func(from, to string) string {
		return `{"name":"a","kind":"once","starts_at":"` + from + `","ends_at":"` + to + `",` + everything + `}`
	}
	weekly := func(part string) string {
		return `{"name":"a","kind":"weekly",` + part + `,` + everything + `}`
	}
	for body, want := range map[string]string{
		once(past, later):   `invalid_schedule starts_at`,
		once(later, soon):   `invalid_schedule ends_at`,
		once(soon, soon):    `invalid_schedule ends_at`,
		once("soon", later): `invalid_schedule starts_at`,
		`{"name":"a","kind":"once","starts_at":"` + soon + `",` + everything + `}`:                                                                                        `invalid_schedule ends_at`,
		`{"name":"a","kind":"once","starts_at":"` + soon + `","ends_at":"` + later + `","weekdays":["mon"],` + everything + `}`:                                           `invalid_schedule weekdays`,
		weekly(`"start_time":"01:00","duration_minutes":1`):                                                                                                               `invalid_schedule weekdays`,
		weekly(`"weekdays":[],"start_time":"01:00","duration_minutes":1`):                                                                                                 `invalid_schedule weekdays`,
		weekly(`"weekdays":["mon","mon"],"start_time":"01:00","duration_minutes":1`):                                                                                      `invalid_schedule weekdays`,
		weekly(`"weekdays":["monday"],"start_time":"01:00","duration_minutes":1`):                                                                                         `invalid_schedule weekdays`,
		weekly(`"weekdays":["mon"],"start_time":"24:00","duration_minutes":1`):                                                                                            `invalid_schedule start_time`,
		weekly(`"weekdays":["mon"],"duration_minutes":1`):                                                                                                                 `invalid_schedule start_time`,
		weekly(`"weekdays":["mon"],"start_time":"01:00","duration_minutes":0`):                                                                                            `invalid_schedule duration_minutes`,
		weekly(`"weekdays":["mon"],"start_time":"01:00","duration_minutes":10081`):                                                                                        `invalid_schedule duration_minutes`,
		weekly(`"weekdays":["mon"],"start_time":"01:00"`):                                                                                                                 `invalid_schedule duration_minutes`,
		weekly(`"weekdays":["mon"],"start_time":"01:00","duration_minutes":1,"ends_at":"` + later + `"`):                                                                  `invalid_schedule ends_at`,
		`{"name":"","kind":"once","starts_at":"` + soon + `","ends_at":"` + later + `",` + everything + `}`:                                                               `validation_failed name`,
		`{"name":"a\u0000","kind":"once","starts_at":"` + soon + `","ends_at":"` + later + `",` + everything + `}`:                                                        `validation_failed name`,
		`{"name":"a","kind":"daily",` + everything + `}`:                                                                                                                  `validation_failed kind`,
		`{"name":"a","kind":"once","starts_at":"` + soon + `","ends_at":"` + later + `"}`:                                                                                 `validation_failed affects`,
		`{"name":"a","kind":"once","starts_at":"` + soon + `","ends_at":"` + later + `","affects":{"rules":"*"}}`:                                                         `validation_failed affects.hosts`,
		`{"name":"a","kind":"once","starts_at":"` + soon + `","ends_at":"` + later + `","affects":{"rules":["x"],"hosts":"*"}}`:                                           `validation_failed affects.rules`,
		`{"name":"a","kind":"once","starts_at":"` + soon + `","ends_at":"` + later + `","affects":{"rules":"*","hosts":"*","groups":["hst_01JFSEED000000000000000001"]}}`: `validation_failed affects.groups`,
	} {
		rec := w.send(t, "POST", windowsPath, windowsPath, body, 422)
		code, field, _ := strings.Cut(want, " ")
		if !strings.Contains(rec.Body.String(), `"code":"`+code+`"`) || !strings.Contains(rec.Body.String(), `"field":"`+field+`"`) {
			t.Error(want, body, rec.Body)
		}
	}
	for _, body := range []string{`null`, `{"name":null}`, `{"extra":1}`,
		`{"name":"a","kind":"once","affects":{"rules":"all","hosts":"*"}}`, `{"name":"a","kind":"once","affects":{"rules":null,"hosts":"*"}}`,
		`{"name":"a","kind":"once","affects":{"rules":"*","hosts":"*","checks":[]}}`} {
		w.send(t, "POST", windowsPath, windowsPath, body, 400)
	}
	if got := w.strings(t, "SELECT count(*) FROM maintenance_windows"); got[0] != "0" {
		t.Error("a refused window was stored", got)
	}
}

func TestFR_ALERT_09_L4_6_AWindowIsEditedWithoutRewritingWhatHasRun(t *testing.T) {
	w := newWatched(t, ruleDisk)
	soon, later := w.stamp(time.Minute), w.stamp(time.Hour)
	once := w.window(t, `{"name":"a","kind":"once","starts_at":"`+soon+`","ends_at":"`+later+`",`+everything+`}`)
	w.clock.Advance(2 * time.Minute)
	if got := w.editWindow(t, once.ID, `{"name":"renamed","starts_at":"`+soon+`"}`, 200); got.Name != "renamed" || !got.ActiveNow {
		t.Errorf("%+v", got)
	}
	longer := w.stamp(3 * time.Hour)
	if got := w.editWindow(t, once.ID, `{"ends_at":"`+longer+`"}`, 200); got.EndsAt != longer || got.StartsAt != soon {
		t.Errorf("%+v", got)
	}
	w.editWindow(t, once.ID, `{"ends_at":"`+w.stamp(-time.Second)+`"}`, 422)
	w.editWindow(t, once.ID, `{"starts_at":"`+w.stamp(-time.Second)+`"}`, 422)
	w.editWindow(t, once.ID, `{"duration_minutes":5}`, 422)
	w.editWindow(t, once.ID, `{"kind":"weekly"}`, 422)
	got := w.editWindow(t, once.ID, `{"kind":"weekly","weekdays":["mon"],"start_time":"10:00","duration_minutes":5,"enabled":false}`, 200)
	if got.Kind != "weekly" || got.StartsAt != "" || got.EndsAt != "" || got.Enabled || got.Name != "renamed" || got.Affects.Rules != "*" {
		t.Errorf("%+v", got)
	}
	back := w.editWindow(t, once.ID, `{"kind":"once","starts_at":"`+w.stamp(time.Hour)+`","ends_at":"`+w.stamp(2*time.Hour)+`","enabled":true}`, 200)
	if back.Weekdays != nil || back.Start != "" || back.Minutes != 0 {
		t.Errorf("%+v", back)
	}
}

func TestFR_ALERT_09_M2a_AWindowHoldsWhatFiresAndMarksWhatOpensInside(t *testing.T) {
	w, _, incident := newWatched(t, ruleDisk, ruleOffline).diskHost(t)
	window := w.window(t, `{"name":"a","kind":"weekly","weekdays":["fri"],"start_time":"00:00","duration_minutes":60,`+everything+`}`)
	if held := w.held(t); held[0] == "-" {
		t.Error("an open incident the window covers is not held", held)
	}
	w.reporting = nil
	w.watch(t, 5*time.Minute)
	got := w.strings(t, "SELECT rule_kind || ' ' || in_maintenance || ' ' || (held_since IS NOT NULL) FROM incidents ORDER BY opened_at")
	if !slices.Equal(got, []string{"metric_threshold 0 1", "host_offline 1 1"}) {
		t.Error(got)
	}
	if detail := w.detail(t, incident); detail.Incident.Status != "open" {
		t.Error(detail.Incident.Status)
	}
	w.send(t, "DELETE", windowPath, windowsPath+"/"+window.ID, "", 204)
}

func TestFR_CHECK_08_FR_ALERT_09_AProbeLeavesUptimeOnlyWhenTheWindowCoversItsCheckAlerts(t *testing.T) {
	const host, group = "hst_01JFSEED000000000000000001", "grp_01JFSEED000000000000000101"
	for name, c := range map[string]struct {
		affects       string
		host, group   string
		want, enabled bool
	}{
		"every rule and host":               {`{"rules":"*","hosts":"*"}`, "", "", true, true},
		"the rule for failing checks":       {`{"rules":["` + ruleCheck + `"],"hosts":"*"}`, "", "", true, true},
		"a rule that judges no check":       {`{"rules":["` + ruleDisk + `"],"hosts":"*"}`, "", "", false, true},
		"no rule":                           {`{"rules":[],"hosts":"*"}`, "", "", false, true},
		"its host":                          {`{"rules":"*","hosts":["` + host + `"]}`, host, "", true, true},
		"another host":                      {`{"rules":"*","hosts":["` + host + `"]}`, "", group, false, true},
		"its group":                         {`{"rules":"*","hosts":[],"groups":["` + group + `"]}`, "", group, true, true},
		"a window that is switched off now": {`{"rules":"*","hosts":"*"}`, "", "", false, false},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWatched(t)
			w.exec(t, `INSERT INTO maintenance_windows (id, name, kind, starts_at, ends_at, affects_json, enabled)
				VALUES ('mnt_01JFSEED000000000000000001', 'a', 'once', ?, ?, ?, ?)`, w.clock.Now().Unix(), w.clock.Now().Add(time.Hour).Unix(), c.affects, c.enabled)
			for at, want := range map[time.Duration]bool{-time.Second: false, 0: c.want, time.Hour - time.Second: c.want, time.Hour: false} {
				var got bool
				if err := w.db.Hostwatch.Reader.Do(t.Context(), func(tx *sqlitex.Tx) (err error) {
					got, err = alert.Uptime(t.Context(), tx, c.host, c.group, w.clock.Now().Add(at))
					return err
				}); err != nil {
					t.Fatal(err)
				}
				if got != want {
					t.Error(at, got)
				}
			}
		})
	}
}
