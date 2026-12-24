package alert

import (
	"context"
	"testing"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func loaded(t *testing.T, statements ...string) []Rule {
	t.Helper()
	db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: t.TempDir(), Readers: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	var rules []Rule
	if err := db.Hostwatch.Writer.Do(context.Background(), func(tx *sqlitex.Tx) (err error) {
		for _, statement := range statements {
			if _, err := tx.Exec(statement); err != nil {
				return err
			}
		}
		rules, err = Rules(t.Context(), tx, "")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return rules
}

func byPreset(t *testing.T, rules []Rule, key string) Rule {
	t.Helper()
	for _, r := range rules {
		if r.PresetKey == key {
			return r
		}
	}
	t.Fatal("no rule", key)
	return Rule{}
}

func TestFR_ALERT_13_TheBackupRuleIsReadWithItsBackupSettings(t *testing.T) {
	for statement, want := range map[string]BackupStaleParams{
		"SELECT 1": {MaxAgeHours: 36, BackupsEnabled: true},
		"UPDATE backup_settings SET stale_after_hours = 48, enabled = 0": {MaxAgeHours: 48},
	} {
		got := byPreset(t, loaded(t, statement), "backup_stale").Params.(*BackupStaleParams)
		if *got != want {
			t.Error(statement, *got, "want", want)
		}
	}
}

func TestFR_ALERT_03_A1_AStoredRuleOutsideItsLimitsIsBrokenAndTheOthersAreRead(t *testing.T) {
	for preset, broken := range map[string][]string{
		"check_failing": {`{"fail_count":"3"}`, `{"fail_count":2.5}`, `{"fail_count":2,"fail_count":3}`, `{"fail_count":null}`,
			`{"fail_count":0}`, `{"recover_count":11}`},
		"disk_almost_full": {`{}`, `{"metric":"mem_available","threshold":10}`, `{"metric":"cpu","threshold":50}`,
			`{"metric":"cpu","op":"ge","threshold":50}`, `{"metric":"cpu","op":"lt","threshold":50}`},
		"disk_will_fill": {`{"horizon_seconds":0}`, `{"min_used_pct":100}`},
		"tls_expiring":   {`{"days_left":91}`},
		"host_rebooted":  {`{"uptime_below_seconds":1}`},
	} {
		for _, data := range broken {
			rules := loaded(t, "UPDATE alert_rules SET params_json = '"+data+"' WHERE preset_key = '"+preset+"'")
			for _, r := range rules {
				want := r.PresetKey == preset
				if got := r.Params == nil; got != want || (r.Health == "broken") != want {
					t.Error(preset, data, r.PresetKey, "broken", got, r.Health)
				}
				if want && r.HealthMessage != "invalid stored parameters" {
					t.Error(preset, data, r.HealthMessage)
				}
			}
			if len(rules) != 9 {
				t.Error(len(rules))
			}
		}
	}
	for preset, sound := range map[string]string{"check_failing": `{}`, "host_offline": `{}`, "disk_will_fill": `{}`} {
		if byPreset(t, loaded(t, "UPDATE alert_rules SET params_json = '"+sound+"' WHERE preset_key = '"+preset+"'"), preset).Params == nil {
			t.Error(preset, sound, "takes the defaults")
		}
	}
}
