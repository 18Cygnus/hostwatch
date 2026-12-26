package readmodel

import (
	"context"
	"encoding/json/jsontext"
	"strconv"
	"time"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type SilenceFilter struct {
	Page
	ID, RuleID, HostID string
	ActiveOnly         bool
}

func Silences(ctx context.Context, tx *sqlitex.Tx, now time.Time, f SilenceFilter) ([]jsontext.Value, *Position, error) {
	at := strconv.FormatInt(now.Unix(), 10)
	active := "(q.ended_at IS NULL AND q.starts_at <= " + at + " AND q.ends_at > " + at + ")"
	var w where
	w.equal("q.id", f.ID)
	w.equal("q.rule_id", f.RuleID)
	w.equal("q.host_id", f.HostID)
	if f.ActiveOnly {
		w.add(active)
	}
	query, args := statement(f.Page, w, "q.created_at", "q.id", `json_object('id', q.id,
		'rule', json(iif(r.id IS NULL, 'null', json_object('id', r.id, 'name', r.name))),
		'host', json(iif(h.id IS NULL, 'null', json_object('id', h.id, 'name', h.name))),
		'incident_id', q.incident_id,
		'starts_at', strftime(`+rfc3339+`, q.starts_at, 'unixepoch'), 'ends_at', strftime(`+rfc3339+`, q.ends_at, 'unixepoch'),
		'reason', q.reason,
		'created_by', json(iif(u.id IS NULL, 'null', json_object('id', u.id, 'display_name', u.display_name))),
		'created_at', strftime(`+rfc3339+`, q.created_at, 'unixepoch'),
		'ended_at', strftime(`+rfc3339+`, q.ended_at, 'unixepoch'),
		'active', json(iif(`+active+`, 'true', 'false')))`,
		"silences q LEFT JOIN alert_rules r ON r.id = q.rule_id LEFT JOIN hosts h ON h.id = q.host_id LEFT JOIN users u ON u.id = q.created_by")
	return newestFirst(ctx, tx, f.Limit, query, args)
}
