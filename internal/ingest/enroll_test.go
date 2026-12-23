package ingest

import (
	"log/slog"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/proto"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
	"github.com/18cygnus/hostwatch/internal/testkit"
)

func enrollable(t *testing.T) (*Service, *sqlitex.DB, string) {
	t.Helper()
	db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: t.TempDir(), Readers: 2})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	s, err := New(t.Context(), db, testkit.NewClock(), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	secret, hash := "hwe_TESTTEST", digest("hwe_TESTTEST")
	if err := db.Hostwatch.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
		_, err := tx.Exec("INSERT INTO enrollment_tokens (id, token_hash, token_prefix, expires_at) VALUES ('tok_00000000000000000000000001', ?, 'hwe_TEST', ?)",
			hash, testkit.Epoch.Add(time.Hour).Unix())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return s, db, secret
}

func TestFR_HOST_07_2_ACommittedHostIsAlreadyInTheMapSoADeleteCannotBeUndone(t *testing.T) {
	s, db, token := enrollable(t)
	s.mu.RLock()
	done := make(chan error, 1)
	go func() {
		_, err := s.Enroll(t.Context(), token, "192.0.2.1", &proto.EnrollRequest{Host: proto.HostInfo{Hostname: "app", Cores: 1}})
		done <- err
	}()
	var committed int
	for end := time.Now().Add(300 * time.Millisecond); committed == 0 && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if err := db.Hostwatch.Reader.Do(t.Context(), func(tx *sqlitex.Tx) error {
			return tx.QueryRow("SELECT count(*) FROM hosts").Scan(&committed)
		}); err != nil {
			t.Error(err)
		}
	}
	s.mu.RUnlock()
	if committed != 0 {
		t.Error("the host was committed before the map knew it")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestFR_HOST_07_2_AFailedEnrollLeavesNoSecretInTheMap(t *testing.T) {
	s, db, token := enrollable(t)
	if err := db.Hostwatch.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
		_, err := tx.Exec("CREATE TRIGGER refuse BEFORE INSERT ON audit_events BEGIN SELECT RAISE(ABORT, 'refused'); END")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Enroll(t.Context(), token, "192.0.2.1", &proto.EnrollRequest{Host: proto.HostInfo{Hostname: "app", Cores: 1}}); err == nil {
		t.Fatal("enrolled without an audit row")
	}
	if len(s.bySecret) != 0 || len(s.byHost) != 0 {
		t.Error(s.bySecret, s.byHost)
	}
}
