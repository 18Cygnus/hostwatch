package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/secrets"
	"github.com/18cygnus/hostwatch/internal/store/readmodel"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

func s3Body(fake *testkit.S3, over map[string]any) string {
	body := map[string]any{"s3_enabled": true, "s3_endpoint": fake.URL, "s3_bucket": fake.Bucket, "s3_region": testkit.S3Region,
		"s3_path_style": true, "s3_prefix": "hw", "s3_access_key": testkit.S3AccessKey, "s3_secret_key": testkit.S3SecretKey}
	for field, value := range over {
		if value == "omit" {
			delete(body, field)
		} else {
			body[field] = value
		}
	}
	out, _ := json.Marshal(body)
	return string(out)
}

func (w *backupWorld) fakeS3(t *testing.T) *testkit.S3 {
	t.Helper()
	return testkit.NewS3(t, w.clock.Now)
}

func (w *backupWorld) storedSecret(t *testing.T) (blob []byte, keyID string) {
	t.Helper()
	if err := w.db.Hostwatch.Reader.Do(t.Context(), func(tx *sqlitex.Tx) error {
		return tx.QueryRow("SELECT s3_secret_enc, coalesce(s3_key_id, '') FROM backup_settings").Scan(&blob, &keyID)
	}); err != nil {
		t.Fatal(err)
	}
	return blob, keyID
}

func (w *backupWorld) state(t *testing.T) string {
	t.Helper()
	return w.strings(t, `SELECT s3_enabled || '|' || coalesce(s3_endpoint, '') || '|' || coalesce(s3_bucket, '') || '|' || coalesce(s3_region, '')
		|| '|' || s3_prefix || '|' || s3_path_style || '|' || coalesce(s3_access_key, '') || '|' || (s3_secret_enc IS NOT NULL) || '|' || keep_count
		FROM backup_settings`)[0]
}

func TestFR_BACKUP_01_U8d_V5_S3IsTakenOffWithTheSentenceTheScreenSends(t *testing.T) {
	w := newBackupWorld(t)
	w.patch(t, s3Body(w.fakeS3(t), nil), 200)
	got := into[settingsView](t, w.patch(t, `{"s3_enabled":false,"s3_endpoint":null,"s3_bucket":null,"s3_access_key":null,"s3_secret_key":null}`, 200), 200)
	if got.S3Enabled || got.S3SecretSet || got.S3Endpoint != nil || got.S3AccessKey != nil {
		t.Fatalf("%+v", got)
	}
	if state := w.state(t); state != "0|||"+testkit.S3Region+"|hw|1||0|14" {
		t.Fatal(state)
	}
}

func TestFR_BACKUP_05_AC_SEC_22_TheSecretIsSealedAndNeverComesBack(t *testing.T) {
	w := newBackupWorld(t)
	fake := w.fakeS3(t)
	run := w.backUp(t)
	before := w.published()
	rec := w.patch(t, s3Body(fake, nil), 200)
	got := into[settingsView](t, rec, 200)
	if !got.S3Enabled || !got.S3SecretSet || got.S3NeedsReentry || *got.S3Endpoint != fake.URL || *got.S3Bucket != fake.Bucket ||
		*got.S3Region != testkit.S3Region || got.S3Prefix != "hw" || !got.S3PathStyle || *got.S3AccessKey != testkit.S3AccessKey {
		t.Fatalf("%s", rec.Body)
	}
	if w.published() == before {
		t.Fatal("not published")
	}
	blob, keyID := w.storedSecret(t)
	plain, err := w.key.Open(secrets.S3Secret(), blob)
	if err != nil || string(plain) != testkit.S3SecretKey || keyID != w.key.ID() {
		t.Fatal(string(plain), err, keyID)
	}
	want := `ada@example.test backup_settings  ok {"fields":["s3_access_key","s3_bucket","s3_enabled","s3_endpoint","s3_path_style","s3_prefix","s3_region","s3_secret_key"]}`
	if audits := w.audits(t, "backup.settings_update"); !slices.Equal(audits, []string{want}) {
		t.Fatal(audits)
	}
	for _, place := range []string{rec.Body.String(), w.do_(t, "GET", "/api/v1/backups/settings", "", "", 200).Body.String(), w.logs.String()} {
		if strings.Contains(place, testkit.S3SecretKey) {
			t.Fatal("the secret is readable:", place)
		}
	}
	for deadline := time.Now().Add(10 * time.Second); w.item(t, run.ID).S3Status != "ok"; time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("saving did not send the newest backup", fake.Requests())
		}
	}
	if sent := w.item(t, run.ID); sent.S3Key == nil || !strings.HasPrefix(*sent.S3Key, "hw/backup-") {
		t.Fatalf("%+v", sent)
	}
}

func TestFR_BACKUP_05_ANewDestinationGetsTheNewestBackupRightAway(t *testing.T) {
	w := newBackupWorld(t)
	first, second := w.fakeS3(t), w.fakeS3(t)
	w.backUp(t)
	arrives := func(fake *testkit.S3) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); len(fake.Keys()) == 0; time.Sleep(2 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("never arrived", fake.Requests())
			}
		}
	}
	w.patch(t, s3Body(first, nil), 200)
	arrives(first)
	for deadline := time.Now().Add(10 * time.Second); w.strings(t, "SELECT s3_status FROM backup_runs")[0] != "ok"; time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("not recorded")
		}
	}
	w.patch(t, s3Body(second, nil), 200)
	arrives(second)
}

func TestFR_BACKUP_05_NothingSaidAboutTheOldDestinationOutlivesAMove(t *testing.T) {
	for _, moved := range []string{`{"s3_prefix":"new"}`, `{"s3_bucket":"other","s3_secret_key":"x"}`, `{"s3_endpoint":"https://s3.example.invalid","s3_secret_key":"x"}`} {
		w := newBackupWorld(t)
		w.patch(t, s3Body(w.fakeS3(t), map[string]any{"s3_enabled": false}), 200)
		for i, row := range []string{"'ok', NULL", "'failed', 's3_timeout'", "'ok', 'verify_failed'", "'none', 'disk_full'"} {
			w.exec(t, `INSERT INTO backup_runs (id, trigger, status, started_at, app_version, schema_version, s3_status, error)
				VALUES ('bkp_0000000000000000000000000`+string(rune('A'+i))+`', 'manual', 'failed', 1, 'v', 1, `+row+`)`)
		}
		w.exec(t, "UPDATE backup_settings SET last_error = 's3_timeout', last_error_at = 5")
		w.patch(t, `{"s3_region":"elsewhere","s3_path_style":true,"keep_count":3}`, 200)
		if got := w.strings(t, "SELECT group_concat(s3_status, ' ') FROM backup_runs")[0]; got != "ok failed ok none" {
			t.Fatal("a change that moves nothing forgot", got)
		}
		w.patch(t, moved, 200)
		got := w.strings(t, "SELECT group_concat(s3_status || ':' || coalesce(error, ''), ' ') FROM backup_runs")[0]
		if got != "none: none: none:verify_failed none:disk_full" {
			t.Fatal(moved, got)
		}
		if left := w.strings(t, "SELECT coalesce(last_error, '') || coalesce(last_error_at, '') FROM backup_settings")[0]; left != "" {
			t.Fatal(moved, left)
		}
	}
}

func TestFR_BACKUP_05_SwitchingS3OffThroughTheAPIStopsTheUploadOnItsWay(t *testing.T) {
	w := newBackupWorld(t)
	fake := w.fakeS3(t)
	started, stopped := make(chan struct{}, 1), make(chan struct{}, 1)
	fake.SetFault(func(_ http.ResponseWriter, r *http.Request, _ []byte) bool {
		if r.Method != http.MethodPut {
			return false
		}
		started <- struct{}{}
		select {
		case <-r.Context().Done():
			stopped <- struct{}{}
		case <-time.After(20 * time.Second):
		}
		return true
	})
	w.backUp(t)
	w.patch(t, s3Body(fake, nil), 200)
	<-started
	w.patch(t, `{"s3_enabled":false}`, 200)
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("the upload goes on")
	}
}

func TestFR_BACKUP_05_SwitchingS3OffForgetsWhyTheLastCopyFailed(t *testing.T) {
	w := newBackupWorld(t)
	w.patch(t, s3Body(w.fakeS3(t), nil), 200)
	for reason, want := range map[string]string{"s3_access_denied": "", "s3_retention_timeout": "", "disk_full": "disk_full"} {
		w.patch(t, `{"s3_enabled":true}`, 200)
		w.exec(t, "UPDATE backup_settings SET last_error = ?, last_error_at = 1", reason)
		w.patch(t, `{"keep_count":`+strconv.Itoa(len(reason))+`}`, 200)
		if got := w.strings(t, "SELECT last_error FROM backup_settings")[0]; got != reason {
			t.Fatal("a change that switches nothing off forgot", got)
		}
		w.patch(t, `{"s3_enabled":false}`, 200)
		if got := w.strings(t, "SELECT coalesce(last_error, '') FROM backup_settings")[0]; got != want {
			t.Fatal(reason, got)
		}
	}
}

func TestFR_BACKUP_05_TheSecretIsKeptUnlessSentAndNullClearsIt(t *testing.T) {
	w := newBackupWorld(t)
	fake := w.fakeS3(t)
	w.patch(t, s3Body(fake, nil), 200)
	first, _ := w.storedSecret(t)
	w.patch(t, `{"keep_count":3,"s3_prefix":"other","s3_region":null,"s3_path_style":true}`, 200)
	if kept, _ := w.storedSecret(t); string(kept) != string(first) {
		t.Fatal("the secret changed")
	}
	w.patch(t, `{"s3_secret_key":"ANOTHERSECRET"}`, 200)
	blob, _ := w.storedSecret(t)
	if plain, err := w.key.Open(secrets.S3Secret(), blob); err != nil || string(plain) != "ANOTHERSECRET" {
		t.Fatal(string(plain), err)
	}
	rec := w.patch(t, `{"s3_secret_key":null}`, 422)
	if !strings.Contains(rec.Body.String(), `"s3_secret_key"`) || !strings.Contains(rec.Body.String(), "validation_failed") {
		t.Fatal(rec.Body)
	}
	got := into[settingsView](t, w.patch(t, `{"s3_secret_key":null,"s3_enabled":false}`, 200), 200)
	if blob, keyID := w.storedSecret(t); got.S3SecretSet || blob != nil || keyID != "" {
		t.Fatal(got.S3SecretSet, blob, keyID)
	}
	count := len(w.audits(t, "backup.settings_update"))
	w.patch(t, `{"s3_secret_key":null}`, 200)
	if len(w.audits(t, "backup.settings_update")) != count {
		t.Fatal("clearing nothing was audited")
	}
}

func TestFR_BACKUP_05_AC_SEC_10_EnteringTheSecretAgainSettlesTheKeyState(t *testing.T) {
	w := newBackupWorld(t)
	w.patch(t, s3Body(w.fakeS3(t), nil), 200)
	w.exec(t, "UPDATE backup_settings SET s3_needs_reentry = 1")
	w.exec(t, "UPDATE secret_meta SET key_state = 'mismatch'")
	got := into[settingsView](t, w.patch(t, `{"s3_secret_key":"`+testkit.S3SecretKey+`"}`, 200), 200)
	if state := w.strings(t, "SELECT key_state FROM secret_meta")[0]; got.S3NeedsReentry || state != "ok" {
		t.Fatal(got.S3NeedsReentry, state)
	}
}

type meanwhile struct {
	outbound
	do func()
}

func (m meanwhile) CheckURL(ctx context.Context, url string) error {
	m.do()
	return m.outbound.CheckURL(ctx, url)
}

func TestFR_AUTH_09_AC_SEC_10_ASessionRevokedWhileTheAddressIsLookedUpSavesAndTestsNothing(t *testing.T) {
	for name, call := range map[string]request{
		"save": {method: "PATCH", url: "/api/v1/backups/settings"},
		"test": {method: "POST", url: "/api/v1/backups/test-target"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newBackupWorld(t)
			fake := w.fakeS3(t)
			log := slog.New(slog.DiscardHandler)
			guard := meanwhile{testkit.Guard(), func() { w.exec(t, "UPDATE sessions SET revoked_at = 1, revoked_reason = 'admin'") }}
			handlers := AccountHandlers(w.auth, w.clock, log)
			maps.Copy(handlers, BackupHandlers(w.db, w.backups, w.key, guard, w.config, func(string) (string, bool) { return "", false },
				func(string, any) {}, w.clock, log))
			w.handler = w.serve(log, handlers)
			call.as, call.body = w.admin, s3Body(fake, nil)
			if name == "test" {
				call.body = `{"target":"s3","s3":` + call.body + `}`
			}
			if rec := w.call(t, call.url, call); rec.Code != http.StatusUnauthorized {
				t.Fatal(rec.Code, rec.Body)
			}
			if got := w.state(t); got != "0|||||0||0|14" || len(fake.Requests()) != 0 {
				t.Fatal(got, fake.Requests())
			}
		})
	}
}

func TestAC_SEC_07_G_11_FR_BACKUP_05_ANewDestinationNeedsTheSecretAgain(t *testing.T) {
	w := newBackupWorld(t)
	fake, other := w.fakeS3(t), w.fakeS3(t)
	w.patch(t, s3Body(fake, nil), 200)
	before := w.state(t)
	for _, body := range []string{`{"s3_endpoint":"` + other.URL + `","keep_count":3}`, `{"s3_bucket":"elsewhere"}`,
		`{"s3_endpoint":null,"s3_enabled":false}`, `{"s3_bucket":null,"s3_enabled":false}`} {
		rec := w.patch(t, body, 422)
		if !strings.Contains(rec.Body.String(), `"secret_required"`) || !strings.Contains(rec.Body.String(), `"s3_secret_key"`) {
			t.Fatal(body, rec.Body)
		}
		if w.state(t) != before {
			t.Fatal(body, "changed", w.state(t))
		}
	}
	if len(other.Requests()) != 0 {
		t.Fatal("the new address heard from the hub", other.Requests())
	}
	w.patch(t, `{"s3_endpoint":"`+other.URL+`","s3_secret_key":"`+testkit.S3SecretKey+`"}`, 200)
	w.patch(t, `{"s3_bucket":"elsewhere","s3_secret_key":"`+testkit.S3SecretKey+`"}`, 200)
	w.patch(t, `{"s3_secret_key":null,"s3_endpoint":"`+fake.URL+`","s3_enabled":false}`, 200)
	w.patch(t, `{"s3_bucket":"third"}`, 200)
}

func TestFR_BACKUP_05_5_AC_SEC_09_EachS3SettingIsChecked(t *testing.T) {
	w := newBackupWorld(t)
	fake := w.fakeS3(t)
	for _, tt := range []struct {
		body   string
		code   string
		field  string
		status int
	}{
		{s3Body(fake, map[string]any{"s3_endpoint": "http://169.254.169.254"}), "target_blocked", "s3_endpoint", 422},
		{s3Body(fake, map[string]any{"s3_endpoint": "http://10.0.0.5:9000"}), "target_blocked", "s3_endpoint", 422},
		{s3Body(fake, map[string]any{"s3_endpoint": "http://user:pw@10.0.0.5"}), "target_has_credentials", "s3_endpoint", 422},
		{s3Body(fake, map[string]any{"s3_endpoint": "nas.lan:9000"}), "validation_failed", "s3_endpoint", 422},
		{s3Body(fake, map[string]any{"s3_endpoint": fake.URL + "/bucket"}), "validation_failed", "s3_endpoint", 422},
		{s3Body(fake, map[string]any{"s3_endpoint": ""}), "validation_failed", "s3_endpoint", 422},
		{s3Body(fake, map[string]any{"s3_bucket": "UPPER"}), "validation_failed", "s3_bucket", 422},
		{s3Body(fake, map[string]any{"s3_bucket": "ab"}), "validation_failed", "s3_bucket", 422},
		{s3Body(fake, map[string]any{"s3_bucket": strings.Repeat("a", 64)}), "validation_failed", "s3_bucket", 422},
		{s3Body(fake, map[string]any{"s3_bucket": "a/b"}), "validation_failed", "s3_bucket", 422},
		{s3Body(fake, map[string]any{"s3_region": "a b"}), "validation_failed", "s3_region", 422},
		{s3Body(fake, map[string]any{"s3_region": "a/b"}), "validation_failed", "s3_region", 422},
		{s3Body(fake, map[string]any{"s3_access_key": "a b"}), "validation_failed", "s3_access_key", 422},
		{s3Body(fake, map[string]any{"s3_access_key": "a/b"}), "validation_failed", "s3_access_key", 422},
		{s3Body(fake, map[string]any{"s3_access_key": "a,b"}), "validation_failed", "s3_access_key", 422},
		{s3Body(fake, map[string]any{"s3_secret_key": ""}), "validation_failed", "s3_secret_key", 422},
		{s3Body(fake, map[string]any{"s3_secret_key": "a\nb"}), "validation_failed", "s3_secret_key", 422},
		{s3Body(fake, map[string]any{"s3_secret_key": strings.Repeat("a", 257)}), "validation_failed", "s3_secret_key", 422},
		{s3Body(fake, map[string]any{"s3_prefix": "a/../b"}), "validation_failed", "s3_prefix", 422},
		{s3Body(fake, map[string]any{"s3_prefix": "./b"}), "validation_failed", "s3_prefix", 422},
		{s3Body(fake, map[string]any{"s3_prefix": "a\x00b"}), "validation_failed", "s3_prefix", 422},
		{s3Body(fake, map[string]any{"s3_prefix": strings.Repeat("a", 201)}), "validation_failed", "s3_prefix", 422},
		{s3Body(fake, map[string]any{"s3_endpoint": "omit"}), "validation_failed", "s3_endpoint", 422},
		{s3Body(fake, map[string]any{"s3_bucket": "omit"}), "validation_failed", "s3_bucket", 422},
		{s3Body(fake, map[string]any{"s3_access_key": "omit"}), "validation_failed", "s3_access_key", 422},
		{s3Body(fake, map[string]any{"s3_secret_key": "omit"}), "validation_failed", "s3_secret_key", 422},
		{s3Body(fake, map[string]any{"s3_path_style": false}), "validation_failed", "s3_path_style", 422},
		{`{"s3_prefix":null}`, "", "", 400}, {`{"s3_enabled":null}`, "", "", 400}, {`{"s3_secret_key":5}`, "", "", 400},
	} {
		rec := w.call(t, "/api/v1/backups/settings", request{method: "PATCH", url: "/api/v1/backups/settings", body: tt.body, as: w.admin})
		w.clock.Advance(time.Minute)
		if rec.Code != tt.status || !strings.Contains(rec.Body.String(), `"`+tt.code) && tt.code != "" ||
			tt.field != "" && !strings.Contains(rec.Body.String(), `"`+tt.field+`"`) {
			t.Errorf("%s: %d %s, want %d %s on %s", tt.body, rec.Code, rec.Body, tt.status, tt.code, tt.field)
		}
	}
	if got := w.state(t); got != "0|||||0||0|14" {
		t.Fatal("something was saved", got)
	}
	w.patch(t, s3Body(fake, map[string]any{"s3_prefix": "", "s3_region": nil, "s3_bucket": "a.b-3"}), 200)
	w.patch(t, `{"s3_endpoint":"https://s3.example.invalid","s3_path_style":false,"s3_secret_key":"x"}`, 200)
}

func (w *backupWorld) test(t *testing.T, body string, status int) probeResult {
	t.Helper()
	w.clock.Advance(time.Minute)
	rec := w.call(t, "/api/v1/backups/test-target", request{method: "POST", url: "/api/v1/backups/test-target", body: body, as: w.admin})
	if rec.Code != status {
		t.Fatalf("%s: %d %s, want %d", body, rec.Code, rec.Body, status)
	}
	var got probeResult
	if status == 200 {
		got = into[probeResult](t, rec, 200)
	}
	return got
}

func stepsOf(r probeResult) string {
	var out []string
	for _, step := range r.Steps {
		if step.OK != (step.Error == nil) {
			return "a step disagrees with itself"
		}
		name := step.Name
		if !step.OK {
			name += "=" + *step.Error
		}
		out = append(out, name)
	}
	return strings.Join(out, " ")
}

func TestFR_BACKUP_05_3_TestTargetWithADraftAndWithWhatIsSaved(t *testing.T) {
	w := newBackupWorld(t)
	fake := w.fakeS3(t)
	draft := `{"target":"s3","s3":` + s3Body(fake, map[string]any{"s3_enabled": "omit"}) + `}`
	before := w.published()
	got := w.test(t, draft, 200)
	if !got.OK || got.Error != nil || got.Target != "s3" || got.TestedAt.IsZero() || stepsOf(got) != "resolve connect write read delete" {
		t.Fatalf("%+v %s", got, stepsOf(got))
	}
	if w.state(t) != "0|||||0||0|14" || len(fake.Keys()) != 0 || w.published() == before {
		t.Fatal("a test saved or left something", w.state(t), fake.Keys())
	}
	if audits := w.audits(t, "backup.test_target"); !slices.Equal(audits, []string{"ada@example.test backup_target s3 ok {\"draft\":true}"}) {
		t.Fatal(audits)
	}
	w.patch(t, s3Body(fake, nil), 200)
	for _, body := range []string{`{"target":"s3"}`, `{"target":"s3","s3":{}}`} {
		if got := w.test(t, body, 200); !got.OK {
			t.Fatalf("%s", stepsOf(got))
		}
		if audits := w.audits(t, "backup.test_target"); !strings.HasSuffix(audits[len(audits)-1], " ok {}") {
			t.Fatal("a test of what is saved counts as a draft", audits)
		}
	}
	if seen := fake.Requests(); !strings.HasPrefix(seen[len(seen)-1], "DELETE /hw-backups/hw/hostwatch-probe-") {
		t.Fatal("the saved prefix was not used", seen)
	}
	got = w.test(t, `{"target":"s3","s3":{"s3_secret_key":"WRONG"}}`, 200)
	if got.OK || got.Error == nil || *got.Error != "access_denied" || stepsOf(got) != "resolve connect write=access_denied" {
		t.Fatalf("%+v %s", got, stepsOf(got))
	}
	if audits := w.audits(t, "backup.test_target"); !strings.HasSuffix(audits[len(audits)-1], ` error {"draft":true}`) {
		t.Fatal(audits)
	}
	for body, want := range map[string]string{
		`{"target":"s3","s3":{"s3_region":"nowhere"}}`:                                             "wrong_region",
		`{"target":"s3","s3":{"s3_region":null}}`:                                                  "wrong_region",
		`{"target":"s3","s3":{"s3_bucket":"other","s3_secret_key":"` + testkit.S3SecretKey + `"}}`: "bucket_not_found",
	} {
		if got := w.test(t, body, 200); got.Error == nil || *got.Error != want {
			t.Fatal(body, stepsOf(got))
		}
	}
	if got := w.test(t, `{"target":"s3","s3":{"s3_prefix":"drafts"}}`, 200); !got.OK {
		t.Fatal(stepsOf(got))
	}
	if !slices.ContainsFunc(fake.Requests(), func(r string) bool {
		return strings.HasPrefix(r, "PUT /hw-backups/drafts/hostwatch-probe-")
	}) {
		t.Fatal("the drafted prefix was not used", fake.Requests())
	}
}

func TestFR_BACKUP_05_5_G_11_TestTargetRefusals(t *testing.T) {
	w := newBackupWorld(t)
	fake, other := w.fakeS3(t), w.fakeS3(t)
	w.patch(t, s3Body(fake, map[string]any{"s3_enabled": false}), 200)
	requests := len(fake.Requests())
	for body, status := range map[string]int{
		`{"target":"s3","s3":{"s3_endpoint":"` + other.URL + `"}}`:                          422,
		`{"target":"s3","s3":{"s3_bucket":"other"}}`:                                        422,
		`{"target":"s3","s3":{"s3_secret_key":null}}`:                                       422,
		`{"target":"s3","s3":{"s3_endpoint":"http://169.254.169.254","s3_secret_key":"x"}}`: 422,
		`{"target":"s3","s3":{"s3_path_style":false}}`:                                      422,
		`{"target":"s3","s3":{"s3_bucket":"NO"}}`:                                           422,
		`{"target":"elsewhere"}`:                                                            422,
		`{}`:                                                                                422,
		`{"target":"s3","s3":{"nonsense":1}}`:                                               400,
		`{"target":"s3","extra":1}`:                                                         400,
	} {
		w.test(t, body, status)
	}
	if len(other.Requests()) != 0 || len(fake.Requests()) != requests {
		t.Fatal("a refused test reached a server", other.Requests(), fake.Requests()[requests:])
	}
	w.exec(t, "UPDATE backup_settings SET s3_needs_reentry = 1")
	w.test(t, `{"target":"s3"}`, 409)
	if got := w.test(t, `{"target":"s3","s3":{"s3_secret_key":"`+testkit.S3SecretKey+`"}}`, 200); !got.OK {
		t.Fatal(stepsOf(got))
	}
	w.as(t, w.viewer, "POST", "/api/v1/backups/test-target", "", `{"target":"s3"}`, 403)
}

func TestFR_BACKUP_05_TestTargetForTheFolderAndItsRateLimit(t *testing.T) {
	w := newBackupWorld(t)
	now := func(body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		rec := w.call(t, "/api/v1/backups/test-target", request{method: "POST", url: "/api/v1/backups/test-target", body: body, as: w.admin})
		if rec.Code != status {
			t.Fatalf("%s: %d %s, want %d", body, rec.Code, rec.Body, status)
		}
		return rec
	}
	for range testBurst {
		if got := into[probeResult](t, now(`{"target":"local"}`, 200), 200); !got.OK || got.Target != "local" || stepsOf(got) != "write read delete" {
			t.Fatal(stepsOf(got))
		}
	}
	if rec := now(`{"target":"local"}`, 429); rec.Header().Get("Retry-After") == "" || !strings.Contains(rec.Body.String(), "tested several times") {
		t.Fatal(rec.Body)
	}
	now(`{"target":"s3","s3":`+s3Body(w.fakeS3(t), map[string]any{"s3_enabled": "omit"})+`}`, 200)
}

func TestFR_BACKUP_05_4_TheAnswerSaysTheBucketMustBePrivateAndWhatAnArchiveHolds(t *testing.T) {
	w := newBackupWorld(t)
	warning := w.settings(t).BucketWarning
	for _, word := range []string{"private", "not encrypted", "email", "password", "token hashes", "IP addresses", "audit log", "master key"} {
		if !strings.Contains(warning, word) {
			t.Errorf("the warning does not mention %q: %s", word, warning)
		}
	}
}

func TestFR_ALERT_13_FR_BACKUP_05_SwitchingS3OnThroughTheAPIStartsItsOwnClock(t *testing.T) {
	w := newBackupWorld(t)
	w.exec(t, "UPDATE hub_settings SET created_at = 1")
	stale := func() bool {
		t.Helper()
		w.exec(t, "UPDATE backup_settings SET last_success_at = ?", w.clock.Now().Unix())
		var status string
		if err := w.db.Hostwatch.Reader.Do(t.Context(), func(tx *sqlitex.Tx) error {
			got, err := readmodel.HubStatus(t.Context(), tx, readmodel.StatusInput{Now: w.clock.Now().Unix(), Admin: true, WithoutMetrics: true})
			status = string(got)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return strings.Contains(status, `"backup_stale"`)
	}
	w.patch(t, s3Body(w.fakeS3(t), map[string]any{"s3_secret_key": "WRONG"}), 200)
	w.clock.Advance(35 * time.Hour)
	if stale() {
		t.Fatal("judged before its time")
	}
	w.clock.Advance(2 * time.Hour)
	if !stale() {
		t.Fatal("no copy for 37 hours and nothing says so")
	}
}

func TestFR_BACKUP_05_ANewKeyOrSwitchingS3OnForgetsWhyTheLastCopyFailed(t *testing.T) {
	w := newBackupWorld(t)
	w.patch(t, s3Body(w.fakeS3(t), nil), 200)
	for _, c := range []struct{ body, reason, left string }{
		{`{"s3_secret_key":"` + testkit.S3SecretKey + `"}`, "s3_secret_needs_reentry", ""},
		{`{"s3_access_key":"another","s3_secret_key":"` + testkit.S3SecretKey + `"}`, "s3_access_denied", ""},
		{`{"s3_region":"elsewhere"}`, "disk_full", "disk_full"},
		{`{"keep_count":5}`, "s3_timeout", "s3_timeout"},
		{`{"s3_enabled":false}`, "s3_timeout", ""},
		{`{"s3_enabled":true,"s3_secret_key":"` + testkit.S3SecretKey + `"}`, "s3_access_denied", ""},
	} {
		w.exec(t, "UPDATE backup_settings SET last_error = ?, last_error_at = 5", c.reason)
		w.patch(t, c.body, 200)
		if got := w.strings(t, "SELECT coalesce(last_error, '') FROM backup_settings")[0]; got != c.left {
			t.Errorf("%s after %q: %q, want %q", c.body, c.reason, got, c.left)
		}
	}
}
