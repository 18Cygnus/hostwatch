package alert

import (
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/alert/dispatch"
	"github.com/18cygnus/hostwatch/internal/ids"
)

const (
	diskRows   = "SELECT coalesce(substr(dedup_key, instr(dedup_key, '|mount:') + 7), '') || ' ' || status || ' ' || coalesce(resolve_reason, '-') FROM incidents ORDER BY rowid"
	diskLedes  = "SELECT lede FROM incidents ORDER BY rowid"
	notedLines = "SELECT text FROM incident_events WHERE type = 'note' ORDER BY rowid"
)

func twoFullDisks(t *testing.T) (*world, *simHost) {
	t.Helper()
	w := newWorld(t)
	w.only("disk_almost_full")
	h := w.host("web")
	h.up, h.disk = true, 95
	h.extra["/data"] = 96
	w.wait(3 * time.Minute)
	w.want(diskRows, "/data open -", "/var open -")
	return w, h
}

func TestFR_ALERT_04_L10_1_EveryDiskOfAMetricRuleOpensAndRecoversOnItsOwn(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	w, h := twoFullDisks(t)
	w.want("SELECT title || ' | ' || lede || ' | ' || note || ' | ' || observed_value FROM incidents ORDER BY rowid",
		"web disk /data at 96% | /data on web is above 90% used. | Mount: /data | 96.0",
		"web disk /var at 95% | /var on web is above 90% used. | Mount: /var | 95.0")
	h.extra["/data"] = 40
	w.wait(3 * time.Minute)
	w.want(diskRows, "/data resolved recovered", "/var open -")
	h.extra["/data"] = 97
	w.wait(3 * time.Minute)
	w.want(diskRows, "/data resolved recovered", "/var open -", "/data open -")
}

func TestFR_INC_02_L10_1_MarkResolvedQuietsOneDiskAndNoOther(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	w, h := twoFullDisks(t)
	w.exec("UPDATE incidents SET status = 'resolved', resolve_reason = 'manual', resolved_at = 1, manual_latch = 1 WHERE dedup_key LIKE '%|mount:/data'")
	h.disk = 30
	w.wait(10 * time.Minute)
	w.want(diskRows, "/data resolved manual", "/var resolved recovered")
	h.disk = 95
	w.wait(5 * time.Minute)
	w.want(diskRows, "/data resolved manual", "/var resolved recovered", "/var open -")
	delete(h.extra, "/data")
	w.wait(20 * time.Minute)
	w.restart()
	w.wait(5 * time.Minute)
	if s := w.described("disk_almost_full"); s.Health == "no_data" || len(s.NoData) > 0 {
		t.Error("a disk that is gone and marked resolved leaves the rule without data")
	}
	h.extra["/data"] = 96
	w.wait(5 * time.Minute)
	w.want(diskRows, "/data resolved manual", "/var resolved recovered", "/var open -")
	h.extra["/data"] = 40
	w.wait(time.Minute)
	h.extra["/data"] = 96
	w.wait(5 * time.Minute)
	w.want(diskRows, "/data resolved manual", "/var resolved recovered", "/var open -", "/data open -")
}

func TestFR_ALERT_05_L10_4_AnIncidentSaysItsDiskIsNoLongerReported(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	w, h := twoFullDisks(t)
	w.published()
	delete(h.extra, "/data")
	w.wait(9 * time.Minute)
	w.want(diskLedes, "/data on web is above 90% used.", "/var on web is above 90% used.")
	w.wait(2 * time.Minute)
	gone := "/data on web is no longer reported. If you removed it on purpose, press Mark resolved."
	w.want(diskLedes, gone, "/var on web is above 90% used.")
	w.want(notedLines, "/data on web is no longer reported.")
	changed := slices.DeleteFunc(w.published(), func(e string) bool { return !strings.Contains(e, `"change":"updated"`) })
	if len(changed) != 1 {
		t.Error(changed)
	}
	w.wait(30 * time.Minute)
	w.restart()
	w.wait(30 * time.Minute)
	w.want(diskRows, "/data open -", "/var open -")
	w.want(diskLedes, gone, "/var on web is above 90% used.")
	w.want(notedLines, "/data on web is no longer reported.")
	h.extra["/data"] = 96
	w.wait(time.Minute)
	w.want(diskLedes, "/data on web is above 90% used.", "/var on web is above 90% used.")
	w.want(notedLines, "/data on web is no longer reported.", "/data on web is reported again.")
}

func TestFR_ALERT_05_L10_4_ADiskIsNotCalledGoneForWhatTheHubCannotKnow(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	for name, quiet := range map[string]func(*world, *simHost){
		"the host is silent": func(w *world, h *simHost) { h.up = false },
		"the agent sends only old samples": func(w *world, h *simHost) {
			h.behind = time.Hour
			delete(h.extra, "/data")
		},
		"the disk comes back within ten minutes": func(w *world, h *simHost) {
			delete(h.extra, "/data")
			w.wait(8 * time.Minute)
			h.extra["/data"] = 96
			w.wait(time.Minute)
			delete(h.extra, "/data")
			w.wait(8 * time.Minute)
			h.extra["/data"] = 96
		},
		"the hub restarts before the ten minutes are over": func(w *world, h *simHost) {
			delete(h.extra, "/data")
			w.wait(8 * time.Minute)
			w.restart()
			w.wait(8 * time.Minute)
			h.extra["/data"] = 96
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w, h := twoFullDisks(t)
			quiet(w, h)
			w.wait(time.Hour - time.Duration(w.clock.Elapsed()%time.Hour)/2)
			if h.behind > 0 {
				return
			}
			w.want(notedLines)
		})
	}
}

func TestFR_ALERT_05_L10_4_TheForecastIncidentSaysWhatTheGoneDiskWasLastSeenAt(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	w := newWorld(t)
	w.only("disk_will_fill")
	h := w.filling("a", 30, 0)
	w.history(h, "/mnt/usb, old", 360, func(ago float64) float64 { return 90 - 6*ago })
	w.wait(7 * time.Minute)
	w.want(diskRows, "/mnt/usb, old open -")
	delete(h.extra, "/mnt/usb, old")
	w.wait(12 * time.Minute)
	w.want(diskLedes, "/mnt/usb, old on a is no longer reported. It was 90% used at the last report. If you removed it on purpose, press Mark resolved.")
}

func TestFR_NOTIF_05_L10_4_TheReminderSaysTheDiskIsGoneInFull(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	for _, preset := range []string{"disk_will_fill", "disk_almost_full"} {
		w := newWorld(t)
		w.only(preset)
		h := w.filling("web", 30, 0)
		w.history(h, "/data", 360, func(ago float64) float64 { return 95 - 3*ago })
		phone := ids.New(ids.Channel, w.clock.Now())
		w.exec("INSERT INTO notification_channels (id, name, type, enabled, key_id, config_enc) VALUES (?, 'phone', 'ntfy', 1, 'test', x'00')", phone)
		w.exec("INSERT INTO alert_rule_channels (rule_id, channel_id) VALUES (?, ?)", w.rule(preset), phone)
		w.exec("UPDATE alert_rules SET remind_every_seconds = 3600")
		w.wait(7 * time.Minute)
		d := dispatch.New(w.db, w.clock, Silencer{}, func() {}, func(string, any) {}, slog.New(slog.NewTextHandler(testLog{t}, nil)))
		d.Dispatch(t.Context())
		w.metric("UPDATE notification_outbox SET state = 'sent'")
		delete(h.extra, "/data")
		w.wait(12 * time.Minute)
		w.exec("UPDATE incidents SET next_repeat_at = ?", w.clock.Now().Unix())
		d.Dispatch(t.Context())
		payload := w.metricColumn("SELECT payload_json FROM notification_outbox WHERE kind = 'repeat'")
		if len(payload) != 1 || !strings.Contains(payload[0], "/data on web is no longer reported.") ||
			!strings.Contains(payload[0], `If you removed it on purpose, press Mark resolved."`) {
			t.Error(preset, payload)
		}
	}
}

func oldKey(w *world, preset, id, note, status string, latch int) {
	w.t.Helper()
	var resolved, reason any
	if status == "resolved" {
		resolved, reason = w.clock.Now().Unix(), "manual"
	}
	w.exec(`INSERT INTO incidents (id, rule_id, rule_name, rule_kind, urgency, severity, dedup_key, subject_type, host_id, host_name, status,
			title, lede, metric_key, note, opened_at, resolved_at, resolve_reason, manual_latch)
		SELECT ?, id, name, kind, urgency, iif(urgency = 'wake', 'crit', 'warn'), ?, 'host', ?, 'web', ?, 'web disk at 95%', 'The fullest disk on web is above 90% used.', 'disk', ?, ?, ?, ?, ?
		FROM alert_rules WHERE preset_key = ?`, "inc_"+strings.Repeat("0", 25)+id, w.key(preset, "web"), w.host("web").id, status, note,
		w.clock.Now().Unix(), resolved, reason, latch, preset)
}

const keys = "SELECT substr(dedup_key, instr(dedup_key, '|host:') + 36) || ' ' || status || ' ' || coalesce(resolve_reason, '-') FROM incidents ORDER BY rowid"

func TestFR_ALERT_04_L10_2_AnIncidentOpenOnAnOlderHubIsNotOpenedTwiceAndRecovers(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	for preset, note := range map[string]string{"disk_almost_full": "Fullest mount: /data", "disk_will_fill": "Mount: /data"} {
		t.Run(preset, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.only(preset)
			h := w.host("web")
			oldKey(w, preset, "1", note, "open", 0)
			h.up, h.disk = true, 30
			w.history(h, "/data", 360, func(float64) float64 { return 99.5 })
			w.restart()
			w.wait(10 * time.Minute)
			w.want(keys, "|mount:/data open -")
			h.extra["/data"] = 40
			w.wait(10 * time.Minute)
			w.want(keys, "|mount:/data resolved recovered")
		})
	}
}

func TestFR_ALERT_04_L10_2_AnotherDiskOfAnOlderIncidentOpensItsOwnAndAManualResolveStaysOnItsDisk(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	w := newWorld(t)
	w.only("disk_almost_full")
	h := w.host("web")
	oldKey(w, "disk_almost_full", "1", "Fullest mount: /data", "resolved", 1)
	oldKey(w, "disk_almost_full", "2", "Fullest mount: /old: disk", "resolved", 0)
	h.up, h.disk, h.extra["/data"] = true, 95, 96
	w.restart()
	w.wait(5 * time.Minute)
	w.want(keys, "|mount:/data resolved manual", "|mount:/old: disk resolved manual", "|mount:/var open -")
}

func TestFR_ALERT_04_L10_1_AMountNameThatLooksLikeAKeyIsOneDisk(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	w := newWorld(t)
	w.only("disk_almost_full")
	h := w.host("web")
	long := "/a|mount:/b|host:c: "
	long += strings.Repeat("x", 255-len(long))
	h.up, h.disk, h.extra[long] = true, 20, 96
	w.wait(3 * time.Minute)
	w.want("SELECT length(title) || ' ' || host_id || ' ' || (substr(dedup_key, instr(dedup_key, '|mount:') + 7) = '"+long+"') || ' ' || status FROM incidents",
		"56 "+h.id+" 1 open")
	w.restart()
	w.wait(5 * time.Minute)
	w.want("SELECT status FROM incidents", "open")
	h.extra[long] = 30
	w.wait(3 * time.Minute)
	w.want("SELECT status FROM incidents", "resolved")
}

func TestFR_NOTIF_05_L10_4_ALineAboutAGoneDiskDoesNotCountAsHavingToldAnyone(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	w, h := twoFullDisks(t)
	phone := ids.New(ids.Channel, w.clock.Now())
	w.exec("INSERT INTO notification_channels (id, name, type, enabled, key_id, config_enc) VALUES (?, 'phone', 'ntfy', 1, 'test', x'00')", phone)
	w.exec("INSERT INTO alert_rule_channels (rule_id, channel_id) VALUES (?, ?)", w.rule("disk_almost_full"), phone)
	delete(h.extra, "/data")
	w.wait(11 * time.Minute)
	dispatch.New(w.db, w.clock, Silencer{}, func() {}, func(string, any) {}, slog.New(slog.NewTextHandler(testLog{t}, nil))).Dispatch(t.Context())
	if got := w.metricColumn("SELECT kind FROM notification_outbox"); !slices.Equal(got, []string{"firing", "firing"}) {
		t.Error(got)
	}
}

func TestFR_ALERT_05_L10_1_ANewVolumeDoesNotLeaveTheRuleWithoutData(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	w := newWorld(t)
	w.only("disk_will_fill")
	h := w.filling("a", 30, 0)
	w.wait(5 * time.Minute)
	for i := range 4 {
		clear(h.extra)
		h.extra[fmt.Sprintf("/pods/%d", i)] = 5
		w.wait(10 * time.Minute)
		if w.noData() {
			t.Error("a volume of ten minutes hides that /var is judged")
		}
	}
}

func TestFR_ALERT_05_L10_1_AServerWithNothingToJudgeStillSaysNoData(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	for name, c := range map[string]func(*world, *simHost){
		"every disk is new": func(w *world, h *simHost) {},
		"the disk of an alert is gone": func(w *world, h *simHost) {
			w.history(h, "/var", 360, func(float64) float64 { return 20 })
			w.history(h, "/data", 360, func(float64) float64 { return 100 })
			w.wait(8 * time.Minute)
			delete(h.extra, "/data")
		},
	} {
		w := newWorld(t)
		w.only("disk_will_fill")
		h := w.host("a")
		h.up, h.disk, w.fitting = true, 20, true
		c(w, h)
		w.wait(8 * time.Minute)
		if !w.noData() {
			t.Error(name, "is not no data")
		}
	}
}

func TestFR_INC_02_L10_1_ADiskResolvedByHandAndCleanedAlertsAgainBeforeItHasSixtyPoints(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	w := newWorld(t)
	w.only("disk_will_fill")
	h := w.filling("a", 30, 0)
	w.history(h, "/data", 360, func(float64) float64 { return 100 })
	w.wait(8 * time.Minute)
	w.resolve("disk_will_fill", "a")
	w.want("SELECT manual_latch FROM incidents", "1")
	w.metric("DELETE FROM host_disks_1m")
	w.restart()
	h.extra["/data"] = 40
	w.wait(20 * time.Minute)
	h.extra["/data"] = 100
	w.wait(10 * time.Minute)
	w.want(diskRows, "/data resolved manual", "/data open -")
}

func TestFR_ALERT_05_L10_4_ADiskThatComesAndGoesDoesNotFillTheTimeline(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	w, h := twoFullDisks(t)
	gone := func() {
		delete(h.extra, "/data")
		w.wait(12 * time.Minute)
		w.want(diskLedes, "/data on web is no longer reported. If you removed it on purpose, press Mark resolved.", "/var on web is above 90% used.")
		h.extra["/data"] = 96
		w.wait(3 * time.Minute)
		w.want(diskLedes, "/data on web is above 90% used.", "/var on web is above 90% used.")
	}
	for range 8 {
		gone()
	}
	w.want(notedLines, "/data on web is no longer reported.", "/data on web is reported again.")
	w.clock.Jump(24 * time.Hour)
	gone()
	w.want(notedLines, "/data on web is no longer reported.", "/data on web is reported again.",
		"/data on web is no longer reported.", "/data on web is reported again.")
}
