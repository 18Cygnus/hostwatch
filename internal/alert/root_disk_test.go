package alert

import (
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/alert/dispatch"
	"github.com/18cygnus/hostwatch/internal/ids"
	"github.com/18cygnus/hostwatch/internal/store/readmodel"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const (
	titledRows = "SELECT title || ' | ' || lede FROM incidents ORDER BY rowid"
	rootGone   = "The disk on web is no longer reported. If you removed it on purpose, press Mark resolved."
)

func (w *world) firingNames(preset string) (out []string) {
	w.t.Helper()
	if err := w.db.Hostwatch.Reader.Do(w.t.Context(), func(tx *sqlitex.Tx) error {
		statuses, err := readmodel.RuleStatuses(w.t.Context(), tx, w.rule(preset), w.clock.Now())
		if err == nil {
			for _, f := range statuses[w.rule(preset)].Firing {
				out = append(out, f.SubjectName)
			}
		}
		return err
	}); err != nil {
		w.t.Fatal(err)
	}
	slices.Sort(out)
	return out
}

func TestFR_NOTIF_05_TheRootDiskIsNotWrittenAsASlash(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	w := newWorld(t)
	w.only("disk_almost_full")
	phone := ids.New(ids.Channel, w.clock.Now())
	w.exec("INSERT INTO notification_channels (id, name, type, enabled, key_id, config_enc) VALUES (?, 'phone', 'ntfy', 1, 'test', x'00')", phone)
	w.exec("INSERT INTO alert_rule_channels (rule_id, channel_id) VALUES (?, ?)", w.rule("disk_almost_full"), phone)
	w.exec("UPDATE alert_rules SET remind_every_seconds = 3600")
	h := w.host("web")
	h.up, h.disk, h.extra["/"] = true, 95, 96
	w.wait(3 * time.Minute)
	w.want(titledRows, "web disk at 96% | The disk on web is above 90% used.", "web disk /var at 95% | /var on web is above 90% used.")
	w.want("SELECT note FROM incidents ORDER BY rowid", "Mount: /", "Mount: /var")
	if got := strings.Join(w.firingNames("disk_almost_full"), ", "); got != "web, web /var" {
		t.Error("names on the rules page:", got)
	}

	d := dispatch.New(w.db, w.clock, Silencer{}, func() {}, func(string, any) {}, slog.New(slog.NewTextHandler(testLog{t}, nil)))
	sent := func(kind string) string {
		d.Dispatch(t.Context())
		out := strings.Join(w.metricColumn("SELECT payload_json FROM notification_outbox WHERE kind = ?", kind), "\n")
		w.metric("UPDATE notification_outbox SET state = 'sent'")
		return out
	}
	said := func(kind string, parts ...string) {
		t.Helper()
		got := sent(kind)
		for _, part := range parts {
			if !strings.Contains(got, part) {
				t.Error(kind, "has no", part, "in", got)
			}
		}
	}
	said("firing", `"title":"web disk at 96%"`, `"detail":"The disk on web is above 90% used."`, `"title":"web disk /var at 95%"`)
	w.exec("INSERT INTO incident_events (id, incident_id, ts, type, text, channel_id) SELECT 'iev_' || substr(id, 5), id, opened_at, 'notified', 'Alert sent to phone', ? FROM incidents", phone)
	w.exec("UPDATE incidents SET notify_count = 1")
	w.wait(12 * time.Minute)
	w.exec("UPDATE incidents SET next_repeat_at = ?", w.clock.Now().Unix())
	said("repeat", `"title":"web disk at 96%"`, `"detail":"The disk on web is above 90% used."`, `"title":"web disk /var at 95%"`)
	h.extra["/"] = 40
	w.wait(3 * time.Minute)
	said("resolved", `"title":"web disk"`)

	h.extra["/"] = 96
	w.wait(3 * time.Minute)
	delete(h.extra, "/")
	w.wait(12 * time.Minute)
	w.want("SELECT lede FROM incidents WHERE status = 'open' AND dedup_key LIKE '%|mount:/'", rootGone)
	w.want(notedLines, "The disk on web is no longer reported.")
	h.extra["/"] = 96
	w.wait(time.Minute)
	w.want(notedLines, "The disk on web is no longer reported.", "The disk on web is reported again.")
	delete(h.extra, "/")
	w.unreported(24 * time.Hour)
	w.want("SELECT lede FROM incidents WHERE resolve_reason = 'out_of_scope'",
		"The disk has not been reported for 24 hours, so this alert is closed. If it comes back full, you get a new one.")
}

func TestFR_METRIC_08_TheForecastOfTheRootDiskIsNotWrittenAsASlash(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	for name, c := range map[string]struct {
		pct  func(ago float64) float64
		want string
	}{
		"filling": {func(ago float64) float64 { return 95 - 3*ago },
			"web disk is filling up | The disk on web is 95% used, and will be full in about 100 minutes at the current rate."},
		"full": {func(float64) float64 { return 100 }, "web disk full | The disk on web has almost no space left (100% used)."},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.only("disk_will_fill")
			h := w.filling("web", 30, 0)
			w.history(h, "/", 360, c.pct)
			w.wait(7 * time.Minute)
			w.want(titledRows, c.want)
			w.want("SELECT note FROM incidents", "Mount: /")
		})
	}
}
