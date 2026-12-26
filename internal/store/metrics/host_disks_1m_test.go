package metrics_test

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/18cygnus/hostwatch/internal/proto"
	"github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func BenchmarkInsertDisks(b *testing.B) {
	for _, shape := range []struct{ samples, disks int }{{1, 2}, {200, 16}} {
		b.Run(fmt.Sprintf("%dx%d", shape.samples, shape.disks), func(b *testing.B) {
			ctx := context.Background()
			db, err := sqlitex.Open(ctx, sqlitex.Options{Dir: b.TempDir()})
			if err != nil {
				b.Fatal(err)
			}
			defer db.Close()
			used := int64(1)
			var disks []proto.Disk
			for i := range shape.disks {
				disks = append(disks, proto.Disk{Mount: fmt.Sprintf("/mnt/%d", i), TotalBytes: 100, UsedBytes: &used})
			}
			ts := int64(0)
			for b.Loop() {
				err := db.Metrics.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
					for range shape.samples {
						ts += 60
						if err := metrics.InsertDisks(ctx, tx, "hst_bench", ts, disks); err != nil {
							return err
						}
					}
					return nil
				})
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestFR_METRIC_08_L8_DiskHistoryIsEachMountOfOneHostInsideTheWindow(t *testing.T) {
	ctx := context.Background()
	db, err := sqlitex.Open(ctx, sqlitex.Options{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	used := int64(7)
	err = db.Metrics.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		for _, host := range []string{"hst_a", "hst_b"} {
			for _, ts := range []int64{600, 60, 120, 660, 720} {
				if err := metrics.InsertDisks(ctx, tx, host, ts, []proto.Disk{{Mount: "/b", TotalBytes: 100, UsedBytes: &used},
					{Mount: "/a", TotalBytes: 200, UsedBytes: &used}}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var got map[string][]metrics.DiskPoint
	var none map[string][]metrics.DiskPoint
	if err := db.Metrics.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		if got, err = metrics.DiskHistory(ctx, tx, "hst_a", 60, 660); err != nil {
			return err
		}
		none, err = metrics.DiskHistory(ctx, tx, "hst_none", 0, 1000)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	want := map[string][]metrics.DiskPoint{"/a": {{TS: 120, Used: 7, Total: 200}, {TS: 600, Used: 7, Total: 200}, {TS: 660, Used: 7, Total: 200}},
		"/b": {{TS: 120, Used: 7, Total: 100}, {TS: 600, Used: 7, Total: 100}, {TS: 660, Used: 7, Total: 100}}}
	if !reflect.DeepEqual(got, want) || len(none) != 0 {
		t.Fatal(got, none)
	}
}
