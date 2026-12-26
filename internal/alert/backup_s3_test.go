package alert

import (
	"context"
	"log/slog"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/alert/dispatch"
	"github.com/18cygnus/hostwatch/internal/ids"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/readmodel"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func (w *world) backupRun(ago time.Duration, s3 string, failure any) {
	w.t.Helper()
	at := w.clock.Now().Add(-ago).Unix()
	w.exec(`INSERT INTO backup_runs (id, trigger, status, started_at, finished_at, size_bytes, sha256, app_version, schema_version, s3_status, error)
		VALUES (?, 'scheduled', 'ok', ?, ?, 1, ?, 'v', 1, ?, ?)`, ids.New(ids.Backup, w.clock.Now()), at, at, strings.Repeat("a", 64), s3, failure)
}

func (w *world) s3Changed(ago time.Duration, fields string) {
	w.t.Helper()
	w.exec(`INSERT INTO audit_events (id, ts, actor_label, action, target_type, meta_json)
		VALUES (?, ?, 'ada', 'backup.settings_update', 'backup_settings', ?)`,
		ids.New(ids.Audit, w.clock.Now()), w.clock.Now().Add(-ago).Unix(), `{"fields":[`+fields+`]}`)
}

func (w *world) s3On(ago time.Duration) {
	w.t.Helper()
	w.exec("UPDATE backup_settings SET s3_enabled = 1, s3_endpoint = 'https://s3.example.test', s3_bucket = 'b'")
	w.s3Changed(ago, `"s3_bucket","s3_enabled","s3_endpoint"`)
}

func (w *world) lede() (lede string) {
	w.t.Helper()
	if err := w.db.Hostwatch.Reader.Do(context.Background(), func(tx *sqlitex.Tx) error {
		return tx.QueryRow("SELECT lede FROM incidents").Scan(&lede)
	}); err != nil {
		w.t.Fatal(err)
	}
	return lede
}

func (w *world) status() string {
	w.t.Helper()
	var out string
	if err := w.db.Hostwatch.Reader.Do(context.Background(), func(tx *sqlitex.Tx) error {
		got, err := readmodel.HubStatus(context.Background(), tx, readmodel.StatusInput{Now: w.clock.Now().Unix(), Admin: true, WithoutMetrics: true})
		out = string(got)
		return err
	}); err != nil {
		w.t.Fatal(err)
	}
	return out
}

func TestFR_ALERT_13_FR_BACKUP_05_TheRuleTheBannerAndTheChecklistJudgeTheCopyToS3Alike(t *testing.T) {
	const h = time.Hour
	for name, c := range map[string]struct {
		set   func(*world)
		stale bool
		ready bool
	}{
		"no S3, an old failed copy from before": {func(w *world) { w.backupRun(50*h, "failed", "s3_timeout"); w.backupRun(h, "none", nil) }, false, false},
		"a copy 35 hours old":                   {func(w *world) { w.s3On(100 * h); w.backupRun(35*h, "ok", nil); w.backupRun(h, "failed", "s3_timeout") }, false, false},
		"a copy 37 hours old":                   {func(w *world) { w.s3On(100 * h); w.backupRun(37*h, "ok", nil); w.backupRun(h, "none", nil) }, true, false},
		"a fresh copy":                          {func(w *world) { w.s3On(100 * h); w.backupRun(h, "ok", nil) }, false, true},
		"just switched on":                      {func(w *world) { w.s3On(35 * h); w.backupRun(h, "failed", "s3_timeout") }, false, false},
		"switched on too long ago with no copy": {func(w *world) { w.s3On(37 * h); w.backupRun(h, "failed", "s3_timeout") }, true, false},
		"switched on long ago, seen only by the hub's age": {func(w *world) {
			w.exec("UPDATE backup_settings SET s3_enabled = 1, s3_endpoint = 'https://s3.example.test', s3_bucket = 'b'")
			w.exec("UPDATE hub_settings SET created_at = ?", w.clock.Now().Add(-37*h).Unix())
		}, true, false},
		"moved a moment ago":             {func(w *world) { w.s3On(100 * h); w.s3Changed(h, `"s3_prefix"`) }, false, false},
		"switched on again a moment ago": {func(w *world) { w.s3On(100 * h); w.s3Changed(h, `"s3_enabled"`) }, false, false},
		"only the key was entered again": {func(w *world) { w.s3On(100 * h); w.s3Changed(h, `"s3_secret_key","s3_region"`) }, true, false},
		"a copy dated far ahead":         {func(w *world) { w.s3On(100 * h); w.backupRun(-2*h, "ok", nil) }, true, false},
		"a copy dated a little ahead":    {func(w *world) { w.s3On(100 * h); w.backupRun(-30*time.Minute, "ok", nil) }, false, true},
		"restored with its bucket, the last copy it knows is old": {func(w *world) {
			w.s3On(100 * h)
			w.backupRun(37*h, "ok", nil)
			w.backupRun(13*h, "none", nil)
			w.exec("UPDATE hub_settings SET restored_at = ?", w.clock.Now().Add(-h).Unix())
		}, false, true},
		"restored too long ago and nothing copied since": {func(w *world) {
			w.s3On(100 * h)
			w.backupRun(60*h, "ok", nil)
			w.exec("UPDATE hub_settings SET restored_at = ?", w.clock.Now().Add(-37*h).Unix())
		}, true, false},
		"a restore dated far ahead": {func(w *world) {
			w.s3On(100 * h)
			w.exec("UPDATE hub_settings SET restored_at = ?", w.clock.Now().Add(2*h).Unix())
		}, true, false},
		"a change dated far ahead": {func(w *world) { w.s3On(100 * h); w.s3Changed(-2*h, `"s3_enabled"`) }, true, false},
		"a new backup is no excuse for copies that were failing": {func(w *world) {
			w.s3On(100 * h)
			w.backupRun(40*h, "ok", nil)
			w.backupRun(2*h, "failed", "s3_timeout")
			w.backupRun(0, "none", nil)
		}, true, false},
		"a backup dated far ahead is not one on its way": {func(w *world) { w.s3On(100 * h); w.backupRun(-2*h, "none", nil) }, true, false},
		"a backup that failed on the hub is not one on its way": {func(w *world) {
			w.s3On(100 * h)
			w.backupRun(0, "none", nil)
			w.exec("UPDATE backup_runs SET status = 'failed'")
		}, true, false},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.only("backup_stale")
			w.exec("UPDATE hub_settings SET created_at = ?", w.clock.Now().Add(-1000*h).Unix())
			w.exec("UPDATE backup_settings SET last_success_at = ?", w.clock.Now().Add(-h).Unix())
			c.set(w)
			w.wait(time.Minute)
			want := map[bool]string{false: "0", true: "1"}[c.stale]
			w.want("SELECT count(*) FROM incidents", want)
			status := w.status()
			if got := strings.Contains(status, `"backup_stale"`); got != c.stale || !strings.Contains(status, `"stale":`+map[bool]string{false: "false", true: "true"}[c.stale]) {
				t.Error("the banner:", status)
			}
			if got := strings.Contains(status, `"s3_configured":true`); got != c.ready {
				t.Error("the checklist:", status)
			}
		})
	}
}

func TestFR_ALERT_13_FR_BACKUP_05_TheAlertNamesS3AndWhy(t *testing.T) {
	for code, words := range map[string]string{
		"s3_access_denied":        "the storage refused the key",
		"s3_bucket_not_found":     "the storage has no bucket of that name",
		"s3_wrong_region":         "the storage expects another region",
		"s3_clock_skew":           "the clock of the hub or of the storage is wrong",
		"s3_connect_failed":       "the storage did not answer",
		"s3_timeout":              "the storage did not answer",
		"s3_dns_failed":           "the name of the storage was not found",
		"s3_tls_failed":           "the secure connection to the storage failed",
		"s3_blocked_target":       "the hub does not connect to that address",
		"s3_not_stored":           "the storage said yes and does not have the file",
		"s3_secret_needs_reentry": "the S3 secret has to be entered again",
		"s3_folder_missing":       "the backup folder of the hub does not answer",
		"s3_http_3xx":             "the storage address redirects elsewhere",
		"s3_http_4xx":             "the storage refused the request",
		"s3_http_5xx":             "the storage had an error",
		"s3_bad_endpoint":         "the storage address cannot be used",
		"s3_bad_response":         "the storage sent an answer the hub cannot read",
		"s3_incomplete":           "the transfer was cut off",
		"s3_interrupted":          "the copy was stopped before it finished",
		"s3_object_not_found":     "the storage did not find the file",
		"s3_too_large":            "the storage sent more than expected",
		"s3_failed":               "it did not go through",
		"s3_a_code_of_tomorrow":   "it did not go through",
		"s3_archive_damaged":      "the newest backup on the hub is damaged",
		"verify_failed":           "the newest backup on the hub is damaged",
		"s3_archive_unreadable":   "the hub could not read the backup file",
	} {
		w := newWorld(t)
		w.only("backup_stale")
		w.s3On(100 * time.Hour)
		w.backupRun(time.Hour, "failed", code)
		w.wait(time.Minute)
		w.want("SELECT title FROM incidents", "Backups to S3 are stale")
		w.want("SELECT runbook_snapshot <> '' FROM incidents", "1")
		if got := w.lede(); got != "No backup has reached S3 for more than 36 hours: "+words+"." {
			t.Error(code, got)
		}
	}
}

func TestFR_ALERT_13_FR_BACKUP_05_AReasonIsNotBorrowedFromBeforeTheLastCopy(t *testing.T) {
	w := newWorld(t)
	w.only("backup_stale")
	w.s3On(100 * time.Hour)
	w.backupRun(50*time.Hour, "failed", "s3_access_denied")
	w.backupRun(40*time.Hour, "ok", nil)
	w.wait(time.Minute)
	if got := w.lede(); got != "No backup has reached S3 for more than 36 hours." {
		t.Error(got)
	}
}

func TestFR_ALERT_13_FR_BACKUP_05_WhenNoBackupIsMadeAtAllTheAlertSpeaksOfThat(t *testing.T) {
	w := newWorld(t)
	w.only("backup_stale")
	w.s3On(100 * time.Hour)
	w.exec("UPDATE backup_settings SET last_success_at = 1")
	w.wait(time.Minute)
	w.standing("Backups are stale", "Backups to S3 are stale")
}

func TestFR_ALERT_13_FR_BACKUP_05_TheAlertStaysUntilACopyArrives(t *testing.T) {
	w := newWorld(t)
	w.only("backup_stale")
	w.s3On(100 * time.Hour)
	w.wait(time.Minute)
	w.want("SELECT status FROM incidents", "open")
	w.s3Changed(0, `"s3_bucket"`)
	w.wait(20 * time.Minute)
	w.want("SELECT status FROM incidents", "open")
	w.backupRun(0, "none", nil)
	w.wait(20 * time.Minute)
	w.want("SELECT status FROM incidents", "open")
	w.newestBackup(0, "none", nil)
	w.backupRun(time.Hour, "ok", nil)
	w.wait(20 * time.Minute)
	w.want("SELECT status FROM incidents", "resolved")
}

func (w *world) newestBackup(ago time.Duration, s3 string, failure any) {
	w.t.Helper()
	w.backupRun(ago, s3, failure)
	w.exec("UPDATE backup_settings SET last_success_at = ?", w.clock.Now().Add(-ago).Unix())
}

func TestFR_ALERT_13_FR_BACKUP_05_S3WithTheNewestBackupIsNotStaleWhenTheHubStopsMakingThem(t *testing.T) {
	w := newWorld(t)
	w.only("backup_stale")
	w.s3On(100 * time.Hour)
	w.newestBackup(50*time.Hour, "ok", nil)
	w.wait(time.Minute)
	w.standing("Backups are stale")
	if status := w.status(); !strings.Contains(status, `"s3_configured":true`) {
		t.Error("the checklist:", status)
	}
}

func TestFR_ALERT_13_FR_BACKUP_05_TheAlertEndsOnceS3HasTheNewestBackupHoweverOld(t *testing.T) {
	w := newWorld(t)
	w.only("backup_stale")
	w.s3On(100 * time.Hour)
	w.newestBackup(50*time.Hour, "failed", "s3_timeout")
	w.wait(time.Minute)
	w.standing("Backups are stale", "Backups to S3 are stale")
	w.exec("UPDATE backup_runs SET s3_status = 'ok', error = NULL")
	w.wait(time.Minute)
	w.standing("Backups are stale")
	w.want("SELECT resolve_reason FROM incidents WHERE title = 'Backups to S3 are stale'", "recovered")
}

func TestFR_ALERT_13_FR_BACKUP_05_TheFirstBackupAfterAPauseHasAnHourToReachS3(t *testing.T) {
	for name, c := range map[string]struct {
		s3      string
		failure any
		after   time.Duration
		open    []string
	}{
		"on its way":              {"none", nil, 55 * time.Minute, nil},
		"not there after an hour": {"none", nil, 65 * time.Minute, []string{"Backups to S3 are stale"}},
		"tried once without luck": {"failed", "s3_timeout", 55 * time.Minute, nil},
		"the copy failed":         {"failed", "s3_timeout", 65 * time.Minute, []string{"Backups to S3 are stale"}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.only("backup_stale")
			w.s3On(100 * time.Hour)
			w.backupRun(50*time.Hour, "ok", nil)
			w.newestBackup(0, c.s3, c.failure)
			w.wait(c.after)
			w.standing(c.open...)
		})
	}
}

func TestFR_ALERT_13_FR_BACKUP_05_ARestoreDoesNotSayThatTheCopiesWorkAgain(t *testing.T) {
	w := newWorld(t)
	w.only("backup_stale")
	w.exec("UPDATE backup_settings SET last_success_at = ?", w.clock.Now().Unix())
	w.s3On(100 * time.Hour)
	w.backupRun(50*time.Hour, "ok", nil)
	w.wait(time.Minute)
	w.want("SELECT status FROM incidents", "open")
	w.exec("UPDATE hub_settings SET restored_at = ?", w.clock.Now().Unix())
	w.wait(20 * time.Minute)
	w.want("SELECT status FROM incidents", "open")
	w.backupRun(0, "ok", nil)
	w.wait(20 * time.Minute)
	w.want("SELECT status FROM incidents", "resolved")
}

func TestFR_ALERT_13_FR_BACKUP_05_SwitchingS3OffClosesItsAlertWithoutCallingItRecovered(t *testing.T) {
	w := newWorld(t)
	w.only("backup_stale")
	w.s3On(100 * time.Hour)
	w.wait(time.Minute)
	w.want("SELECT title || ' ' || status FROM incidents", "Backups to S3 are stale open")
	w.exec("UPDATE backup_settings SET s3_enabled = 0")
	w.wait(time.Minute)
	w.want("SELECT status || ' ' || resolve_reason FROM incidents", "resolved out_of_scope")
	w.want("SELECT count(*) FROM incidents", "1")
	w.exec("UPDATE backup_settings SET last_success_at = 1")
	w.wait(time.Minute)
	w.want("SELECT title FROM incidents WHERE status = 'open'", "Backups are stale")
}

func TestFR_ALERT_13_FR_BACKUP_05_SwitchingS3OffLeavesAnAlertAboutTheBackupItself(t *testing.T) {
	w := newWorld(t)
	w.only("backup_stale")
	w.s3On(100 * time.Hour)
	w.exec("UPDATE backup_settings SET last_success_at = 1")
	w.wait(time.Minute)
	w.exec("UPDATE backup_settings SET s3_enabled = 0")
	w.wait(time.Minute)
	w.standing("Backups are stale")
}

func TestFR_ALERT_13_FR_BACKUP_05_TheMessageOnThePhoneSaysWhyAndTheRunbookPointsAtWhatIsThere(t *testing.T) {
	for name, c := range map[string]struct {
		local        int64
		title        string
		detail, step string
		absent       string
	}{
		"the copy": {0, "Backups to S3 are stale", `"detail":"No backup has reached S3 for more than 36 hours: the storage refused the key."`,
			"Open Settings, then Backups: it says what is wrong with the copy to S3", "read the last error"},
		"the backup itself": {1, "Backups are stale", `"detail":"There has been no successful backup for more than 36 hours."`,
			"Open Settings, then Backups, and read the last error", "the storage refused the key"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.only("backup_stale")
			phone := ids.New(ids.Channel, w.clock.Now())
			if err := w.db.Hostwatch.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
				if err := storeconfig.SaveChannel(context.Background(), tx, storeconfig.Channel{ID: phone, Name: "phone", Type: "ntfy",
					Enabled: true, KeyID: "test", ConfigEnc: []byte("unread")}); err != nil {
					return err
				}
				_, err := storeconfig.BindUrgencies(context.Background(), tx, phone, []string{"today"}, 0)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			w.s3On(100 * time.Hour)
			w.backupRun(time.Hour, "failed", "s3_access_denied")
			if c.local != 0 {
				w.exec("UPDATE backup_settings SET last_success_at = ?, s3_enabled = 0", c.local)
			}
			w.wait(time.Minute)
			d := dispatch.New(w.db, w.clock, Silencer{}, func() {}, func(string, any) {}, slog.New(slog.NewTextHandler(testLog{t}, nil)))
			d.Dispatch(context.Background())
			payload := w.metricColumn("SELECT payload_json FROM notification_outbox WHERE kind = 'firing'")
			if len(payload) != 1 || !strings.Contains(payload[0], `"title":"`+c.title+`"`) || !strings.Contains(payload[0], c.detail) ||
				!strings.Contains(payload[0], c.step) || strings.Contains(payload[0], c.absent) {
				t.Fatal(payload)
			}
		})
	}
}

const toS3 = "|hub|copy:s3"

func (w *world) standing(titles ...string) {
	w.t.Helper()
	if got := w.column("SELECT title FROM incidents WHERE status IN ('open', 'ack') ORDER BY title"); !slices.Equal(got, titles) && len(got)+len(titles) > 0 {
		w.t.Fatal("open:", got, "want", titles)
	}
}

func (w *world) phone() (said func() []string) {
	w.t.Helper()
	phone := ids.New(ids.Channel, w.clock.Now())
	if err := w.db.Hostwatch.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
		if err := storeconfig.SaveChannel(context.Background(), tx, storeconfig.Channel{ID: phone, Name: "phone", Type: "ntfy",
			Enabled: true, KeyID: "test", ConfigEnc: []byte("unread")}); err != nil {
			return err
		}
		_, err := storeconfig.BindUrgencies(context.Background(), tx, phone, []string{"today"}, 0)
		return err
	}); err != nil {
		w.t.Fatal(err)
	}
	d := dispatch.New(w.db, w.clock, Silencer{}, func() {}, func(string, any) {}, slog.New(slog.NewTextHandler(testLog{w.t}, nil)))
	return func() []string {
		w.wait(10 * time.Minute)
		d.Dispatch(context.Background())
		out := w.metricColumn("SELECT payload_json FROM notification_outbox WHERE state <> 'sent' ORDER BY id")
		w.metric("UPDATE notification_outbox SET state = 'sent'")
		return out
	}
}

func oneMessage(t *testing.T, got []string, event string, titles ...string) {
	t.Helper()
	if len(got) != 1 || !strings.Contains(got[0], `"event":"`+event+`"`) {
		t.Fatal(got, "want one", event, titles)
	}
	for _, title := range []string{"Backups are stale", "Backups to S3 are stale"} {
		if strings.Contains(got[0], title) != slices.Contains(titles, title) {
			t.Fatal(got[0], "want", titles)
		}
	}
}

func TestFR_ALERT_13_FR_BACKUP_05_AnAlertAboutS3DoesNotHideThatBackupsStoppedToo(t *testing.T) {
	for name, meanwhile := range map[string]func(*world){
		"the S3 alert is open": func(*world) {},
		"the S3 alert was marked resolved": func(w *world) {
			w.exec("UPDATE incidents SET status = 'resolved', resolved_at = ?, resolve_reason = 'manual', manual_latch = 1", w.clock.Now().Unix())
		},
		"the S3 alert is muted": func(w *world) {
			if err := w.db.Hostwatch.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
				return storeconfig.InsertSilence(context.Background(), tx, storeconfig.Silence{ID: ids.New(ids.Silence, w.clock.Now()),
					IncidentID: w.column("SELECT id FROM incidents")[0], StartsAt: w.clock.Now().Unix(), EndsAt: w.clock.Now().Add(100 * time.Hour).Unix()})
			}); err != nil {
				w.t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.only("backup_stale")
			said := w.phone()
			w.s3On(100 * time.Hour)
			w.backupRun(time.Hour, "failed", "s3_access_denied")
			oneMessage(t, said(), "firing", "Backups to S3 are stale")
			meanwhile(w)
			w.exec("UPDATE backup_settings SET last_success_at = ?", w.clock.Now().Add(-48*time.Hour).Unix())
			oneMessage(t, said(), "firing", "Backups are stale")
		})
	}
}

func TestFR_ALERT_13_FR_BACKUP_05_BothStaleAtOnceOpenTwoAlertsThatRecoverEachOnItsOwn(t *testing.T) {
	w := newWorld(t)
	w.only("backup_stale")
	w.s3On(100 * time.Hour)
	w.exec("UPDATE backup_settings SET last_success_at = 1")
	w.wait(time.Minute)
	w.standing("Backups are stale", "Backups to S3 are stale")
	w.exec("UPDATE backup_settings SET last_success_at = ?", w.clock.Now().Unix())
	w.wait(time.Minute)
	w.standing("Backups to S3 are stale")
	w.backupRun(0, "ok", nil)
	w.wait(time.Minute)
	w.standing()
	w.want("SELECT count(*) FROM incidents WHERE resolve_reason = 'recovered'", "2")
}

func TestFR_ALERT_13_FR_BACKUP_05_TheAlertOfAnOlderHubStaysTheOneAboutTheBackupItself(t *testing.T) {
	w := newWorld(t)
	w.only("backup_stale")
	old := ids.New(ids.Incident, w.clock.Now())
	w.exec(`INSERT INTO incidents (id, rule_id, rule_name, rule_kind, urgency, severity, dedup_key, subject_type, title, metric_key, opened_at)
		SELECT ?, id, name, kind, urgency, 'warn', id || '|hub', 'hub', 'Backups are stale', 'backup_age', ? FROM alert_rules WHERE id = ?`,
		old, w.clock.Now().Unix(), w.rule("backup_stale"))
	w.exec("UPDATE backup_settings SET last_success_at = 1")
	w.s3On(100 * time.Hour)
	w.wait(time.Minute)
	w.standing("Backups are stale", "Backups to S3 are stale")
	if got := w.column("SELECT dedup_key FROM incidents WHERE id <> ?", old); !slices.Equal(got, []string{w.rule("backup_stale") + toS3}) {
		t.Fatal(got)
	}
	w.exec("UPDATE backup_settings SET last_success_at = ?", w.clock.Now().Unix())
	w.wait(time.Minute)
	if got := w.column("SELECT status || ' ' || resolve_reason FROM incidents WHERE id = ?", old); !slices.Equal(got, []string{"resolved recovered"}) {
		t.Fatal(got)
	}
}

func TestFR_ALERT_13_FR_INC_02_AnS3AlertCanBeReopenedOnlyWhileS3IsOn(t *testing.T) {
	w := newWorld(t)
	w.only("backup_stale")
	w.s3On(100 * time.Hour)
	w.wait(time.Minute)
	why := func() (out string) {
		t.Helper()
		if err := w.db.Hostwatch.Reader.Do(context.Background(), func(tx *sqlitex.Tx) error {
			incident, err := storeconfig.IncidentByID(context.Background(), tx, w.column("SELECT id FROM incidents")[0])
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
	if got := why(); got != "" {
		t.Fatal(got)
	}
	w.exec("UPDATE backup_settings SET s3_enabled = 0")
	if got := why(); got != "Copying to S3 is switched off." {
		t.Fatal(got)
	}
}

func TestFR_ALERT_13_FR_BACKUP_05_BackupsThatKeepComingDoNotPutTheAlertOff(t *testing.T) {
	w := newWorld(t)
	w.only("backup_stale")
	w.s3On(100 * time.Hour)
	w.backupRun(50*time.Hour, "ok", nil)
	for range 4 {
		w.newestBackup(0, "none", nil)
		w.wait(30 * time.Minute)
	}
	w.standing("Backups to S3 are stale")
}

func (w *world) failedRun(ago time.Duration, status string, failure any) {
	w.t.Helper()
	w.exec(`INSERT INTO backup_runs (id, trigger, status, started_at, app_version, schema_version, error)
		VALUES (?, 'scheduled', ?, ?, 'v', 1, ?)`, ids.New(ids.Backup, w.clock.Now()), status, w.clock.Now().Add(-ago).Unix(), failure)
}

func screenSentences(t *testing.T) map[string]string {
	t.Helper()
	page, err := os.ReadFile("../../web/static/js/31-backups.js")
	if err != nil {
		t.Fatal(err)
	}
	_, table, _ := strings.Cut(string(page), "const BACKUP_FAILURES = {")
	table, _, _ = strings.Cut(table, "\n};")
	out := map[string]string{}
	for _, found := range regexp.MustCompile(`(?m)^  (\w+): \['([^']+)'`).FindAllStringSubmatch(table, -1) {
		out[found[1]] = found[2]
	}
	if len(out) < 6 {
		t.Fatal("the sentences of the screen were not found", out)
	}
	return out
}

func TestFR_ALERT_13_ARY100_TheAlertNamesWhyTheLastBackupFailedAsTheScreenDoes(t *testing.T) {
	want := screenSentences(t)
	want["failed"] = ""
	for code, words := range want {
		w := newWorld(t)
		w.only("backup_stale")
		w.exec("UPDATE hub_settings SET created_at = ?", w.clock.Now().Add(-1000*time.Hour).Unix())
		w.exec("UPDATE backup_settings SET last_success_at = ?", w.clock.Now().Add(-100*time.Hour).Unix())
		w.failedRun(2*time.Hour, "failed", "disk_full")
		w.failedRun(time.Hour, "failed", code)
		w.wait(time.Minute)
		if words != "" {
			words = ": " + words
		}
		if got := w.lede(); got != "There has been no successful backup for more than 36 hours"+words+"." {
			t.Error(code, got)
		}
	}
}

func TestFR_ALERT_13_ARY100_OnlyTheLastFinishedAttemptGivesTheReason(t *testing.T) {
	const h, plain, full = time.Hour, "There has been no successful backup for more than 36 hours.", "There has been no successful backup for more than 36 hours: the disk is full."
	for name, c := range map[string]struct {
		set  func(*world)
		want string
	}{
		"no attempt":                       {func(*world) {}, plain},
		"the last attempt finished":        {func(w *world) { w.failedRun(3*h, "failed", "disk_full"); w.backupRun(2*h, "none", nil) }, plain},
		"one that is running says nothing": {func(w *world) { w.failedRun(2*h, "failed", "disk_full"); w.failedRun(0, "running", nil) }, full},
		"one dated far ahead is not last":  {func(w *world) { w.failedRun(2*h, "failed", "disk_full"); w.failedRun(-2*h, "failed", "interrupted") }, full},
		"a clock a little ahead counts":    {func(w *world) { w.failedRun(2*h, "failed", "interrupted"); w.failedRun(-h/2, "failed", "disk_full") }, full},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.only("backup_stale")
			w.exec("UPDATE hub_settings SET created_at = ?", w.clock.Now().Add(-1000*h).Unix())
			w.exec("UPDATE backup_settings SET last_success_at = ?", w.clock.Now().Add(-100*h).Unix())
			c.set(w)
			w.wait(time.Minute)
			if got := w.lede(); got != c.want {
				t.Error(got)
			}
		})
	}
}
