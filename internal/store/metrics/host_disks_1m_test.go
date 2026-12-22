package metrics_test

import (
	"context"
	"fmt"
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
