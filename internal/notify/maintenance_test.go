package notify_test

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/ids"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

const everyHost = `{"rules":"*","hosts":"*"}`

func (w *queueWorld) plan(window storeconfig.Window) string {
	w.t.Helper()
	window.ID, window.Name, window.Enabled = w.newID(ids.Maintenance), "planned", true
	if window.Affects == "" {
		window.Affects = everyHost
	}
	if err := w.db.Hostwatch.Writer.Do(w.ctx, func(tx *sqlitex.Tx) error {
		return storeconfig.SaveWindow(w.ctx, tx, window)
	}); err != nil {
		w.t.Fatal(err)
	}
	return window.ID
}

func once(from, to time.Duration) storeconfig.Window {
	return storeconfig.Window{Kind: "once", StartsAt: testkit.Epoch.Add(from).Unix(), EndsAt: testkit.Epoch.Add(to).Unix()}
}

func TestFR_ALERT_09_AWindowSendsNothingAndSpeaksOnceAtItsEndOfWhatStillFires(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	s.plan(once(5*time.Minute, time.Hour))
	s.minutes(10)
	still := s.fire(hostOffline, "web", "web stopped reporting")
	gone := s.fire(hostOffline, "db", "db stopped reporting")
	s.minutes(20)
	s.recover(gone)
	s.minutes(29)
	want(t, "messages inside", s.sent(), nil)
	s.minutes(10)
	want(t, "messages", titlesOf(s.sent()), []string{"Still firing: web stopped reporting (maintenance ended)"})
	want(t, "timeline", s.timeline(still),
		[]string{"muted: Notifications muted", "unmuted: Mute ended", "notified: Mute ended message sent to phone"})
}

func TestFR_ALERT_09_ARecoveryInsideAWindowReachesThoseWhoHeardTheAlert(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.plan(once(5*time.Minute, time.Hour))
	s.minutes(10)
	s.recover(incident)
	s.minutes(40)
	want(t, "messages inside", titlesOf(s.sent()), []string{"web stopped reporting"})
	s.minutes(20)
	want(t, "messages", titlesOf(s.sent()), []string{"web stopped reporting", "Recovered: web stopped reporting"})
}

func TestFR_ALERT_09_AWindowCoversOnlyWhatItNames(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	s.config("INSERT INTO groups (id, name) VALUES ('grp_00000000000000000000000001', 'prod')")
	web, api := s.host("web"), s.host("api")
	s.config("UPDATE hosts SET group_id = 'grp_00000000000000000000000001' WHERE id = ?", api)
	window := once(0, 3*time.Hour)
	window.Affects = `{"rules":["` + hostOffline + `"],"hosts":["` + web + `"],"groups":["grp_00000000000000000000000001"]}`
	s.plan(window)
	s.fire(hostOffline, "web", "named host")
	s.fire(hostOffline, "api", "named group")
	s.fire(diskFull, "web", "another rule")
	s.fire(hostOffline, "db", "another host")
	s.fire(hostOffline, "", "no host")
	s.minutes(5)
	got := titlesOf(s.sent())
	slices.Sort(got)
	want(t, "messages", got, []string{"another host", "another rule", "no host"})
}

func TestFR_ALERT_09_HostsAllCoversAnAlertWithNoHostAndADisabledOrDeletedWindowCoversNothing(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]string{"disabled": "UPDATE maintenance_windows SET enabled = 0", "deleted": "DELETE FROM maintenance_windows"} {
		t.Run(name, func(t *testing.T) {
			s := newMuteSender(t)
			s.plan(once(0, 3*time.Hour))
			s.fire(hostOffline, "", "no host")
			s.minutes(5)
			want(t, "messages inside", s.sent(), nil)
			s.config(end)
			s.minutes(2)
			want(t, "messages", titlesOf(s.sent()), []string{"Still firing: no host (maintenance ended)"})
		})
	}
}

func TestFR_ALERT_09_L4_3_AWeeklyWindowThatPassesTwiceSpeaksAfterEachRunOnly(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	s.config("UPDATE alert_rules SET remind_every_seconds = 0")
	s.plan(storeconfig.Window{Kind: "weekly", Weekdays: 1 << 4, StartTime: "00:10", Minutes: 20})
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.minutes(45)
	want(t, "messages", titlesOf(s.sent()), []string{"web stopped reporting", "Still firing: web stopped reporting (maintenance ended)"})
	s.clock.Advance(7*24*time.Hour - 45*time.Minute)
	s.restart()
	s.wire()
	s.minutes(45)
	want(t, "messages", titlesOf(s.sent())[2:], []string{"Still firing: web stopped reporting (maintenance ended)"})
	want(t, "still open", []string{s.scalar(s.db.Hostwatch, "SELECT status FROM incidents WHERE id = ?", incident)}, []string{"open"})
}

func TestFR_ALERT_09_L4_8_AChangedTimeZoneMovesTheRunningWindowAtTheNextPass(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	s.plan(storeconfig.Window{Kind: "weekly", Weekdays: 1 << 4, StartTime: "00:00", Minutes: 120})
	incident := s.fire(hostOffline, "web", "web stopped reporting")
	s.minutes(5)
	want(t, "messages inside", s.sent(), nil)
	s.config("UPDATE hub_settings SET timezone = 'Asia/Jakarta'")
	s.minutes(2)
	want(t, "messages once the window is elsewhere", titlesOf(s.sent()), []string{"Still firing: web stopped reporting (maintenance ended)"})
	s.config("UPDATE hub_settings SET timezone = 'UTC'")
	s.minutes(2)
	want(t, "held again", []string{s.scalar(s.db.Hostwatch, "SELECT held_since IS NOT NULL FROM incidents WHERE id = ?", incident)}, []string{"1"})
}

func TestFR_ALERT_09_S6_WhatNobodyHeardOfIsNotHeldAfterItRecoveredUnderAWindowThatNeverEnds(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	s.plan(storeconfig.Window{Kind: "weekly", Weekdays: 127, StartTime: "00:00", Minutes: 2880})
	for range 2 {
		id := s.fire(diskFull, "web", "disk")
		if err := s.db.Hostwatch.Writer.Do(s.ctx, func(tx *sqlitex.Tx) error {
			_, err := storeconfig.CloseIncident(s.ctx, tx, id, storeconfig.Closing{Reason: "recovered", Event: "recovered", Text: "Recovered",
				ActorLabel: "system", At: s.clock.Now()})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		s.minutes(10)
	}
	want(t, "resolved, never told, still held",
		[]string{s.scalar(s.db.Hostwatch, "SELECT count(*) FROM incidents WHERE held_since IS NOT NULL")}, []string{"0"})
}

func TestFR_ALERT_09_AGroupWindowCoversAChecksAlertByTheGroupOfTheCheck(t *testing.T) {
	t.Parallel()
	s := newMuteSender(t)
	s.config("INSERT INTO groups (id, name) VALUES ('grp_00000000000000000000000001', 'prod')")
	host := s.host("web")
	s.config("UPDATE hosts SET group_id = 'grp_00000000000000000000000001' WHERE id = ?", host)
	s.config(`INSERT INTO checks (id, name, type, target, host_id) VALUES ('chk_00000000000000000000000001', 'own', 'icmp', 'example.test', ?)`, host)
	s.config(`INSERT INTO checks (id, name, type, target, group_id) VALUES ('chk_00000000000000000000000002', 'prod', 'icmp', 'example.test',
		'grp_00000000000000000000000001')`)
	window := once(0, 3*time.Hour)
	window.Affects = `{"rules":"*","hosts":[],"groups":["grp_00000000000000000000000001"]}`
	for n, title := range []string{"a check of another group", "a check of the group"} {
		id := s.fire(checkFails, "web", title)
		s.config("UPDATE incidents SET subject_type = 'check', check_id = ? WHERE id = ?", fmt.Sprintf("chk_%026d", n+1), id)
	}
	s.plan(window)
	s.minutes(5)
	want(t, "messages", titlesOf(s.sent()), []string{"a check of another group"})
}
