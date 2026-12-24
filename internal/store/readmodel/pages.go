package readmodel

import (
	"context"
	"encoding/json/jsontext"
	"strings"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type Position struct {
	TS int64
	ID string
}

type Page struct {
	Limit    int
	After    *Position
	From, To int64
}

type EventFilter struct {
	Page
	HostID, GroupID string
}

type AuditFilter struct {
	Page
	ActorUserID, Action, TargetType, TargetID, Outcome string
}

type where struct {
	clauses []string
	args    []any
}

func (w *where) add(clause string, args ...any) {
	w.clauses, w.args = append(w.clauses, clause), append(w.args, args...)
}

func (w *where) and() string { return strings.Join(w.clauses, " AND ") }

func (w *where) equal(column, value string) {
	if value != "" {
		w.add(column+" = ?", value)
	}
}

func (w *where) likely(column, value string) {
	if value != "" {
		w.add("likely("+column+" = ?)", value)
	}
}

func Events(ctx context.Context, tx *sqlitex.Tx, f EventFilter) ([]jsontext.Value, *Position, error) {
	var w where
	w.equal("e.host_id", f.HostID)
	w.equal("h.group_id", f.GroupID)
	query, args := statement(f.Page, w, "e.ts", "e.id", `json_object('id', e.id, 'ts', strftime(`+rfc3339+`, e.ts, 'unixepoch'),
		'kind', e.kind, 'level', e.level, 'host', json(iif(h.id IS NULL, 'null', json_object('id', h.id, 'name', h.name))),
		'check_id', e.check_id, 'incident_id', e.incident_id, 'text', e.text)`,
		"metrics.hub_events e LEFT JOIN hosts h ON h.id = e.host_id")
	return newestFirst(ctx, tx, f.Limit, query, args)
}

func AuditEvents(ctx context.Context, tx *sqlitex.Tx, f AuditFilter) ([]jsontext.Value, *Position, error) {
	query, args := auditStatement(f)
	return newestFirst(ctx, tx, f.Limit, query, args)
}

func auditStatement(f AuditFilter) (string, []any) {
	var w where
	w.equal("actor_user_id", f.ActorUserID)
	w.likely("target_type", f.TargetType)
	w.likely("target_id", f.TargetID)
	w.likely("outcome", f.Outcome)
	if prefix, ok := strings.CutSuffix(f.Action, ".*"); ok {
		w.add("likely(instr(action, ?) = 1)", prefix+".")
	} else {
		w.likely("action", f.Action)
	}
	return statement(f.Page, w, "ts", "id", `json_object('id', id, 'ts', strftime(`+rfc3339+`, ts, 'unixepoch'),
		'actor_user_id', actor_user_id, 'actor_label', actor_label, 'action', action, 'target_type', target_type,
		'target_id', target_id, 'outcome', outcome, 'ip', ip, 'meta', json(meta_json))`, "audit_events")
}

func statement(p Page, w where, ts, id, object, from string) (string, []any) {
	if p.From != 0 {
		w.add(ts+" >= ?", p.From)
	}
	if p.To != 0 {
		w.add(ts+" < ?", p.To)
	}
	if p.After != nil {
		w.add("("+ts+", "+id+") < (?, ?)", p.After.TS, p.After.ID)
	}
	query := "SELECT " + ts + ", " + id + ", " + object + " FROM " + from
	if len(w.clauses) > 0 {
		query += " WHERE " + w.and()
	}
	return query + " ORDER BY " + ts + " DESC, " + id + " DESC LIMIT ?", append(w.args, p.Limit+1)
}

func newestFirst(ctx context.Context, tx *sqlitex.Tx, limit int, query string, args []any) (out []jsontext.Value, next *Position, err error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var last Position
	for rows.Next() {
		if len(out) == limit {
			return out, &last, nil
		}
		var item jsontext.Value
		if err := rows.Scan(&last.TS, &last.ID, (*[]byte)(&item)); err != nil {
			return nil, nil, err
		}
		out = append(out, item)
	}
	return out, nil, rows.Err()
}
