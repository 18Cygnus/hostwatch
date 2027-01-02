package metrics

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"net/netip"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const (
	LineOutage  = "hub.outage"
	NamesOutage = "hub.names"
	witnessKey  = "hub.witnesses"
)

type Outage struct {
	Since   int64 `json:"since"`
	Cut     int64 `json:"cut"`
	From    int64 `json:"from"`
	Back    int64 `json:"back"`
	Seconds int64 `json:"seconds"`
	Told    int64 `json:"told"`
	Times   int   `json:"times"`
}

func meta(ctx context.Context, tx *sqlitex.Tx, key string, into any) error {
	var stored []byte
	err := tx.QueryRowContext(ctx, "SELECT value FROM metrics_meta WHERE key = ?", key).Scan(&stored)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil:
		return err
	}
	json.Unmarshal(stored, into)
	return nil
}

func saveMeta(ctx context.Context, tx *sqlitex.Tx, key string, value any, now int64) error {
	data, err := json.Marshal(value)
	return errors.Join(err, setMeta(ctx, tx, key, string(data), now))
}

func ReadOutage(ctx context.Context, tx *sqlitex.Tx, key string) (o Outage, err error) {
	return o, meta(ctx, tx, key, &o)
}

func SaveOutage(ctx context.Context, tx *sqlitex.Tx, key string, o Outage, now int64) error {
	return saveMeta(ctx, tx, key, o, now)
}

type Witnesses struct {
	Addresses map[string][]netip.Addr `json:"addresses"`
	Dead      map[string]int64        `json:"dead"`
}

func ReadWitnesses(ctx context.Context, tx *sqlitex.Tx) (w Witnesses, err error) {
	err = meta(ctx, tx, witnessKey, &w)
	if w.Addresses == nil {
		w.Addresses = map[string][]netip.Addr{}
	}
	if w.Dead == nil {
		w.Dead = map[string]int64{}
	}
	return w, err
}

func SaveWitnesses(ctx context.Context, tx *sqlitex.Tx, w Witnesses, now int64) error {
	return saveMeta(ctx, tx, witnessKey, w, now)
}

func HeartbeatAnswered(ctx context.Context, tx *sqlitex.Tx) (at, failed int64, failure string, err error) {
	return at, failed, failure, tx.QueryRowContext(ctx, `SELECT coalesce((SELECT CAST(value AS INTEGER) FROM metrics_meta WHERE key = 'heartbeat.last_ok'), 0),
		coalesce((SELECT updated_at FROM metrics_meta WHERE key = 'heartbeat.last_error'), 0),
		coalesce((SELECT value FROM metrics_meta WHERE key = 'heartbeat.last_error'), '')`).Scan(&at, &failed, &failure)
}

func ReportedFrom(ctx context.Context, tx *sqlitex.Tx) (map[string]int64, error) {
	rows, err := tx.QueryContext(ctx, "SELECT last_remote_ip, max(last_seen_at) FROM host_presence WHERE last_remote_ip IS NOT NULL GROUP BY 1")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var address string
		var at int64
		if err := rows.Scan(&address, &at); err != nil {
			return nil, err
		}
		out[address] = at
	}
	return out, rows.Err()
}

func HubEvent(ctx context.Context, tx *sqlitex.Tx, kind, level, text string, at int64) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO hub_events (ts, kind, level, text) VALUES (?, ?, ?, ?)", at, kind, level, text)
	return err
}

func DropNamesLine(ctx context.Context, tx *sqlitex.Tx) error {
	_, err := tx.ExecContext(ctx, "DELETE FROM hub_events WHERE id = (SELECT max(id) FROM hub_events WHERE kind IN ('hub_offline', 'hub_online') AND instr(text, 'look up names') > 0)")
	return err
}
