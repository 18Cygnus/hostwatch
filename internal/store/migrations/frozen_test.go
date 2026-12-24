package migrations_test

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/18cygnus/hostwatch/internal/store/migrations"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func TestFR_BACKUP_07_TheFirstMigrationsAreFrozenSinceTheFirstRelease(t *testing.T) {
	for file, want := range map[string]string{
		"hostwatch/0001_init.sql": "8e89ed39fab96cb03925b893ac23fdef7abf7e7ad8c0d9fe6a3fcd11948fd76b",
		"metrics/0001_init.sql":   "7d3df19a7e00986039fee3bb30f3ce92abe5819f5eb7430996fb903c7c7b59e9",
	} {
		body, err := fs.ReadFile(migrations.FS, file)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(body)
		if got := hex.EncodeToString(sum[:]); got != want {
			t.Errorf("%s is %s: released hubs hold %s, so a schema change is a new migration", file, got, want)
		}
	}
}

func TestFR_BACKUP_07_ASetUpHubOfTheFirstReleaseStillOpens(t *testing.T) {
	released, err := os.ReadFile("testdata/hostwatch-0.1.0-alpha.1.db")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "hostwatch.db"), released, 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: dir})
	if err != nil {
		t.Fatalf("a hub of the first release would not start on this version: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	var admins, hosts int
	var setUp bool
	if err := db.Hostwatch.Reader.Do(t.Context(), func(tx *sqlitex.Tx) error {
		return tx.QueryRow(`SELECT (SELECT count(*) FROM users WHERE role = 'admin'), (SELECT count(*) FROM hosts),
			(SELECT setup_completed_at IS NOT NULL FROM hub_settings)`).Scan(&admins, &hosts, &setUp)
	}); err != nil {
		t.Fatal(err)
	}
	if admins != 1 || hosts != 1 || !setUp {
		t.Errorf("admins %d, hosts %d, set up %v", admins, hosts, setUp)
	}
}
