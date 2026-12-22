package audit

import (
	"context"
	"testing"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

func TestFR_AUTH_09_WriteStoresEmptyColumnsAsNullAndOutcomeOK(t *testing.T) {
	db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	err = db.Hostwatch.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
		if err := Write(tx, testkit.Epoch, Entry{ActorLabel: "cli", Action: "hub.test"}); err != nil {
			return err
		}
		return Write(tx, testkit.Epoch, Entry{ActorLabel: "system", Action: "authz.denied", Outcome: "denied",
			TargetType: "route", TargetID: "createGroup", IP: "203.0.113.9", Meta: map[string]any{"code": "forbidden"}})
	})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	err = db.Hostwatch.Reader.Do(context.Background(), func(tx *sqlitex.Tx) error {
		rows, err := tx.QueryContext(t.Context(), `SELECT substr(id, 1, 4) || '|' || ts || '|' || quote(actor_user_id) || '|' || actor_label || '|' || action ||
			'|' || quote(target_type) || '|' || quote(target_id) || '|' || outcome || '|' || quote(ip) || '|' || meta_json FROM audit_events ORDER BY action DESC`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				return err
			}
			got = append(got, s)
		}
		return rows.Err()
	})
	want := []string{
		"aud_|1798761600|NULL|cli|hub.test|NULL|NULL|ok|NULL|{}",
		`aud_|1798761600|NULL|system|authz.denied|'route'|'createGroup'|denied|'203.0.113.9'|{"code":"forbidden"}`,
	}
	if err != nil || len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("got %q %v", got, err)
	}
}
