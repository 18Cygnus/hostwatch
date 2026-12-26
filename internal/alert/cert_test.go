package alert

import (
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/store/readmodel"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func TestFR_INC_01_ACertificateTitleNamesTheExpiryDateInTheHubZone(t *testing.T) {
	const day = 24 * time.Hour
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	jakarta, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		t.Fatal(err)
	}
	losAngeles, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Fatal(err)
	}
	evening := time.Date(2027, 1, 5, 20, 0, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		at      time.Time
		days    int
		zone    *time.Location
		title   string
		expired bool
	}{
		"ahead":                    {now.Add(9 * day), 9, time.UTC, "expires 5 Jan", false},
		"past":                     {now.Add(-4 * day), -4, time.UTC, "expired 23 Dec", true},
		"this very second":         {now, 0, time.UTC, "expires 27 Dec", false},
		"a second ago":             {now.Add(-time.Second), -1, time.UTC, "expired 27 Dec", true},
		"passed since the probe":   {now.Add(-day), 2, time.UTC, "expired 26 Dec", true},
		"next day east of UTC":     {evening, 9, jakarta, "expires 6 Jan", false},
		"same day west of UTC":     {evening, 9, losAngeles, "expires 5 Jan", false},
		"300 days ahead":           {now.Add(300 * day), 300, time.UTC, "expires 23 Oct", false},
		"over 300 days ahead":      {now.Add(300*day + time.Second), 300, time.UTC, "expires 23 Oct 2027", false},
		"300 days past":            {now.Add(-300 * day), -300, time.UTC, "expired 2 Mar", true},
		"over 300 days past":       {now.Add(-300*day - time.Second), -301, time.UTC, "expired 2 Mar 2026", true},
		"before 1970":              {time.Date(1969, 7, 20, 0, 0, 0, 0, time.UTC), -20000, time.UTC, "expired 20 Jul 1969", true},
		"as far as x509 can write": {time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC), 106751, time.UTC, "expires 31 Dec 9999", false},
	} {
		at := c.at.Unix()
		title, expired := certTitle(&at, c.days, now, c.zone)
		if want := " certificate " + c.title; title != want || expired != c.expired {
			t.Errorf("%s: %q expired %v, want %q expired %v", name, title, expired, want, c.expired)
		}
	}
}

func TestFR_INC_01_ACertificateWithoutAStoredDateSaysSoonOrExpired(t *testing.T) {
	for days, want := range map[int]string{14: "expires soon", 0: "expires soon", -1: "has expired", -900: "has expired"} {
		title, expired := certTitle(nil, days, time.Unix(0, 0), time.UTC)
		if title != " certificate "+want || expired != (days < 0) {
			t.Errorf("%d days: %q expired %v", days, title, expired)
		}
	}
}

func TestFR_CHECK_11_TheEngineReadsTheExpiryDateAndTheHubZone(t *testing.T) {
	w := certificate(t, "shop", 5)
	read := func() (v readmodel.EngineView) {
		t.Helper()
		if err := w.db.Hostwatch.Reader.Do(t.Context(), func(tx *sqlitex.Tx) (err error) {
			v, err = readmodel.ReadEngine(t.Context(), tx, w.clock.Now(), nil)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return v
	}
	if got := read().Checks[0].CertNotAfter; got != nil {
		t.Fatalf("a check that was last probed before the upgrade has the date %d", *got)
	}
	w.exec("UPDATE hub_settings SET timezone = 'Asia/Jakarta'")
	w.metric("UPDATE check_state SET tls_not_after = ?", 12345)
	v := read()
	if got := v.Checks[0].CertNotAfter; got == nil || *got != 12345 || v.Timezone != "Asia/Jakarta" {
		t.Fatalf("date %v, zone %q", got, v.Timezone)
	}
}

func TestFR_ALERT_04_AReplacedCertificateStillNearExpiryKeepsTheSameIncident(t *testing.T) {
	const incidents = "SELECT count(*) || ' ' || max(status) || ' ' || max(title) || ' ' || max(opened_at) FROM incidents"
	w := certificate(t, "shop", 5)
	before := w.column(incidents)[0]
	w.metric("UPDATE check_state SET tls_days_left = 9, tls_not_after = ?", 12345)
	w.wait(10 * time.Minute)
	w.want(incidents, before)
}
