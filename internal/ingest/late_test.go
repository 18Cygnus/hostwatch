package ingest

import (
	"context"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/proto"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const lateHost = "hst_00000000000000000000000009"

type buffered struct {
	t       *testing.T
	db      *sqlitex.DB
	service *Service
}

func newBuffered(t *testing.T) *buffered {
	t.Helper()
	ctx := context.Background()
	db, err := sqlitex.Open(ctx, sqlitex.Options{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	err = db.Hostwatch.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		_, err := tx.Exec("INSERT INTO hosts (id, name, agent_secret_hash) VALUES (?, 'h', ?)", lateHost, digest(lateHost))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(ctx, db, clock.NewFake(time.Unix(epoch, 0)), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	return &buffered{t, db, s}
}

func (b *buffered) push(received, from, to, step int64) error {
	ram := int64(1)
	r := &proto.PushRequest{ProtocolVersion: 1, AgentVersion: "0.1.0", SentAt: time.Unix(received, 0), IntervalSeconds: int(step),
		Host: proto.HostInfo{Hostname: "h", Cores: 1, RAMTotalBytes: &ram}}
	for ts := from; ts < to; ts += step {
		cpu := 50.0
		r.Samples = append(r.Samples, proto.Sample{TS: time.Unix(ts, 0), CPUPct: &cpu})
	}
	_, err := b.service.Push(context.Background(), lateHost, "192.0.2.1", time.Unix(received, 0), r)
	return err
}

func (b *buffered) rollup(now int64) {
	b.t.Helper()
	ctx, w := context.Background(), b.db.Metrics.Writer
	if err := storemetrics.RollupMinutes(ctx, w, now, now-48*3600); err != nil {
		b.t.Fatal(err)
	}
	if err := storemetrics.RollupHours(ctx, w, now, now-14*86400); err != nil {
		b.t.Fatal(err)
	}
}

func (b *buffered) number(query string, args ...any) (n int64) {
	b.t.Helper()
	if err := b.db.Metrics.Reader.Do(context.Background(), func(tx *sqlitex.Tx) error {
		return tx.QueryRow(query, args...).Scan(&n)
	}); err != nil {
		b.t.Fatal(query, err)
	}
	return n
}

func (b *buffered) mark(key string) int64 {
	return b.number("SELECT CAST(value AS INTEGER) FROM metrics_meta WHERE key = ?", key) - epoch
}

func (b *buffered) exec(statement string) {
	b.t.Helper()
	if err := b.db.Metrics.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
		_, err := tx.Exec(statement)
		return err
	}); err != nil {
		b.t.Fatal(statement, err)
	}
}

const rolled = "SELECT coalesce(sum(n), 0) FROM "

func TestFR_METRIC_03_H3_09_ABufferAfterAnOutageIsRolledInItsOwnTransaction(t *testing.T) {
	const hour = 3600
	for name, c := range map[string]struct{ step, outage, back int64 }{
		"5 minutes at 15 seconds":                {15, 300, 2*hour + 1800},
		"20 minutes at 60 seconds":               {60, 1200, 2*hour + 1800},
		"5 minutes across the hour":              {15, 300, 3*hour + 120},
		"20 minutes across the hour":             {60, 1200, 3*hour + 600},
		"last minute of an hour already rolled":  {15, 60, 3 * hour},
		"after rollup_1h ran for the whole hour": {60, 1200, 3 * hour},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBuffered(t)
			back := epoch + c.back
			gone := back - c.outage
			for ts := epoch; ts < gone; ts += c.step {
				if err := b.push(ts, ts, ts+1, c.step); err != nil {
					t.Fatal(err)
				}
			}
			b.rollup(back + 180)
			minute, hourMark := b.mark("rollup_1m.watermark"), b.mark("rollup_1h.watermark")
			if minute < c.back {
				t.Fatal("not rolled before the buffer arrived", minute)
			}
			if err := b.push(back+180, gone, back, c.step); err != nil {
				t.Fatal(err)
			}
			if m, h := b.mark("rollup_1m.watermark"), b.mark("rollup_1h.watermark"); m != minute || h != hourMark {
				t.Fatalf("the watermarks moved from %d %d to %d %d", minute, hourMark, m, h)
			}
			stored := b.number("SELECT count(*) FROM host_samples")
			if stored != c.back/c.step {
				t.Fatal("samples", stored, c.back/c.step)
			}
			if got := b.number(rolled + "host_rollups_1m"); got != stored {
				t.Fatalf("minutes hold %d of %d samples before any job ran", got, stored)
			}
			want := b.number("SELECT count(*) FROM host_samples WHERE ts < ?", epoch+hourMark+hour)
			if got := b.number(rolled + "host_rollups_1h"); got != want {
				t.Fatalf("the hours already rolled hold %d of %d samples before any job ran", got, want)
			}
			b.rollup(back + 2*hour)
			for _, table := range []string{"host_rollups_1m", "host_rollups_1h"} {
				if got := b.number(rolled + table); got != stored {
					t.Fatalf("%s holds %d of %d samples", table, got, stored)
				}
			}
		})
	}
}

func TestFR_METRIC_03_H3_09_TheRollupsAreWrittenInTheTransactionOfTheSample(t *testing.T) {
	b := newBuffered(t)
	if err := b.push(epoch+600, epoch+600, epoch+601, 15); err != nil {
		t.Fatal(err)
	}
	b.rollup(epoch + 900)
	b.exec("CREATE TRIGGER stuck BEFORE INSERT ON host_rollups_1m BEGIN SELECT RAISE(ABORT, 'stuck'); END")
	if err := b.push(epoch+900, epoch+60, epoch+61, 15); err == nil {
		t.Fatal("the push was acknowledged")
	}
	if got := b.number("SELECT count(*) FROM host_samples"); got != 1 {
		t.Fatal("a sample was stored without its rollup", got)
	}
	b.exec("DROP TRIGGER stuck")
	if err := b.push(epoch+900, epoch+60, epoch+61, 15); err != nil {
		t.Fatal(err)
	}
	if got := b.number(rolled + "host_rollups_1m"); got != 2 {
		t.Fatal(got)
	}
}

func TestFR_METRIC_03_H3_09_ABucketWhoseSourceIsPastRetentionIsNotBuiltAgain(t *testing.T) {
	b := newBuffered(t)
	now := epoch + 72*3600
	if err := b.db.Hostwatch.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
		_, err := tx.Exec("UPDATE hub_settings SET retention_rollup_1m_days = 1")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := b.push(now, now-60, now, 15); err != nil {
		t.Fatal(err)
	}
	b.rollup(now + 120)
	beyondMinutes, partial := now-30*3600, now-48*3600+30
	for _, ts := range []int64{beyondMinutes, partial} {
		if err := b.push(now+30, ts, ts+1, 15); err != nil {
			t.Fatal(err)
		}
	}
	if got := b.number("SELECT count(*) FROM host_rollups_1m WHERE ts = ?", beyondMinutes/60*60); got != 1 {
		t.Fatal("a minute inside the retention of the samples was not built", got)
	}
	if got := b.number("SELECT count(*) FROM host_rollups_1h WHERE ts = ?", beyondMinutes/3600*3600); got != 0 {
		t.Fatal("an hour past the retention of the minutes was built", got)
	}
	if got := b.number("SELECT count(*) FROM host_rollups_1m WHERE ts = ?", partial/60*60); got != 0 {
		t.Fatal("a minute that starts past the retention of the samples was built", got)
	}
}

func TestFR_METRIC_03_H3_09_ALateSampleDoesNotMakeTheJobRollEveryHostAgain(t *testing.T) {
	b := newBuffered(t)
	for n := range 20 {
		id := fmt.Sprintf("hst_%026d", 100+n)
		b.exec("INSERT INTO host_presence (host_id, last_seen_at) VALUES ('" + id + "', 1)")
		b.exec(fmt.Sprintf(`WITH RECURSIVE at(ts) AS (SELECT %d UNION ALL SELECT ts + 60 FROM at WHERE ts + 60 < %d)
			INSERT INTO host_samples (host_id, ts, agent_ts) SELECT '%s', ts, ts FROM at`, epoch, epoch+47*3600, id))
	}
	now := epoch + 47*3600
	if err := b.push(now, now-60, now, 15); err != nil {
		t.Fatal(err)
	}
	b.rollup(now + 120)
	b.exec("CREATE TABLE written (n INTEGER)")
	for _, event := range []string{"INSERT", "UPDATE"} {
		b.exec("CREATE TRIGGER count_" + event + " AFTER " + event + " ON host_rollups_1m BEGIN INSERT INTO written VALUES (1); END")
	}
	if err := b.push(now+150, epoch+60, epoch+61, 15); err != nil {
		t.Fatal(err)
	}
	b.rollup(now + 180)
	if got := b.number("SELECT count(*) FROM written"); got > 2*21 {
		t.Fatalf("one late sample made %d minute buckets be written again", got)
	}
}

func TestFR_METRIC_03_P3_05_ALatePushBetweenTheMinuteAndTheHourJobLosesNoHour(t *testing.T) {
	b := newBuffered(t)
	for ts := epoch; ts < epoch+2*3600; ts += 60 {
		if err := b.push(ts, ts, ts+1, 60); err != nil {
			t.Fatal(err)
		}
	}
	ctx, w, now := context.Background(), b.db.Metrics.Writer, epoch+2*3600+120
	if err := storemetrics.RollupMinutes(ctx, w, now, now-48*3600); err != nil {
		t.Fatal(err)
	}
	if err := b.push(now, epoch+90, epoch+91, 60); err != nil {
		t.Fatal(err)
	}
	if err := storemetrics.RollupHours(ctx, w, now, now-14*86400); err != nil {
		t.Fatal(err)
	}
	if got := b.number(rolled + "host_rollups_1h"); got != 121 {
		t.Fatal("samples in the hours", got)
	}
}

func TestFR_METRIC_03_H3_09_V1_ARaisedRetentionDoesNotThinABucketWhoseSamplesAreGone(t *testing.T) {
	b := newBuffered(t)
	now := epoch + 50*3600
	if err := b.push(epoch+60, epoch, epoch+60, 15); err != nil {
		t.Fatal(err)
	}
	b.rollup(epoch + 3600 + 200)
	for _, table := range []string{"host_rollups_1m", "host_rollups_1h"} {
		if got := b.number("SELECT n FROM "+table+" WHERE ts = ?", epoch); got != 4 {
			t.Fatal(table, "was not built from 4 samples", got)
		}
	}
	b.rollup(now)
	if err := storemetrics.Samples.Prune(context.Background(), b.db.Metrics.Writer, lateHost, now-48*3600); err != nil {
		t.Fatal(err)
	}
	if got := b.number("SELECT count(*) FROM host_samples"); got != 0 {
		t.Fatal("samples left", got)
	}
	if err := b.db.Hostwatch.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
		_, err := tx.Exec("UPDATE hub_settings SET retention_samples_hours = 336")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := b.push(now, epoch+5, epoch+6, 15); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"host_rollups_1m", "host_rollups_1h"} {
		if got := b.number("SELECT n FROM "+table+" WHERE ts = ?", epoch); got != 4 {
			t.Fatalf("%s holds %d of the 4 samples it was built from", table, got)
		}
	}
}
