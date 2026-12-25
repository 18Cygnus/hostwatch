package sqlitex

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func copyOf(t *testing.T, name string, change func(*testing.T, *DB)) string {
	t.Helper()
	db := openDB(t, Options{Dir: t.TempDir()})
	change(t, db)
	out := filepath.Join(t.TempDir(), name+".db")
	file := db.Hostwatch
	if name == "metrics" {
		file = db.Metrics
	}
	if err := file.Reader.VacuumInto(t.Context(), out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestFR_BACKUP_09_1_InspectTellsAWholeConfigurationDatabaseFromAnythingElse(t *testing.T) {
	unchanged := func(*testing.T, *DB) {}
	if version, err := Inspect(t.Context(), copyOf(t, "hostwatch", unchanged)); err != nil || version != 1 {
		t.Fatal(version, err)
	}
	asIfWritten := copyOf(t, "hostwatch", unchanged)
	header, err := os.ReadFile(asIfWritten)
	if err != nil {
		t.Fatal(err)
	}
	header[18], header[19] = 2, 2
	if err := os.WriteFile(asIfWritten, header, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Inspect(t.Context(), asIfWritten); err != nil {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(asIfWritten + "?*"); len(left) != 0 {
		t.Error("Inspect left files beside a database marked as one in use", left)
	}
	damaged := copyOf(t, "hostwatch", func(t *testing.T, db *DB) {
		if err := db.Hostwatch.Writer.Do(context.Background(), func(tx *Tx) error {
			_, err := tx.Exec("INSERT INTO tags (id, name) VALUES ('tag_00000000000000000000000000', 'findme-findme')")
			return err
		}); err != nil {
			t.Fatal(err)
		}
	})
	data, err := os.ReadFile(damaged)
	if err != nil {
		t.Fatal(err)
	}
	for i := range data {
		if i+6 < len(data) && string(data[i:i+6]) == "findme" {
			data[i] = 'F'
			break
		}
	}
	if err := os.WriteFile(damaged, data, 0o600); err != nil {
		t.Fatal(err)
	}
	garbage := filepath.Join(t.TempDir(), "garbage.db")
	if err := os.WriteFile(garbage, []byte("this is no database, it only has a name like one and is long enough to be read"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{"an index that disagrees": damaged, "not a database": garbage, "the other database": copyOf(t, "metrics", unchanged)} {
		if _, err := Inspect(t.Context(), path); !errors.Is(err, ErrIntegrity) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, path := range []string{damaged, garbage} {
		if left, _ := filepath.Glob(path + "?*"); len(left) != 0 {
			t.Error("Inspect left", left)
		}
	}
	if _, err := Inspect(t.Context(), filepath.Join(t.TempDir(), "absent.db")); err == nil {
		t.Error("a file that is not there passed")
	}
}
