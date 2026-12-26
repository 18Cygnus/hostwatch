package alert

import (
	"testing"

	"github.com/18cygnus/hostwatch/internal/store/readmodel"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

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
