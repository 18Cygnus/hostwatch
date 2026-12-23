package metrics

import (
	"context"
	"math"
	"slices"
	"strings"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type Table struct {
	name, owner, before, key string
	neededBy                 string
	bucket                   int64
}

var (
	Samples       = Table{name: "host_samples", owner: "host_id = ?1 AND ", before: "ts < ?2", key: "ts", neededBy: minuteMark, bucket: 60}
	DiskPoints    = Table{name: "host_disks_1m", owner: "host_id = ?1 AND ", before: "ts < ?2", key: "mount, ts"}
	MinuteRollups = Table{name: "host_rollups_1m", owner: "host_id = ?1 AND ", before: "ts < ?2", key: "ts", neededBy: hourMark, bucket: 3600}
	HourRollups   = Table{name: "host_rollups_1h", owner: "host_id = ?1 AND ", before: "ts < ?2", key: "ts"}
	CheckResults  = Table{name: "check_results", owner: "check_id = ?1 AND probe = 'hub' AND ", before: "ts < ?2", key: "probe, ts", neededBy: checkMark, bucket: 3600}
	CheckRollups  = Table{name: "check_rollups_1h", owner: "check_id = ?1 AND probe = 'hub' AND ", before: "ts < ?2", key: "probe, ts"}
	Events        = Table{name: "hub_events", before: "ts < ?2", key: "id"}
	Outbox        = Table{name: "notification_outbox", before: "state IN ('sent', 'failed', 'dropped') AND created_at < ?2", key: "id"}

	hostEvents = Table{name: "hub_events", owner: "host_id = ?1 AND ", before: "ts < ?2", key: "id"}
)

func (t Table) Prune(ctx context.Context, w *sqlitex.Writer, owner string, before int64) error {
	query := "DELETE FROM " + t.name + " WHERE " + t.owner + "(" + t.key + ") IN (SELECT " + t.key + " FROM " + t.name +
		" WHERE " + t.owner + t.before + " LIMIT ?3)"
	return repeat(ctx, w, func(tx *sqlitex.Tx) (bool, error) {
		cutoff := before
		if t.neededBy != "" {
			unread, _, err := watermark(ctx, tx, t.neededBy)
			if err != nil {
				return false, err
			}
			cutoff = min(before-before%t.bucket, unread)
		}
		result, err := tx.ExecContext(ctx, query, owner, cutoff, chunkRows)
		if err != nil {
			return false, err
		}
		n, err := result.RowsAffected()
		return n < chunkRows, err
	})
}

func Owners(ctx context.Context, r *sqlitex.Reader) (hosts, checks []string, err error) {
	err = r.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		if hosts, err = distinct(ctx, tx, "host_id", "host_samples", "host_disks_1m", "host_presence", "host_rollups_1m", "host_rollups_1h", "hub_events"); err != nil {
			return err
		}
		checks, err = distinct(ctx, tx, "check_id", "check_results", "check_rollups_1h", "check_state")
		return err
	})
	return hosts, checks, err
}

func distinct(ctx context.Context, tx *sqlitex.Tx, column string, tables ...string) (ids []string, err error) {
	for _, table := range tables {
		rows, err := tx.QueryContext(ctx, strings.NewReplacer("$c", column, "$t", table).Replace(
			`WITH RECURSIVE ids(id) AS (SELECT min($c) FROM $t WHERE $c > ''
				UNION ALL SELECT (SELECT min($c) FROM $t WHERE $c > ids.id) FROM ids WHERE ids.id IS NOT NULL)
			SELECT id FROM ids WHERE id IS NOT NULL`))
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return nil, err
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids), nil
}

func Forget(ctx context.Context, w *sqlitex.Writer, hosts, checks []string) error {
	for _, host := range hosts {
		for _, t := range []Table{Samples, DiskPoints, MinuteRollups, HourRollups, hostEvents} {
			t.neededBy = ""
			if err := t.Prune(ctx, w, host, math.MaxInt64); err != nil {
				return err
			}
		}
		if err := w.Do(ctx, func(tx *sqlitex.Tx) error { return DeleteHost(ctx, tx, host) }); err != nil {
			return err
		}
	}
	for _, check := range checks {
		for _, t := range []Table{CheckResults, CheckRollups} {
			t.neededBy = ""
			if err := t.Prune(ctx, w, check, math.MaxInt64); err != nil {
				return err
			}
		}
		if err := w.Do(ctx, func(tx *sqlitex.Tx) error {
			_, err := tx.ExecContext(ctx, "DELETE FROM check_state WHERE check_id = ?", check)
			return err
		}); err != nil {
			return err
		}
	}
	return nil
}

func JobRan(ctx context.Context, w *sqlitex.Writer, job string, at int64) error {
	return w.Do(ctx, func(tx *sqlitex.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO metrics_meta (key, value, updated_at) VALUES ('job.' || ?1 || '.last_run_at', ?2, ?2)
			ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, job, at)
		return err
	})
}

func Vacuum(ctx context.Context, w *sqlitex.Writer) error {
	for range 5 {
		if err := w.Do(ctx, func(tx *sqlitex.Tx) error {
			rows, err := tx.QueryContext(ctx, "PRAGMA incremental_vacuum(200)")
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
			}
			return rows.Err()
		}); err != nil {
			return err
		}
	}
	return nil
}

func Optimize(ctx context.Context, w *sqlitex.Writer) error {
	var analyses []string
	if err := w.Do(ctx, func(tx *sqlitex.Tx) error {
		rows, err := tx.QueryContext(ctx, "PRAGMA optimize(-1)")
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var analysis string
			if err := rows.Scan(&analysis); err != nil {
				return err
			}
			analyses = append(analyses, analysis)
		}
		return rows.Err()
	}); err != nil {
		return err
	}
	for _, analysis := range analyses {
		if err := w.Do(ctx, func(tx *sqlitex.Tx) error {
			if _, err := tx.ExecContext(ctx, "PRAGMA analysis_limit = 400"); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, analysis)
			return err
		}); err != nil {
			return err
		}
	}
	return nil
}
