package metrics

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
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
	Seen    int64 `json:"seen"`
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

func WitnessAddresses(ctx context.Context, tx *sqlitex.Tx) (map[string][]netip.Addr, error) {
	known := map[string][]netip.Addr{}
	return known, meta(ctx, tx, witnessKey, &known)
}

func SaveWitnessAddresses(ctx context.Context, tx *sqlitex.Tx, known map[string][]netip.Addr, now int64) error {
	return saveMeta(ctx, tx, witnessKey, known, now)
}

func HeartbeatAnswered(ctx context.Context, tx *sqlitex.Tx) (ever bool, err error) {
	return ever, tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM metrics_meta WHERE key = 'heartbeat.last_ok')").Scan(&ever)
}

func HubEvent(ctx context.Context, tx *sqlitex.Tx, kind, level, text string, at int64) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO hub_events (ts, kind, level, text) VALUES (?, ?, ?, ?)", at, kind, level, text)
	return err
}

func Lasted(seconds int64) string {
	switch minutes := seconds / 60; {
	case minutes < 1:
		return "less than 1 min"
	case minutes < 60:
		return fmt.Sprintf("%d min", minutes)
	case minutes < 24*60:
		return fmt.Sprintf("%d h %d min", minutes/60, minutes%60)
	default:
		return fmt.Sprintf("%d d %d h", minutes/60/24, minutes/60%24)
	}
}
