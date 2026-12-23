package metrics_test

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/proto"
	"github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

var base = testkit.Epoch.Unix()

func open(t testing.TB) *sqlitex.DB {
	t.Helper()
	db, err := sqlitex.Open(context.Background(), sqlitex.Options{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func write(t testing.TB, db *sqlitex.DB, fn func(*sqlitex.Tx) error) {
	t.Helper()
	if err := db.Metrics.Writer.Do(context.Background(), fn); err != nil {
		t.Fatal(err)
	}
}

func exec(t testing.TB, db *sqlitex.DB, statement string, args ...any) {
	t.Helper()
	write(t, db, func(tx *sqlitex.Tx) error {
		_, err := tx.Exec(statement, args...)
		return err
	})
}

func table(t testing.TB, db *sqlitex.DB, query string, args ...any) (rows []string) {
	t.Helper()
	err := db.Metrics.Reader.Do(context.Background(), func(tx *sqlitex.Tx) error {
		found, err := tx.Query(query, args...)
		if err != nil {
			return err
		}
		defer found.Close()
		columns, err := found.Columns()
		if err != nil {
			return err
		}
		values, pointers := make([]any, len(columns)), make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		for found.Next() {
			if err := found.Scan(pointers...); err != nil {
				return err
			}
			rows = append(rows, fmt.Sprint(values...))
		}
		return found.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func mark(t testing.TB, db *sqlitex.DB, key string) int64 {
	t.Helper()
	var at int64
	err := db.Metrics.Reader.Do(context.Background(), func(tx *sqlitex.Tx) error {
		return tx.QueryRow("SELECT CAST(value AS INTEGER) FROM metrics_meta WHERE key = ?", key).Scan(&at)
	})
	if err != nil {
		t.Fatal(key, err)
	}
	return at
}

func randomSample(r *rand.Rand, ts int64, quiet bool) *proto.Sample {
	number := func(most float64) *float64 {
		v := r.Float64() * most
		return &v
	}
	integer := func(most int64) *int64 {
		v := r.Int64N(most)
		return &v
	}
	total := int64(1000)
	s := &proto.Sample{TS: time.Unix(ts, 0), Load1: number(8), MemTotalBytes: &total, MemAvailableBytes: integer(total), UptimeSeconds: integer(1 << 30),
		Disks: []proto.Disk{{Mount: "/", TotalBytes: total, UsedBytes: integer(total)}, {Mount: "/data", TotalBytes: total, UsedBytes: integer(total)}}}
	if !quiet {
		s.CPUPct, s.NetRxBps, s.NetTxBps = number(100), number(1e9), number(1e9)
	}
	return s
}

func insertSample(t testing.TB, tx *sqlitex.Tx, host string, ts int64, s *proto.Sample) {
	t.Helper()
	ctx := context.Background()
	if err := metrics.EnsurePresence(ctx, tx, host, base); err != nil {
		t.Fatal(err)
	}
	if _, err := metrics.InsertSample(ctx, tx, host, ts, s); err != nil {
		t.Fatal(err)
	}
}

var kinds = [16]string{"sum", "avg", "max", "avg", "max", "min", "avg", "max", "avg", "max", "avg", "max", "max", "max", "max", "min"}

type point struct {
	host   string
	ts     int64
	values [16]sql.NullFloat64
}

const rolled = `host_id, ts, n, cpu_avg, cpu_max, mem_used_avg, mem_used_max, mem_avail_pct_min, load1_avg, load1_max,
	net_rx_avg, net_rx_max, net_tx_avg, net_tx_max, disk_used_pct_max, disk_used_bytes_max, disk_total_bytes_max, uptime_min_seconds`

const rawAsRolled = `host_id, ts, 1, cpu_pct, cpu_pct, mem_used_pct, mem_used_pct, mem_avail_pct, load1, load1,
	net_rx_bps, net_rx_bps, net_tx_bps, net_tx_bps, disk_used_pct, disk_used_bytes, disk_total_bytes, uptime_seconds`

func points(t testing.TB, db *sqlitex.DB, columns, from string) (out []point) {
	t.Helper()
	err := db.Metrics.Reader.Do(context.Background(), func(tx *sqlitex.Tx) error {
		rows, err := tx.Query("SELECT " + columns + " FROM " + from + " ORDER BY host_id, ts")
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var p point
			into := []any{&p.host, &p.ts}
			for i := range p.values {
				into = append(into, &p.values[i])
			}
			if err := rows.Scan(into...); err != nil {
				return err
			}
			out = append(out, p)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func direct(in []point, size int64) (out []point) {
	var weights [16]float64
	finish := func() {
		for i, kind := range kinds {
			if kind == "avg" && weights[i] > 0 {
				out[len(out)-1].values[i].Float64 /= weights[i]
			}
		}
		weights = [16]float64{}
	}
	for _, p := range in {
		ts := p.ts - p.ts%size
		if n := len(out); n == 0 || out[n-1].host != p.host || out[n-1].ts != ts {
			if n > 0 {
				finish()
			}
			out = append(out, point{host: p.host, ts: ts})
		}
		for i, kind := range kinds {
			v, got := p.values[i], &out[len(out)-1].values[i]
			if !v.Valid {
				continue
			}
			switch {
			case kind == "sum":
				got.Float64 += v.Float64
			case kind == "avg":
				got.Float64 += v.Float64 * p.values[0].Float64
				weights[i] += p.values[0].Float64
			case !got.Valid || kind == "max" && v.Float64 > got.Float64 || kind == "min" && v.Float64 < got.Float64:
				got.Float64 = v.Float64
			}
			got.Valid = true
		}
	}
	if len(out) > 0 {
		finish()
	}
	return out
}

func same(t testing.TB, label string, got, want []point) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: %d buckets, want %d", label, len(got), len(want))
	}
	for i, w := range want {
		g := got[i]
		if g.host != w.host || g.ts != w.ts {
			t.Fatalf("%s: bucket %d is %s %d, want %s %d", label, i, g.host, g.ts-base, w.host, w.ts-base)
		}
		for c := range w.values {
			if g.values[c].Valid != w.values[c].Valid || math.Abs(g.values[c].Float64-w.values[c].Float64) > 1e-9*math.Abs(w.values[c].Float64)+1e-9 {
				t.Fatalf("%s: %s bucket %d column %d is %v, want %v", label, w.host, w.ts-base, c, g.values[c], w.values[c])
			}
		}
	}
}

func rollup(t testing.TB, db *sqlitex.DB, now int64) {
	t.Helper()
	ctx, w := context.Background(), db.Metrics.Writer
	if err := metrics.RollupMinutes(ctx, w, now, now-48*3600); err != nil {
		t.Fatal(err)
	}
	if err := metrics.RollupHours(ctx, w, now, now-14*86400); err != nil {
		t.Fatal(err)
	}
}

func matches(t testing.TB, db *sqlitex.DB, now int64) {
	t.Helper()
	closed := (now - 60) / 60 * 60
	raw := slices.DeleteFunc(points(t, db, rawAsRolled, "host_samples"), func(p point) bool { return p.ts >= closed })
	minutes := direct(raw, 60)
	same(t, "rollup_1m", points(t, db, rolled, "host_rollups_1m"), minutes)
	whole := slices.DeleteFunc(slices.Clone(minutes), func(p point) bool { return p.ts >= closed/3600*3600 })
	same(t, "rollup_1h", points(t, db, rolled, "host_rollups_1h"), direct(whole, 3600))
}

func TestFR_METRIC_03_H3_01_RollupsEqualADirectCountWithLateSamples(t *testing.T) {
	for seed := range uint64(4) {
		r, db := rand.New(rand.NewPCG(seed, 1)), open(t)
		hosts := []string{"hst_a", "hst_b", "hst_c"}
		var held []func(*sqlitex.Tx) (int64, error)
		now := base
		for step := range 12 {
			now += 600 + r.Int64N(1800)
			write(t, db, func(tx *sqlitex.Tx) error {
				for _, host := range hosts {
					for ts := now - 1800; ts < now; ts += 10 + r.Int64N(60) {
						s := randomSample(r, ts, ts/60%7 == 0)
						if r.IntN(10) == 0 {
							held = append(held, func(tx *sqlitex.Tx) (int64, error) {
								insertSample(t, tx, host, ts, s)
								return ts, nil
							})
							continue
						}
						insertSample(t, tx, host, ts, s)
						if err := metrics.Rewind(context.Background(), tx, ts, now-48*3600, now-14*86400, now); err != nil {
							return err
						}
					}
				}
				return nil
			})
			rollup(t, db, now)
			if step%3 == 2 {
				write(t, db, func(tx *sqlitex.Tx) error {
					for _, late := range held {
						ts, err := late(tx)
						if err == nil {
							err = metrics.Rewind(context.Background(), tx, ts, now-48*3600, now-14*86400, now)
						}
						if err != nil {
							return err
						}
					}
					return nil
				})
				held = nil
				rollup(t, db, now)
				matches(t, db, now)
			}
		}
		rollup(t, db, now)
		matches(t, db, now)
	}
}

func TestFR_METRIC_03_1_SixtySamplesMakeOneMinute(t *testing.T) {
	db := open(t)
	write(t, db, func(tx *sqlitex.Tx) error {
		for i := range 60 {
			cpu := float64(i)
			insertSample(t, tx, "hst_a", base+int64(i), &proto.Sample{TS: time.Unix(base+int64(i), 0), CPUPct: &cpu})
		}
		return nil
	})
	rollup(t, db, base+120)
	got := table(t, db, "SELECT ts - ?, n, cpu_avg, cpu_max FROM host_rollups_1m", base)
	if !slices.Equal(got, []string{"0 60 29.5 59"}) {
		t.Fatal(got)
	}
	everything := func() []string {
		return table(t, db, "SELECT "+rolled+" FROM host_rollups_1m")
	}
	before := everything()
	exec(t, db, "DELETE FROM metrics_meta")
	rollup(t, db, base+120)
	rollup(t, db, base+120)
	if after := everything(); !slices.Equal(before, after) {
		t.Fatal(before, after)
	}
}

func TestFR_METRIC_03_3_CatchesUpAfterAGapOfThreeHours(t *testing.T) {
	db, r := open(t), rand.New(rand.NewPCG(9, 9))
	fill := func(from, to int64) {
		write(t, db, func(tx *sqlitex.Tx) error {
			for h := range 30 {
				for ts := from; ts < to; ts += 15 {
					insertSample(t, tx, fmt.Sprintf("hst_%02d", h), ts, randomSample(r, ts, false))
				}
			}
			return nil
		})
	}
	fill(base, base+600)
	rollup(t, db, base+600)
	fill(base+600, base+3*3600)
	rollup(t, db, base+6*3600)
	matches(t, db, base+6*3600)
	if got := mark(t, db, "rollup_1m.watermark"); got != base+6*3600-120 {
		t.Fatal("1m watermark", got-base)
	}
	if got := mark(t, db, "rollup_1h.watermark"); got != base+4*3600 {
		t.Fatal("1h watermark", got-base)
	}
}

func TestFR_METRIC_03_H3_09_RewindStopsAtTheRetentionOfTheSource(t *testing.T) {
	db := open(t)
	rollup(t, db, base)
	exec(t, db, `INSERT INTO metrics_meta (key, value) VALUES ('rollup_1m.watermark', ?), ('rollup_1h.watermark', ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`, base+7200, base+7200)
	rewind := func(sample, minuteFloor, hourFloor int64) (int64, int64) {
		write(t, db, func(tx *sqlitex.Tx) error {
			return metrics.Rewind(context.Background(), tx, sample, minuteFloor, hourFloor, base)
		})
		return mark(t, db, "rollup_1m.watermark") - base, mark(t, db, "rollup_1h.watermark") - base
	}
	for _, c := range []struct{ sample, minuteFloor, hourFloor, minute, hour int64 }{
		{7300, 0, 0, 7200, 7200},
		{5000, 0, 0, 4980, 3600},
		{6000, 0, 0, 4980, 3600},
		{100, 3601, 3601, 3660, 3600},
		{100, 3700, 0, 3660, 0},
	} {
		if minute, hour := rewind(base+c.sample, base+c.minuteFloor, base+c.hourFloor); minute != c.minute || hour != c.hour {
			t.Fatalf("%+v: %d %d", c, minute, hour)
		}
	}
}
