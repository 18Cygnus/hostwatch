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
