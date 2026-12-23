package sqlitex

import (
	"context"
	"errors"
	"syscall"
	"testing"
)

func TestFR_HUB_12_H6_01_AFullDatabaseDiskIsNoSpaceLeft(t *testing.T) {
	db, err := Open(t.Context(), Options{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	err = db.Metrics.Writer.Do(context.Background(), func(tx *Tx) error {
		if _, err := tx.Exec("PRAGMA max_page_count = 1"); err != nil {
			return err
		}
		_, err := tx.Exec("CREATE TABLE full (x BLOB); INSERT INTO full VALUES (zeroblob(1000000))")
		return err
	})
	if !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("a full disk is not told apart: %v", err)
	}
}
