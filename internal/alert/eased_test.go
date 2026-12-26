package alert

import (
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/alert/dispatch"
	"github.com/18cygnus/hostwatch/internal/ids"
)

const recoveredLines = "SELECT i.rule_kind || ': ' || e.text FROM incident_events e JOIN incidents i ON i.id = e.incident_id WHERE e.type = 'recovered' ORDER BY e.rowid"

func TestFR_ALERT_13_L10_7_AForecastThatEndsSaysHowFullTheDiskIsAndNotThatItRecovered(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	for name, c := range map[string]struct {
		left float64
		want []string
	}{
		"the disk stays almost full": {93, []string{"disk_forecast: It is 93% used and no longer filling up. Disk almost full is still open for it."}},
		"the disk was cleaned":       {40, []string{"metric_threshold: Recovered", "disk_forecast: It is 40% used and no longer filling up."}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.only("disk_will_fill", "disk_almost_full")
			phone := ids.New(ids.Channel, w.clock.Now())
			w.exec("INSERT INTO notification_channels (id, name, type, enabled, key_id, config_enc) VALUES (?, 'phone', 'ntfy', 1, 'test', x'00')", phone)
			w.exec("INSERT INTO alert_rule_channels (rule_id, channel_id) SELECT id, ? FROM alert_rules", phone)
			h := w.filling("web", 88, 6)
			w.grow(h, 40*time.Minute, 6)
			w.want("SELECT rule_kind FROM incidents WHERE status = 'open' ORDER BY rule_kind", "disk_forecast", "metric_threshold")
			d := dispatch.New(w.db, w.clock, Silencer{}, func() {}, func(string, any) {}, slog.New(slog.NewTextHandler(testLog{t}, nil)))
			d.Dispatch(t.Context())
			w.metric("UPDATE notification_outbox SET state = 'sent'")
			w.exec("INSERT INTO incident_events (id, incident_id, ts, type, text, channel_id) SELECT 'iev_' || substr(id, 5), id, opened_at, 'notified', 'Alert sent to phone', ? FROM incidents", phone)
			w.exec("UPDATE incidents SET notify_count = 1")
			w.later(h, func(float64) float64 { return c.left })
			d.Dispatch(t.Context())
			got := w.column(recoveredLines)
			if len(got) != len(c.want) {
				t.Fatal(got)
			}
			for i, line := range got {
				if !strings.HasPrefix(line, c.want[i]) {
					t.Error(got, "want", c.want)
				}
			}
			sent := strings.Join(w.metricColumn("SELECT payload_json FROM notification_outbox WHERE kind = 'resolved'"), "\n")
			eased := c.want[len(c.want)-1][len("disk_forecast: "):]
			for _, part := range []string{`"title":"web disk /var is no longer filling up"`, `"detail":"` + eased + `"`, `"closed":true`} {
				if !strings.Contains(sent, part) {
					t.Error("no", part, "in", sent)
				}
			}
			if recovered := strings.Count(sent, `"recovered":true`); recovered != len(c.want)-1 {
				t.Error(recovered, "messages call it recovered", sent)
			}
		})
	}
}

func TestFR_ALERT_06_L10_1_AReminderGivesTheReadingOfItsOwnDisk(t *testing.T) {
	oneGoroutine(t)
	t.Parallel()
	w := newWorld(t)
	w.only("disk_almost_full")
	h := w.host("web")
	h.up, h.disk, h.extra["/data"] = true, 98, 91
	phone := ids.New(ids.Channel, w.clock.Now())
	w.exec("INSERT INTO notification_channels (id, name, type, enabled, key_id, config_enc) VALUES (?, 'phone', 'ntfy', 1, 'test', x'00')", phone)
	w.exec("INSERT INTO alert_rule_channels (rule_id, channel_id) VALUES (?, ?)", w.rule("disk_almost_full"), phone)
	w.wait(3 * time.Minute)
	d := dispatch.New(w.db, w.clock, Silencer{}, func() {}, func(string, any) {}, slog.New(slog.NewTextHandler(testLog{t}, nil)))
	d.Dispatch(t.Context())
	w.metric("UPDATE notification_outbox SET state = 'sent'")
	h.extra["/data"] = 92
	w.wait(2 * time.Minute)
	w.exec("UPDATE incidents SET next_repeat_at = ?", w.clock.Now().Unix())
	d.Dispatch(t.Context())
	sent := strings.Join(w.metricColumn("SELECT payload_json FROM notification_outbox WHERE kind = 'repeat'"), "\n")
	for _, part := range []string{`"title":"web disk /data at 92%"`, `"title":"web disk /var at 98%"`} {
		if !strings.Contains(sent, part) {
			t.Error("no", part, "in", sent)
		}
	}
}
