package audit

import (
	"encoding/json"
	"time"

	"github.com/18cygnus/hostwatch/internal/ids"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type Entry struct {
	ActorUserID, ActorLabel, Action, TargetType, TargetID, Outcome, IP string
	Meta                                                               map[string]any
}

func Write(tx *sqlitex.Tx, now time.Time, e Entry) error {
	meta := []byte("{}")
	if len(e.Meta) > 0 {
		var err error
		if meta, err = json.Marshal(e.Meta); err != nil {
			return err
		}
	}
	_, err := tx.Exec(`INSERT INTO audit_events (id, ts, actor_user_id, actor_label, action, target_type, target_id, outcome, ip, meta_json)
		VALUES (?, ?, NULLIF(?, ''), ?, ?, NULLIF(?, ''), NULLIF(?, ''), coalesce(NULLIF(?, ''), 'ok'), NULLIF(?, ''), ?)`,
		ids.New(ids.Audit, now), now.Unix(), e.ActorUserID, e.ActorLabel, e.Action, e.TargetType, e.TargetID, e.Outcome, e.IP, string(meta))
	return err
}
