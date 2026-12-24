package readmodel

import (
	"context"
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
	configured := []string{"b", "c", "h", "hosts", "hub_settings", "ht", "g", "t", "json_each", "m", "r"}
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
					if what == "SCAN" && !slices.Contains(configured, table) {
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
