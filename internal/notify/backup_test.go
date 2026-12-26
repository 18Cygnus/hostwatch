package notify_test

import (
	"strings"
	"testing"
	"time"
)

func TestFR_ALERT_13_FR_BACKUP_05_BothBackupAlertsAtOnceArriveAsOneMessage(t *testing.T) {
	t.Parallel()
	s := newMutedWorld(t)
	s.config("UPDATE alert_rules SET enabled = (kind = 'backup_stale')")
	s.config("UPDATE backup_settings SET s3_enabled = 1, s3_endpoint = 'https://s3.example.test', s3_bucket = 'b', last_success_at = 1")
	s.config("UPDATE hub_settings SET created_at = ?", s.clock.Now().Add(-100*time.Hour).Unix())
	s.elapse(20 * time.Minute)
	got := s.net.received()
	if len(got) != 1 {
		t.Fatal("messages:", s.titles())
	}
	for _, title := range []string{"Backups are stale", "Backups to S3 are stale"} {
		if !strings.Contains(got[0].title+got[0].body, title) {
			t.Error("missing", title, got[0])
		}
	}
	s.config("UPDATE backup_settings SET last_success_at = ?", s.clock.Now().Unix())
	s.elapse(20 * time.Minute)
	want(t, "only the backup itself recovered", s.titles()[1:], []string{"Recovered: Backups are stale"})
	s.config(`INSERT INTO backup_runs (id, trigger, status, started_at, finished_at, size_bytes, sha256, app_version, schema_version, s3_status)
		VALUES ('bkp_00000000000000000000000001', 'manual', 'ok', ?1, ?1, 1, printf('%064d', 1), 'v', 1, 'ok')`, s.clock.Now().Unix())
	s.elapse(20 * time.Minute)
	want(t, "then the copy", s.titles()[2:], []string{"Recovered: Backups to S3 are stale"})
}
