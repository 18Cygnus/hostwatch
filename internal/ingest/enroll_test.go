package ingest

import (
	"log/slog"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/proto"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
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

func TestFR_HOST_07_2_AHostRevokedBeforeItsEnrollReachesMetricsLeavesNoRows(t *testing.T) {
	s, db, token := enrollable(t)
	held, release := make(chan struct{}), make(chan struct{})
	go db.Metrics.Writer.Do(t.Context(), func(*sqlitex.Tx) error {
		close(held)
		<-release
		return nil
	})
	<-held
	done := make(chan error, 1)
	go func() {
		_, err := s.Enroll(t.Context(), token, "192.0.2.1", &proto.EnrollRequest{Host: proto.HostInfo{Hostname: "app", Cores: 1}})
		done <- err
	}()
	var id string
	for end := time.Now().Add(5 * time.Second); id == "" && time.Now().Before(end); time.Sleep(time.Millisecond) {
		db.Hostwatch.Reader.Do(t.Context(), func(tx *sqlitex.Tx) error { return tx.QueryRow("SELECT id FROM hosts").Scan(&id) })
	}
	s.Revoke(id)
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := db.Metrics.Reader.Do(t.Context(), func(tx *sqlitex.Tx) error {
		return tx.QueryRow("SELECT (SELECT count(*) FROM host_presence) + (SELECT count(*) FROM hub_events)").Scan(&rows)
	}); err != nil {
		t.Fatal(err)
	}
	if id == "" || rows != 0 {
		t.Errorf("host %q left %d metric rows", id, rows)
	}
}

func TestFR_AGENT_02_E1_04_ARolledBackEnrollmentLeavesTheSecretOfTheNextOne(t *testing.T) {
	s, _, _ := enrollable(t)
	const secret = "hwa_TESTTEST"
	s.remember(digest(secret), "hst_rolled_back")
	s.remember(digest(secret), "hst_committed")
	s.Revoke("hst_rolled_back")
	if id, ok := s.Host(secret); !ok || id != "hst_committed" || !s.alive("hst_committed") || s.alive("hst_rolled_back") {
		t.Fatal("the rollback took the secret of the other host: ", id, ok)
	}
	s.Revoke("hst_committed")
	if _, ok := s.Host(secret); ok || s.alive("hst_committed") {
		t.Fatal("a deleted host keeps its secret")
	}
}

func TestFR_AGENT_02_E1_08_APushDuringTheCommitDoesNotForgetTheHost(t *testing.T) {
	s, db, _ := enrollable(t)
	host := storeconfig.Host{ID: "hst_01TESTTESTTESTTESTTESTTEST", SecretHash: digest("hwa_TESTTEST"), Name: "app", GroupID: storeconfig.Ungrouped, TokenID: "tok_00000000000000000000000001", Facts: storeconfig.Facts{Cores: 1}}
	inserted, enrolled := make(chan struct{}), make(chan error, 1)
	go func() {
		enrolled <- db.Hostwatch.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
			s.remember(host.SecretHash, host.ID)
			err := storeconfig.InsertHost(t.Context(), tx, host, 1)
			close(inserted)
			time.Sleep(50 * time.Millisecond)
			return err
		})
	}()
	<-inserted
	_, pushErr := s.Push(t.Context(), host.ID, "192.0.2.1", testkit.Epoch, &proto.PushRequest{SentAt: testkit.Epoch, Host: proto.HostInfo{Hostname: "app", Cores: 1}})
	if err := <-enrolled; err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Host("hwa_TESTTEST"); !ok || pushErr != nil {
		t.Fatal("the hub has the host but refuses its secret: ", pushErr)
	}
}
