package readmodel_test

import (
	"testing"

	"github.com/18cygnus/hostwatch/internal/store/readmodel"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func TestFR_ALERT_07_OnlyAHostOfflineIncidentHoldsAlertsBack(t *testing.T) {
	db := oneHost(t)
	for id, kind := range map[string]string{"inc_00000000000000000000000001": "host_offline", "inc_00000000000000000000000002": "metric_threshold"} {
		exec(t, db.Hostwatch.Writer, `INSERT INTO incidents (id, rule_name, rule_kind, urgency, severity, dedup_key, subject_type, title)
			VALUES (?1, 'rule', ?2, 'wake', 'crit', ?1, 'hub', 'title')`, id, kind)
		exec(t, db.Hostwatch.Writer, `INSERT INTO incident_events (id, incident_id, type, text, meta_json)
			VALUES ('iev_' || substr(?1, 5), ?1, 'held_back', 'held', json_object('rule_id', 'rul_1', 'host_id', ?2))`, id, hostID)
	}
	var view readmodel.EngineView
	if err := db.Hostwatch.Reader.Do(t.Context(), func(tx *sqlitex.Tx) (err error) {
		view, err = readmodel.ReadEngine(t.Context(), tx, now, nil)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(view.Held) != 1 || !view.Held[readmodel.Held{IncidentID: "inc_00000000000000000000000001", RuleID: "rul_1", HostID: hostID}] {
		t.Fatal(view.Held)
	}
}
