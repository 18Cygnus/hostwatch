package alert

import (
	"math"
	"strings"
	"testing"
	"time"

	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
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

const certIncident = "SELECT status || ' | ' || title || ' | ' || lede || ' | ' || opened_at FROM incidents"

func (w *world) certificateEnds(in time.Duration) {
	w.t.Helper()
	w.metric("UPDATE check_state SET tls_days_left = ?, tls_not_after = ?", int(math.Floor(in.Hours()/24)), w.clock.Now().Add(in).Unix())
}

func datedCertificate(t *testing.T, name string, days int) *world {
	t.Helper()
	w := newWorld(t)
	w.only("tls_expiring")
	c := w.check(name, "")
	w.exec("UPDATE checks SET type = 'http', target = 'https://example.test'")
	w.storeCheck(c)
	w.certificateEnds(time.Duration(days)*24*time.Hour + time.Hour)
	w.wait(30 * time.Second)
	return w
}

func (w *world) incidentIs(status, suffix, lede string) {
	w.t.Helper()
	opened := w.column("SELECT opened_at FROM incidents")[0]
	w.want(certIncident, status+" | shop certificate "+suffix+" | The TLS certificate of "+lede+" | "+opened)
}

func TestFR_INC_01_AnOpenCertificateIncidentNamesTheCertificateTheCheckNowSees(t *testing.T) {
	const below, expired = "shop has fewer than 14 days left.", "shop has expired."
	w := datedCertificate(t, "shop", 5)
	w.incidentIs("open", "expires 6 Jan", below)
	writes := w.db.Hostwatch.Writer.Commits()
	w.published()
	w.wait(5 * time.Minute)
	if n := w.db.Hostwatch.Writer.Commits() - writes; n != 0 {
		t.Errorf("%d writes while nothing changed", n)
	}
	events := w.column("SELECT count(*) FROM incident_events")

	w.certificateEnds(9*24*time.Hour + time.Hour)
	w.wait(30 * time.Second)
	w.incidentIs("open", "expires 10 Jan", below)
	w.want("SELECT count(*) FROM incident_events", events...)
	if got := strings.Join(w.published(), "\n"); strings.Count(got, `incident.changed {"incident_id"`) != 1 || !strings.Contains(got, `"change":"updated","status":"open","severity":"warn"`) ||
		!strings.Contains(got, `"check_id":"chk_`) {
		t.Errorf("published %s", got)
	}

	w.exec("UPDATE checks SET name = 'renamed'")
	w.exec("UPDATE incidents SET status = 'ack', acked_at = 1")
	w.certificateEnds(3*24*time.Hour + time.Hour)
	w.wait(30 * time.Second)
	w.incidentIs("ack", "expires 4 Jan", below)

	w.metric("UPDATE check_state SET tls_days_left = NULL, tls_not_after = NULL")
	w.wait(30 * time.Second)
	w.incidentIs("ack", "expires 4 Jan", below)
	w.metric("UPDATE check_state SET tls_days_left = 4")
	w.wait(30 * time.Second)
	w.incidentIs("ack", "expires 4 Jan", below)

	w.certificateEnds(2*24*time.Hour + time.Hour)
	w.wait(30 * time.Second)
	w.incidentIs("ack", "expires 3 Jan", below)

	w.clock.Jump(4 * 24 * time.Hour)
	w.wait(time.Minute)
	w.incidentIs("ack", "expired 3 Jan", expired)
	w.clock.Jump(-4 * 24 * time.Hour)
	w.wait(time.Minute)
	w.incidentIs("ack", "expires 3 Jan", below)

	w.exec("UPDATE hub_settings SET timezone = 'Pacific/Honolulu'")
	w.wait(30 * time.Second)
	w.incidentIs("ack", "expires 2 Jan", below)

	w.certificateEnds(90 * 24 * time.Hour)
	w.wait(5 * time.Minute)
	w.incidentIs("resolved", "expires 2 Jan", below)
}

func TestFR_INC_01_ACertificateTitleWithoutADateOrOfAResolvedIncidentStays(t *testing.T) {
	for _, title := range []string{"shop certificate expiring, days left: 4", "shop certificate expired, days ago: 4",
		"shop certificate expires soon", "shop certificate has expired"} {
		w := datedCertificate(t, "shop", 5)
		w.exec("UPDATE incidents SET title = ?", title)
		w.certificateEnds(9*24*time.Hour + time.Hour)
		w.wait(time.Minute)
		w.want("SELECT title FROM incidents", title)
	}
	w := datedCertificate(t, "shop", 5)
	id, was := w.column("SELECT id FROM incidents")[0], w.column("SELECT title FROM incidents")[0]
	retitle := func(from string) (status string) {
		t.Helper()
		if err := w.db.Hostwatch.Writer.Do(t.Context(), func(tx *sqlitex.Tx) (err error) {
			status, _, err = storeconfig.RetitleIncident(t.Context(), tx, id, from, "new", "lede")
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return status
	}
	w.published()
	w.exec("CREATE TRIGGER overtaken BEFORE UPDATE OF title ON incidents BEGIN SELECT RAISE(IGNORE); END")
	w.certificateEnds(7*24*time.Hour + time.Hour)
	w.wait(time.Minute)
	if got := strings.Join(w.published(), "\n"); strings.Contains(got, "incident.changed") {
		t.Errorf("a title that was not written was announced: %s", got)
	}
	w.exec("DROP TRIGGER overtaken")
	if got := retitle("another title"); got != "" {
		t.Errorf("a title that had changed in between was written over, status %q", got)
	}
	w.exec("UPDATE incidents SET status = 'resolved', resolved_at = 1, resolve_reason = 'manual', manual_latch = 1")
	if got := retitle(was); got != "" {
		t.Errorf("a resolved incident was written to, status %q", got)
	}
	w.certificateEnds(9*24*time.Hour + time.Hour)
	w.wait(time.Minute)
	w.want("SELECT title FROM incidents", was)
}

func TestFR_INC_01_ALongCheckNameIsCutSoTheNewDateStillFits(t *testing.T) {
	w := datedCertificate(t, strings.Repeat("é", 100), 5)
	w.certificateEnds(400 * 24 * time.Hour * -1)
	w.wait(time.Minute)
	const suffix = " certificate expired 27 Nov 2025"
	w.want("SELECT title FROM incidents", strings.Repeat("é", 120-len(suffix))+suffix)
	w.certificateEnds(3*24*time.Hour + time.Hour)
	w.wait(time.Minute)
	const again = " certificate expires 4 Jan"
	w.want("SELECT title FROM incidents", strings.Repeat("é", 120-len(again))+again)
}

func TestFR_INC_01_ACertificateIncidentOpensWithTheDateOfTheHubZone(t *testing.T) {
	for zone, c := range map[string]struct {
		ends time.Duration
		want string
	}{"Pacific/Honolulu": {time.Hour, "shop certificate expires 5 Jan"}, "Nowhere/City": {23 * time.Hour, "shop certificate expires 6 Jan"}} {
		w := newWorld(t)
		w.only("tls_expiring")
		shop := w.check("shop", "")
		w.exec("UPDATE checks SET type = 'http', target = 'https://example.test'")
		w.exec("UPDATE hub_settings SET timezone = ?", zone)
		w.storeCheck(shop)
		w.certificateEnds(5*24*time.Hour + c.ends)
		w.wait(30 * time.Second)
		if got := w.metricColumn("SELECT text FROM hub_events WHERE kind = 'incident_opened'"); len(got) != 1 || got[0] != c.want {
			t.Errorf("%s: opened as %q, want %q", zone, got, c.want)
		}
	}
}
