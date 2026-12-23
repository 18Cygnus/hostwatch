package readmodel

import (
	"context"
	"strings"
	"testing"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func TestFR_AUTH_09_3_AuditFiltersWalkAnIndexInsteadOfSortingTheTable(t *testing.T) {
	db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	page := Page{Limit: 50}
	for name, c := range map[string]struct {
		filter AuditFilter
		index  string
	}{
		"none":            {AuditFilter{Page: page}, "idx_audit_ts"},
		"action":          {AuditFilter{Page: page, Action: "user.login"}, "idx_audit_ts"},
		"action prefix":   {AuditFilter{Page: page, Action: "user.*"}, "idx_audit_ts"},
		"outcome":         {AuditFilter{Page: page, Outcome: "ok"}, "idx_audit_ts"},
		"target type":     {AuditFilter{Page: page, TargetType: "session"}, "idx_audit_ts"},
		"target":          {AuditFilter{Page: page, TargetType: "host", TargetID: "hst_x"}, "idx_audit_target"},
		"actor":           {AuditFilter{Page: page, ActorUserID: "usr_x"}, "idx_audit_actor"},
		"actor and rest":  {AuditFilter{Page: page, ActorUserID: "usr_x", Action: "user.login", Outcome: "ok"}, "idx_audit_actor"},
		"target id alone": {AuditFilter{Page: page, TargetID: "hst_x"}, "idx_audit_ts"},
	} {
		query, args := auditStatement(c.filter)
		var plan []string
		if err := db.Hostwatch.Reader.Do(context.Background(), func(tx *sqlitex.Tx) error {
			rows, err := tx.Query("EXPLAIN QUERY PLAN "+query, args...)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var id, parent, unused int
				var detail string
				if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
					return err
				}
				plan = append(plan, detail)
			}
			return rows.Err()
		}); err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(plan, "; "); !strings.Contains(got, "USING INDEX "+c.index) || strings.Contains(got, "TEMP B-TREE FOR ORDER BY") {
			t.Errorf("%s: %s", name, got)
		}
	}
}
