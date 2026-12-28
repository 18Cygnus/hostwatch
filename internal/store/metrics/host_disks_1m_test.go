package metrics_test

import (
	"context"
	"fmt"
	"math"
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
	want := map[string][]metrics.DiskPoint{"/a": {{TS: 120, Used: 7, Free: 193, Total: 200}, {TS: 600, Used: 7, Free: 193, Total: 200}, {TS: 660, Used: 7, Free: 193, Total: 200}},
		"/b": {{TS: 120, Used: 7, Free: 93, Total: 100}, {TS: 600, Used: 7, Free: 93, Total: 100}, {TS: 660, Used: 7, Free: 93, Total: 100}}}
	if !reflect.DeepEqual(got, want) || len(none) != 0 {
		t.Fatal(got, none)
	}
}

func TestFR_METRIC_08_L10_5_TheUsedPercentIsTheOneDfShows(t *testing.T) {
	ctx := context.Background()
	db, err := sqlitex.Open(ctx, sqlitex.Options{Dir: t.TempDir(), Readers: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for i, c := range []struct {
		name              string
		used, total       int64
		free              *int64
		pct, fullestAfter float64
	}{
		{"ext4 with five percent reserved", 95, 100, new(int64(0)), 100, 0},
		{"half of the unreserved part", 45, 100, new(int64(45)), 50, 0},
		{"xfs", 50, 100, new(int64(50)), 50, 0},
		{"an agent that sends no free", 95, 100, nil, 95, 0},
		{"nothing used and nothing free", 0, 100, new(int64(0)), 0, 0},
		{"the largest numbers", math.MaxInt64, math.MaxInt64, new(int64(math.MaxInt64)), 50, 0},
		{"the largest numbers without free", math.MaxInt64, math.MaxInt64, nil, 100, 0},
	} {
		d := proto.Disk{Mount: "/", TotalBytes: c.total, UsedBytes: &c.used, FreeBytes: c.free}
		if got := metrics.UsedPct(&d); math.Abs(got-c.pct) > 0.001 {
			t.Error(c.name, "ingest", got, c.pct)
		}
		var stored float64
		if err := db.Metrics.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
			if err := metrics.InsertDisks(ctx, tx, "hst_a", int64(i*60), []proto.Disk{d}); err != nil {
				return err
			}
			return tx.QueryRow("SELECT used_pct FROM host_disks_1m WHERE ts = ?", i*60).Scan(&stored)
		}); err != nil {
			t.Fatal(c.name, err)
		}
		if math.Abs(stored-c.pct) > 0.001 {
			t.Error(c.name, "column", stored, c.pct)
		}
	}
}

func TestFR_METRIC_08_L10_5_TheFullestDiskIsTheOneWithTheLeastLeftForItsSize(t *testing.T) {
	full, roomy := int64(90), int64(92)
	disks := []proto.Disk{{Mount: "/", TotalBytes: 100, UsedBytes: &roomy, FreeBytes: new(int64(8))},
		{Mount: "/data", TotalBytes: 100, UsedBytes: &full, FreeBytes: new(int64(0))}}
	if d, pct := metrics.Fullest(disks); d.Mount != "/data" || pct != 100 {
		t.Error(d.Mount, pct)
	}
}

func TestFR_METRIC_08_ARY118_ADiskFromTheFileManagerIsNeverTheFullest(t *testing.T) {
	disk := func(mount string, used int64) proto.Disk {
		return proto.Disk{Mount: mount, TotalBytes: 100, UsedBytes: &used}
	}
	for _, c := range []struct {
		disks []proto.Disk
		want  string
	}{
		{[]proto.Disk{disk("/media/a/usb", 99), disk("/", 10), disk("/run/media/a/wd", 98)}, "/"},
		{[]proto.Disk{disk("/", 10), disk("/media/nas", 50)}, "/media/nas"},
		{[]proto.Disk{disk("/media/a/usb", 99)}, ""},
	} {
		d, pct := metrics.Fullest(c.disks)
		got := ""
		if d != nil {
			got = d.Mount
		}
		if got != c.want || d == nil && pct != 0 {
			t.Error(c.disks[0].Mount, got, pct)
		}
	}
}
