package readmodel

import (
	"context"
	"database/sql"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

func explain(t *testing.T, r *sqlitex.Reader, query string, args ...any) (lines []string) {
	t.Helper()
	if err := r.Do(context.Background(), func(tx *sqlitex.Tx) error {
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

func plan(t *testing.T, r *sqlitex.Reader, query string) []string {
	t.Helper()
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
	return explain(t, r, query, args...)
}

func queries(t *testing.T) (found []string) {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				text, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatal(err)
				}
				if (strings.HasPrefix(text, "SELECT") || strings.HasPrefix(text, "WITH")) && strings.Contains(text, "FROM ") {
					found = append(found, text)
				}
			}
			return true
		})
	}
	return found
}

func TestNFR_06_H3_06_NoReadQueryScansATimeSeries(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := sqlitex.Open(ctx, sqlitex.Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if err := testkit.Fill(ctx, db, testkit.Epoch, 30, testkit.Spans{Samples: time.Hour, Disks: time.Hour, Minutes: 2 * time.Hour, Hours: 24 * time.Hour}); err != nil {
		t.Fatal(err)
	}
	written := queries(t)
	if len(written) < 4 {
		t.Fatal("the queries were not found", written)
	}
	all := []string{"samples", "cpu_pct", "mem_used_pct", "mem_avail_pct", "load1", "net_rx_bps", "net_tx_bps", "disk_used_pct", "disk_used_bytes"}
	configured := []string{"b", "c", "h", "hosts", "hub_settings", "ht", "g", "t", "json_each", "m", "r", "disk_alerts_off"}
	check := func(stage string) {
		reads := map[*sqlitex.Reader][]string{
			db.Metrics.Reader:   {Samples.query(all), MinuteRollups.query(all), HourRollups.query(all)},
			db.Hostwatch.Reader: written,
		}
		for reader, list := range reads {
			for _, query := range list {
				lines := plan(t, reader, query)
				for _, line := range lines {
					what, rest, _ := strings.Cut(line, " ")
					table, _, _ := strings.Cut(rest, " ")
					if what == "SCAN" && !slices.Contains(configured, table) && !strings.HasSuffix(line, "INDEX idx_incidents_latch") {
						t.Errorf("%s: %s scans in full: %q", stage, query, lines)
					}
				}
				t.Log(stage, lines)
			}
		}
	}
	check("without statistics")
	for _, w := range []*sqlitex.Writer{db.Metrics.Writer, db.Hostwatch.Writer} {
		if err := storemetrics.Optimize(ctx, w); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	if db, err = sqlitex.Open(ctx, sqlitex.Options{Dir: dir}); err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	check("after optimize")
}

func TestNFR_02_ARY100_JudgingDoesNotReadTheHistoryOfTheHub(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := sqlitex.Open(ctx, sqlitex.Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Hostwatch.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		_, err := tx.Exec(`WITH RECURSIVE s(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM s WHERE n < 2000)
			INSERT INTO audit_events (id, ts, actor_label, action, target_type, target_id)
			SELECT printf('aud_%026d', n), n, 'x', 'user.login', 'user', 'usr_x' FROM s`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	s3 := "SELECT " + s3Clock + " FROM hub_settings h JOIN backup_settings b ON b.id = h.id"
	latched := slices.DeleteFunc(queries(t), func(q string) bool { return !strings.Contains(q, "manual_latch = 1") })
	if len(latched) != 1 {
		t.Fatal("the latched incidents query was not found", latched)
	}
	check := func(stage string) {
		for want, query := range map[string]string{
			"audit_events USING INDEX idx_audit_target":           s3,
			"idx_backup_runs_status (status=? AND finished_at<?)": "SELECT " + s3Copied,
			"backup_runs USING INTEGER PRIMARY KEY (rowid>?)":     "SELECT " + s3Due,
			"incidents USING INDEX idx_incidents_latch":           latched[0],
		} {
			var args []any
			if strings.Contains(query, "@now") {
				args = []any{sql.Named("now", 1)}
			}
			lines := explain(t, db.Hostwatch.Reader, query, args...)
			if !slices.ContainsFunc(lines, func(l string) bool { return strings.Contains(l, want) }) {
				t.Errorf("%s: want %q, got %q", stage, want, lines)
			}
		}
	}
	check("without statistics")
	if err := storemetrics.Optimize(ctx, db.Hostwatch.Writer); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if db, err = sqlitex.Open(ctx, sqlitex.Options{Dir: dir}); err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	check("after optimize")
}
