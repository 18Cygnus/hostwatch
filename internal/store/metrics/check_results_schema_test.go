package metrics_test

import (
	"context"
	"testing"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func TestFR_CHECK_11_AnExpiredCertificateHasItsOwnError(t *testing.T) {
	db := open(t)
	insert := func(ts int, code string) error {
		return db.Metrics.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
			_, err := tx.Exec("INSERT INTO check_results (check_id, ts, ok, error) VALUES ('chk_a', ?, 0, ?)", ts, code)
			return err
		})
	}
	for ts, code := range []string{"timeout", "dns", "refused", "unreachable", "tls", "cert_expired", "status", "keyword", "blocked", "internal"} {
		if err := insert(ts, code); err != nil {
			t.Error(code, err)
		}
	}
	if insert(100, "certificate_expired") == nil {
		t.Error("an unknown error code was accepted")
	}
}
