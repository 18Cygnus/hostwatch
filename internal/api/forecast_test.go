package api

import (
	"log/slog"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/proto"
	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/readmodel"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func TestFR_METRIC_08_L8_7_HostsAndTheStreamSayWhenAMountWillBeFull(t *testing.T) {
	f := newFleet(t)
	f.agents.Alerts = f.engine
	id := f.enroll(t, f.invite(t, ""), "db").HostID
	if err := f.db.Metrics.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
		for i := 180; i > 0; i-- {
			growing, flat := int64(75-i/6), int64(75)
			if err := storemetrics.InsertDisks(t.Context(), tx, id, f.clock.Now().Add(-time.Duration(i)*time.Minute).Unix(),
				[]proto.Disk{{Mount: "/", TotalBytes: 100, UsedBytes: &growing}, {Mount: "/var", TotalBytes: 200, UsedBytes: &flat}}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.push(t, id); err != nil {
		t.Fatal(err)
	}
	if disks := f.host(t, id).Latest.Disks; len(disks) != 2 || disks[0].FullIn != nil || disks[1].FullIn != nil {
		t.Fatalf("a forecast before the job ran: %+v", disks)
	}
	if err := f.engine.Forecast(t.Context()); err != nil {
		t.Fatal(err)
	}
	check := func(where string, root, data *int64) {
		t.Helper()
		if root == nil || *root < 2*3600 || *root > 3*3600 {
			t.Error(where, "/ is full in", root)
		}
		if data != nil {
			t.Error(where, "a flat mount is full in", *data)
		}
	}
	disks := f.host(t, id).Latest.Disks
	check("detail", disks[0].FullIn, disks[1].FullIn)
	page := into[listPage[readmodel.Host]](t, f.get(t, "/api/v1/hosts", "/api/v1/hosts", f.viewer), 200)
	check("list", page.Items[0].Latest.Disks[0].FullIn, page.Items[0].Latest.Disks[1].FullIn)

	feed := NewFeed(f.db, f.auth, f.clock, f.clock, slog.New(slog.DiscardHandler))
	for _, shown := range []bool{false, true} {
		if shown {
			feed.ShowForecasts(f.engine.FullIn)
		}
		_, events, err := feed.look(t.Context(), observed{})
		if err != nil {
			t.Fatal(err)
		}
		var updated *hostUpdated
		for _, e := range events {
			if data, ok := e.data.(hostUpdated); ok {
				updated = &data
			}
		}
		if updated == nil || updated.Latest == nil {
			t.Fatal("no host.updated with values", events)
		}
		if shown {
			check("stream", updated.Latest.Disks[0].FullIn, updated.Latest.Disks[1].FullIn)
		} else if updated.Latest.Disks[0].FullIn != nil {
			t.Error("a feed with no forecasts shows one")
		}
	}
}
