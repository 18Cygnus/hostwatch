package readmodel

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

func plan(t *testing.T, r *sqlitex.Reader, query string) (lines []string) {
	t.Helper()
	if err := r.Do(context.Background(), func(tx *sqlitex.Tx) error {
		args := make([]any, strings.Count(query, "?"))
		if strings.Contains(query, "?1") {
			args = nil
			for strings.Contains(query, fmt.Sprintf("?%d", len(args)+1)) {
				args = append(args, "[]")
			}
		} else {
			for i := range args {
				args[i] = "x"
			}
		}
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
			lines = append(lines, detail)
		}
		return rows.Err()
	}); err != nil {
		t.Fatal(query, err)
	}
	return lines
}

func TestNFR_06_H3_06_NoReadQueryScansATimeSeries(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := sqlitex.Open(ctx, sqlitex.Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := testkit.Fill(ctx, db, testkit.Epoch, 30, testkit.Spans{Samples: 3600e9, Disks: 3600e9, Minutes: 7200e9, Hours: 86400e9}); err != nil {
		t.Fatal(err)
	}
	all := []string{"samples", "cpu_pct", "mem_used_pct", "mem_avail_pct", "load1", "net_rx_bps", "net_tx_bps", "disk_used_pct", "disk_used_bytes"}
	configured := []string{"h", "hosts", "s", "t", "json_each"}
	check := func(stage string) {
		for name, q := range map[string]struct {
			reader *sqlitex.Reader
			query  string
		}{
			"series 1h":  {db.Metrics.Reader, Samples.query(all)},
			"series 24h": {db.Metrics.Reader, MinuteRollups.query(all)},
			"series 7d":  {db.Metrics.Reader, HourRollups.query(all)},
			"host":       {db.Hostwatch.Reader, hostSeen},
			"scope":      {db.Hostwatch.Reader, scoped},
			"fleet":      {db.Hostwatch.Reader, fleet},
			"firing":     {db.Hostwatch.Reader, firing},
		} {
			lines := plan(t, q.reader, q.query)
			for _, line := range lines {
				what, rest, _ := strings.Cut(line, " ")
				table, _, _ := strings.Cut(rest, " ")
				if what == "SCAN" && !slices.Contains(configured, table) {
					t.Errorf("%s %s: %q scans in full", stage, name, lines)
				}
				if (strings.Contains(table, "host_samples") || table == "m" || strings.Contains(table, "host_rollups")) && !strings.Contains(line, "PRIMARY KEY") {
					t.Errorf("%s %s: %q does not use the primary key", stage, name, line)
				}
			}
			t.Log(stage, name, lines)
		}
	}
	check("without statistics")
	if err := storemetrics.Optimize(ctx, db.Metrics.Writer); err != nil {
		t.Fatal(err)
	}
	if err := storemetrics.Optimize(ctx, db.Hostwatch.Writer); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if db, err = sqlitex.Open(ctx, sqlitex.Options{Dir: dir}); err != nil {
		t.Fatal(err)
	}
	check("after optimize")
}
