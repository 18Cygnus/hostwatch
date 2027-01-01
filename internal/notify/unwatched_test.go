package notify_test

import (
	"testing"
	"time"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func TestFR_ALERT_16_ARY125_NothingStillWaitingIsSentForADiskSwitchedOff(t *testing.T) {
	t.Parallel()
	for name, waiting := range map[string]func(s *sender, fire func() string){
		"in the group wait": func(s *sender, fire func() string) { fire() },
		"for a retry": func(s *sender, fire func() string) {
			s.net.status(500)
			fire()
			s.elapse(45*time.Second, time.Second)
			s.net.status(200)
		},
		"for a quiet morning": func(s *sender, fire func() string) {
			s.config("UPDATE hub_settings SET quiet_enabled = 1, quiet_start = '00:00', quiet_end = '07:00', digest_time = '08:00'")
			fire()
			s.minutes(30)
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newMuteSender(t)
			host := s.host("web")
			waiting(s, func() string {
				id := s.fire(diskFull, "web", "web disk /data at 91%")
				s.config("UPDATE incidents SET dedup_key = rule_id || '|host:' || host_id || '|mount:/data', metric_key = 'disk' WHERE id = ?", id)
				return id
			})
			if err := s.db.Hostwatch.Writer.Do(s.ctx, func(tx *sqlitex.Tx) error {
				if _, err := storeconfig.SetDiskAlerts(s.ctx, tx, host, "/data", false, "", s.clock.Now().Unix()); err != nil {
					return err
				}
				_, err := storeconfig.CloseUnwatchedDisk(s.ctx, tx, host, "/data", storeconfig.Closing{Reason: "out_of_scope", Event: "resolved", Text: "off", At: s.clock.Now()})
				return err
			}); err != nil {
				t.Fatal(err)
			}
			s.d.Dispatch(s.ctx)
			s.elapse(26*time.Hour, 15*time.Second)
			want(t, "messages", s.sent(), nil)
		})
	}
}
