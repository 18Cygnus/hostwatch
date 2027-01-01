package migrations_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/18cygnus/hostwatch/internal/store/migrations"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func TestFR_BACKUP_07_ReleasedMigrationsAreFrozen(t *testing.T) {
	for file, want := range map[string]string{
		"hostwatch/0001_init.sql":         "5d6634d6e3d0a4842b51005c3529a69dc35e1aa318f916f044ee5bdd0ec066a3",
		"metrics/0001_init.sql":           "dc9d28ea2e1d1921b7590f7ed56660377a1ea6e40d399756903e0fee98540cb0",
		"metrics/0002_cert_not_after.sql": "cba25a5139dfd9e2e084cb25f7b1a03708f335c4d20c3f9b418c21251d97cb8a",
		"metrics/0003_disk_free.sql":      "ca0786da9f7eddf06466af507d460a38c3f65ee22ae7f601ada5349d65b20e0c",
		"metrics/0004_hub_internet.sql":   "38ac7c2eadf1be08135a807f6e58daeb5a88d0bef317d0ec955269cff70978fc",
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
	db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: dir, PreUpgrade: func(context.Context, sqlitex.File) error { return nil }})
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
