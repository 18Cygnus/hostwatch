package alert

import (
	"slices"
	"testing"
	"time"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
)

func runs(t *testing.T, zoneName, after string, w storeconfig.Window) (out []string) {
	t.Helper()
	zone, err := time.LoadLocation(zoneName)
	if err != nil {
		t.Fatal(err)
	}
	from, err := time.Parse(time.RFC3339, after)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range Runs(w, from, zone, 3) {
		out = append(out, r.From.In(zone).Format("Mon 02 15:04 MST")+" to "+r.To.In(zone).Format("Mon 02 15:04 MST"))
	}
	return out
}

func weekly(days int64, start string, minutes int64) storeconfig.Window {
	return storeconfig.Window{Kind: "weekly", Weekdays: days, StartTime: start, Minutes: minutes}
}

const sunday, saturday, everyDay = 1 << 6, 1 << 5, 127

func TestFR_ALERT_09_L4_3_AWeeklyWindowRunsOnceEachWeekAcrossTheClockChanges(t *testing.T) {
	for name, c := range map[string]struct {
		zone, after string
		window      storeconfig.Window
		want        []string
	}{
		"a start time that does not exist moves forward by the gap": {"America/New_York", "2027-03-07T12:00:00Z", weekly(sunday, "02:30", 60),
			[]string{"Sun 14 03:30 EDT to Sun 14 04:30 EDT", "Sun 21 02:30 EDT to Sun 21 03:30 EDT", "Sun 28 02:30 EDT to Sun 28 03:30 EDT"}},
		"a start time that comes twice runs from the first": {"America/New_York", "2027-10-31T12:00:00Z", weekly(sunday, "01:30", 60),
			[]string{"Sun 07 01:30 EDT to Sun 07 01:30 EST", "Sun 14 01:30 EST to Sun 14 02:30 EST", "Sun 21 01:30 EST to Sun 21 02:30 EST"}},
		"east of Greenwich": {"Europe/Berlin", "2027-03-27T12:00:00Z", weekly(sunday, "02:30", 30),
			[]string{"Sun 28 03:30 CEST to Sun 28 04:00 CEST", "Sun 04 02:30 CEST to Sun 04 03:00 CEST", "Sun 11 02:30 CEST to Sun 11 03:00 CEST"}},
		"over midnight": {"Asia/Jakarta", "2027-01-02T16:30:00Z", weekly(saturday, "23:00", 180),
			[]string{"Sat 02 23:00 WIB to Sun 03 02:00 WIB", "Sat 09 23:00 WIB to Sun 10 02:00 WIB", "Sat 16 23:00 WIB to Sun 17 02:00 WIB"}},
		"still running after midnight": {"Asia/Jakarta", "2027-01-02T18:59:59Z", weekly(saturday, "23:00", 180),
			[]string{"Sat 02 23:00 WIB to Sun 03 02:00 WIB", "Sat 09 23:00 WIB to Sun 10 02:00 WIB", "Sat 16 23:00 WIB to Sun 17 02:00 WIB"}},
		"over at its last second": {"Asia/Jakarta", "2027-01-02T19:00:00Z", weekly(saturday, "23:00", 180),
			[]string{"Sat 09 23:00 WIB to Sun 10 02:00 WIB", "Sat 16 23:00 WIB to Sun 17 02:00 WIB", "Sat 23 23:00 WIB to Sun 24 02:00 WIB"}},
		"longer than a day": {"UTC", "2027-01-10T12:00:00Z", weekly(everyDay, "00:00", 2880),
			[]string{"Sat 09 00:00 UTC to Mon 11 00:00 UTC", "Sun 10 00:00 UTC to Tue 12 00:00 UTC", "Mon 11 00:00 UTC to Wed 13 00:00 UTC"}},
		"a week long": {"UTC", "2027-01-10T12:00:00Z", weekly(sunday, "12:00", 10080),
			[]string{"Sun 10 12:00 UTC to Sun 17 12:00 UTC", "Sun 17 12:00 UTC to Sun 24 12:00 UTC", "Sun 24 12:00 UTC to Sun 31 12:00 UTC"}},
		"two days a week": {"UTC", "2027-01-01T00:00:00Z", weekly(1|1<<3, "09:15", 1),
			[]string{"Mon 04 09:15 UTC to Mon 04 09:16 UTC", "Thu 07 09:15 UTC to Thu 07 09:16 UTC", "Mon 11 09:15 UTC to Mon 11 09:16 UTC"}},
	} {
		if got := runs(t, c.zone, c.after, c.window); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestFR_ALERT_09_L4_3_NoDayOfAYearLosesOrDoublesItsRun(t *testing.T) {
	for _, zoneName := range []string{"America/New_York", "Europe/London", "Australia/Lord_Howe", "America/Santiago", "Asia/Beirut"} {
		zone, err := time.LoadLocation(zoneName)
		if err != nil {
			t.Fatal(err)
		}
		for _, start := range []string{"00:00", "00:30", "01:30", "02:00", "02:30", "23:30"} {
			first := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
			got := runsBetween(weekly(everyDay, start, 1), first, first.AddDate(1, 0, 0), zone)
			for i := 1; i < len(got); i++ {
				if apart := got[i].From.Sub(got[i-1].From); apart < 22*time.Hour || apart > 26*time.Hour {
					t.Fatal(zoneName, start, got[i-1].From.In(zone), got[i].From.In(zone))
				}
			}
			if len(got) < 365 || len(got) > 367 {
				t.Fatal(zoneName, start, len(got))
			}
		}
	}
}

func TestFR_ALERT_09_AOnceWindowRunsUntilItsEnd(t *testing.T) {
	w := storeconfig.Window{Kind: "once", StartsAt: 1_900_000_000, EndsAt: 1_900_000_060}
	for at, want := range map[int64]int{1_899_999_000: 1, 1_900_000_059: 1, 1_900_000_060: 0} {
		if got := Runs(w, time.Unix(at, 0), time.UTC, 3); len(got) != want {
			t.Error(at, got)
		}
	}
}
