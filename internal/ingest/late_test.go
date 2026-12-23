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

func TestFR_METRIC_03_H3_09_ABufferAfterAnOutageReachesBothRollups(t *testing.T) {
	const hour = 3600
	for name, c := range map[string]struct{ step, outage, back int64 }{
		"5 minutes at 15 seconds":                {15, 300, 2*hour + 1800},
		"20 minutes at 60 seconds":               {60, 1200, 2*hour + 1800},
		"5 minutes across the hour":              {15, 300, 3*hour + 120},
		"20 minutes across the hour":             {60, 1200, 3*hour + 600},
		"last minute of an hour already rolled":  {15, 60, 3*hour + 0},
		"after rollup_1h ran for the whole hour": {60, 1200, 3*hour + 0},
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
			minute, rolledHour := b.mark("rollup_1m.watermark"), b.mark("rollup_1h.watermark")
			if minute < c.back {
				t.Fatal("not rolled before the buffer arrived", minute)
			}
			if err := b.push(back+180, gone, back, c.step); err != nil {
				t.Fatal(err)
			}
			if got := b.mark("rollup_1m.watermark"); got != (gone-epoch)/60*60 {
				t.Fatalf("1m watermark %d after a sample at %d, was %d", got, gone-epoch, minute)
			}
			if got := b.mark("rollup_1h.watermark"); got != min(rolledHour, (gone-epoch)/hour*hour) {
				t.Fatalf("1h watermark %d, was %d", got, rolledHour)
			}
			b.rollup(back + 2*hour)
			stored := b.number("SELECT count(*) FROM host_samples")
			if stored != c.back/c.step {
				t.Fatal("samples", stored, c.back/c.step)
			}
			for _, rollups := range []string{"host_rollups_1m", "host_rollups_1h"} {
				if got := b.number("SELECT sum(n) FROM " + rollups); got != stored {
					t.Fatalf("%s holds %d of %d samples", rollups, got, stored)
				}
			}
		})
	}
}

func TestFR_METRIC_03_H3_09_TheWatermarkMovesInTheTransactionOfTheSample(t *testing.T) {
	b := newBuffered(t)
	if err := b.push(epoch+600, epoch+600, epoch+601, 15); err != nil {
		t.Fatal(err)
	}
	b.rollup(epoch + 900)
	exec := func(statement string) {
		if err := b.db.Metrics.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
			_, err := tx.Exec(statement)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TRIGGER stuck BEFORE UPDATE ON metrics_meta BEGIN SELECT RAISE(ABORT, 'stuck'); END")
	if err := b.push(epoch+900, epoch+60, epoch+61, 15); err == nil {
		t.Fatal("the push was acknowledged")
	}
	if got := b.number("SELECT count(*) FROM host_samples"); got != 1 {
		t.Fatal("a sample was stored without its watermark", got)
	}
	exec("DROP TRIGGER stuck")
	if err := b.push(epoch+900, epoch+60, epoch+61, 15); err != nil {
		t.Fatal(err)
	}
	if got := b.mark("rollup_1m.watermark"); got != 60 {
		t.Fatal(got)
	}
}

func TestFR_METRIC_03_H3_09_TheWatermarkStaysInsideTheRetentionOfTheSamples(t *testing.T) {
	b := newBuffered(t)
	now := epoch + 72*3600
	if err := b.push(now, now-60, now, 15); err != nil {
		t.Fatal(err)
	}
	b.rollup(now + 120)
	oldest := now - 48*3600 + 30
	if err := b.push(now+30, oldest, oldest+1, 15); err != nil {
		t.Fatal(err)
	}
	if got, want := b.mark("rollup_1m.watermark"), (oldest-epoch+59)/60*60; got != want {
		t.Fatal(fmt.Sprintf("watermark %d, want the first whole minute %d", got, want))
	}
}
