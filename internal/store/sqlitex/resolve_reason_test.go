package sqlitex

import (
	"fmt"
	"slices"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

func TestFR_ALERT_16_TheSchemaTakesExactlyTheResolveReasonsOfTheContract(t *testing.T) {
	doc, err := openapi3.NewLoader().LoadFromFile("../../../spec/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var reasons []string
	for _, v := range doc.Components.Schemas["Incident"].Value.Properties["resolve_reason"].Value.OneOf[0].Value.Enum {
		reasons = append(reasons, v.(string))
	}
	if len(reasons) != 9 || !slices.Contains(reasons, "out_of_scope") {
		t.Fatal(reasons)
	}
	db := openDB(t, Options{})
	insert := func(n int, reason string) error {
		return db.Hostwatch.Writer.Do(t.Context(), execFn(`INSERT INTO incidents
			(id, rule_name, rule_kind, urgency, severity, dedup_key, subject_type, title, status, opened_at, resolved_at, resolve_reason)
			VALUES (?, 'r', 'k', 'wake', 'crit', 'key', 'hub', 't', 'resolved', 1, 1, ?)`, fmt.Sprintf("inc_%026d", n), reason))
	}
	for n, reason := range reasons {
		if err := insert(n, reason); err != nil {
			t.Error(reason, err)
		}
	}
	if err := insert(len(reasons), "something_else"); err == nil {
		t.Error("an unknown reason was stored")
	}
}
