package alert

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/alert/dispatch"
	"github.com/18cygnus/hostwatch/internal/ids"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func TestFR_ALERT_06_L8_8_TheMessageNamesTheMountAndAReminderDropsTheOldEstimate(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.only("disk_will_fill")
	phone := ids.New(ids.Channel, w.clock.Now())
	if err := w.db.Hostwatch.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
		if err := storeconfig.SaveChannel(context.Background(), tx, storeconfig.Channel{ID: phone, Name: "phone", Type: "ntfy",
			Enabled: true, KeyID: "test", ConfigEnc: []byte("unread")}); err != nil {
			return err
		}
		_, err := storeconfig.BindUrgencies(context.Background(), tx, phone, []string{"wake"}, 0)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	w.grow(w.filling("web", 76, 6), 8*time.Minute, 6)
	d := dispatch.New(w.db, w.clock, dispatch.NoSuppression{}, func() {}, func(string, any) {}, slog.New(slog.NewTextHandler(testLog{t}, nil)))
	d.Dispatch(context.Background())
	w.metric("UPDATE notification_outbox SET state = 'sent'")
	w.clock.Advance(4*time.Hour + time.Second)
	d.Dispatch(context.Background())
	for kind, detail := range map[string]string{
		"firing": `"detail":"/var on web is 76.6% used, and will be full in about 4 hours at the current rate."`,
		"repeat": `"detail":"/var on web is 76.6% used."`,
	} {
		payload := w.metricColumn("SELECT payload_json FROM notification_outbox WHERE kind = ?", kind)
		if len(payload) != 1 || !strings.Contains(payload[0], `"title":"web disk is filling up"`) || !strings.Contains(payload[0], detail) {
			t.Error(kind, payload)
		}
	}
}
