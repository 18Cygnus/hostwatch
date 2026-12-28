package alert

import (
	"context"
	"testing"
	"time"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const notAlertedText = "hostwatch does not alert about disks opened from the file manager."

func fileManagerHost(t *testing.T, presets ...string) (*world, *simHost) {
	t.Helper()
	w := newWorld(t)
	w.only(presets...)
	h := w.host("web")
	h.up = true
	return w, h
}

func openedFromTheFileManager(t *testing.T) (*world, *simHost) {
	t.Helper()
	w, h := fileManagerHost(t, "disk_almost_full")
	h.extra["/srv/usb"] = 96
	h.extra["/data"] = 97
	w.wait(3 * time.Minute)
	w.want(diskRows, "/data open -", "/srv/usb open -")
	w.exec(`UPDATE incidents SET dedup_key = replace(dedup_key, '/srv/usb', '/run/media/arya/usb'), note = 'Mount: /run/media/arya/usb',
		notify_count = 1 WHERE dedup_key LIKE '%|mount:/srv/usb'`)
	delete(h.extra, "/srv/usb")
	h.extra["/run/media/arya/usb"] = 96
	return w, h
}

func (w *world) told() (out []string) {
	w.t.Helper()
	if err := w.db.Hostwatch.Reader.Do(context.Background(), func(tx *sqlitex.Tx) error {
		list, err := storeconfig.Notifiables(context.Background(), tx, w.clock.Now(), 0)
		for _, n := range list {
			out = append(out, n.Mount+" "+n.Status)
		}
		return err
	}); err != nil {
		w.t.Fatal(err)
	}
	return out
}

func TestFR_ALERT_05_ARY118_ADiskOpenedFromTheFileManagerOpensNoAlert(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	w, h := fileManagerHost(t, "disk_almost_full", "disk_will_fill")
	for _, mount := range []string{"/run/media/arya/WININSTALL", "/media/arya/USB", "/media/single", "/run/media/single",
		"/media/arya/deep/er", "/mnt/nas", "/srv/media/arya/x"} {
		h.extra[mount] = 99.99
	}
	w.fitting = true
	w.wait(150 * time.Minute)
	w.want(`SELECT substr(dedup_key, instr(dedup_key, '|mount:') + 7) FROM incidents GROUP BY 1 ORDER BY 1`,
		"/media/arya/deep/er", "/media/single", "/mnt/nas", "/run/media/single", "/srv/media/arya/x")
	for _, preset := range []string{"disk_almost_full", "disk_will_fill"} {
		if s := w.described(preset); s.Health != "ok" || len(s.NoData) > 0 {
			t.Error(preset, s.Health, s.NoData)
		}
	}
}

func TestFR_INC_02_ARY118_AnAlertOpenForSuchADiskIsClosedOnceWithoutAMessage(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	for name, before := range map[string]func(*world, *simHost){
		"open":            func(*world, *simHost) {},
		"acknowledged":    func(w *world, _ *simHost) { w.exec("UPDATE incidents SET status = 'ack', acked_at = 1") },
		"disk unplugged":  func(_ *world, h *simHost) { delete(h.extra, "/run/media/arya/usb") },
		"the host silent": func(_ *world, h *simHost) { h.up = false },
		"held by a mute": func(w *world, _ *simHost) {
			w.exec("UPDATE incidents SET held_since = ?", w.clock.Now().Unix())
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w, h := openedFromTheFileManager(t)
			before(w, h)
			w.restart()
			w.published()
			w.wait(10 * time.Minute)
			usb := " FROM incidents WHERE dedup_key LIKE '%/run/media/arya/usb'"
			w.want("SELECT status || ' ' || resolve_reason || ' | ' || lede"+usb, "resolved out_of_scope | "+notAlertedText)
			w.want("SELECT type || ' | ' || text FROM incident_events WHERE incident_id = (SELECT id"+usb+") AND type <> 'opened'",
				"resolved | "+notAlertedText)
			for _, line := range w.told() {
				if line == "/run/media/arya/usb resolved" {
					t.Error("a message would be sent for the closed alert")
				}
			}
			w.want("SELECT count(*) FROM incidents WHERE dedup_key LIKE '%/run/media/arya/usb'", "1")
			w.want("SELECT status FROM incidents WHERE dedup_key LIKE '%|mount:/data' AND status = 'resolved'")
		})
	}
}

func TestFR_INC_02_ARY118_AnotherDiskClosedForItsRuleSaysSo(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	w, h := fileManagerHost(t, "disk_almost_full")
	h.extra["/data"] = 97
	w.wait(3 * time.Minute)
	other := w.host("db")
	w.exec("UPDATE alert_rules SET scope_type = 'host', scope_id = ? WHERE id = ?", other.id, w.rule("disk_almost_full"))
	w.wait(time.Minute)
	w.want("SELECT resolve_reason || ' | ' || lede FROM incidents", "out_of_scope | /data on web is above 90% used.")
	w.want("SELECT text FROM incident_events WHERE type = 'resolved'", "Closed because the rule no longer covers it")
}

func TestFR_INC_02_ARY118_AMarkResolvedLatchOnSuchADiskIsReleased(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	w, _ := openedFromTheFileManager(t)
	w.exec("UPDATE incidents SET status = 'resolved', resolve_reason = 'manual', resolved_at = 1, manual_latch = 1 WHERE dedup_key LIKE '%/run/media/arya/usb'")
	w.wait(time.Minute)
	w.want("SELECT resolve_reason || ' ' || manual_latch FROM incidents WHERE dedup_key LIKE '%/run/media/arya/usb'", "manual 0")
}

func TestFR_INC_02_ARY118_SuchAnAlertCannotBeReopened(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	w, _ := openedFromTheFileManager(t)
	w.wait(time.Minute)
	why := func(like string) (out string) {
		id := w.column("SELECT id FROM incidents WHERE dedup_key LIKE ?", like)[0]
		if err := w.db.Hostwatch.Reader.Do(context.Background(), func(tx *sqlitex.Tx) (err error) {
			incident, err := storeconfig.IncidentByID(context.Background(), tx, id)
			if err != nil {
				return err
			}
			out, err = Unjudged(context.Background(), tx, incident)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if got := why("%/run/media/arya/usb"); got != notAlertedText {
		t.Errorf("reopen of the file manager disk: %q", got)
	}
	if got := why("%|mount:/data"); got != "" {
		t.Errorf("reopen of /data is refused: %q", got)
	}
}
