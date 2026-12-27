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
	outageKey   = "hub.outage"
	reportedKey = "hub.outage_reported"
	witnessKey  = "hub.witnesses"
)

type Outage struct {
	Since   int64 `json:"since"`
	Cut     int64 `json:"cut"`
	Back    int64 `json:"back"`
	Seconds int64 `json:"seconds"`
	Times   int   `json:"times"`
	Names   bool  `json:"names"`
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
	if err != nil {
		return err
	}
	return setMeta(ctx, tx, key, string(data), now)
}

func ReadOutage(ctx context.Context, tx *sqlitex.Tx) (o Outage, err error) {
	return o, meta(ctx, tx, outageKey, &o)
}

func SaveOutage(ctx context.Context, tx *sqlitex.Tx, o Outage, now int64) error {
	return saveMeta(ctx, tx, outageKey, o, now)
}

func OutageReportedAt(ctx context.Context, tx *sqlitex.Tx) (at int64, err error) {
	return at, meta(ctx, tx, reportedKey, &at)
}

func CloseOutage(ctx context.Context, tx *sqlitex.Tx, reported bool, now int64) error {
	if err := dropMeta(ctx, tx, outageKey); err != nil || !reported {
		return err
	}
	return saveMeta(ctx, tx, reportedKey, now, now)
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
