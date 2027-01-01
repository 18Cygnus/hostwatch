package hub

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"testing/fstest"
	"time"

	storemetrics "github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/migrations"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func withUpgrade(t *testing.T) fs.FS {
	t.Helper()
	out := fstest.MapFS{"hostwatch/0003_test.sql": {Data: []byte("CREATE TABLE upgraded (n INTEGER) STRICT;\n")}}
	released, err := fs.Glob(migrations.FS, "*/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range released {
		data, err := fs.ReadFile(migrations.FS, name)
		if err != nil {
			t.Fatal(err)
		}
		out[name] = &fstest.MapFile{Data: data}
	}
	return out
}

func alpha2(t *testing.T) fs.FS {
	t.Helper()
	out := fstest.MapFS{}
	for _, name := range []string{"hostwatch/0001_init.sql", "hostwatch/0002_disk_alerts_off.sql", "metrics/0001_init.sql"} {
		data, err := fs.ReadFile(migrations.FS, name)
		if err != nil {
			t.Fatal(err)
		}
		out[name] = &fstest.MapFile{Data: data}
	}
	return out
}

func configured(t *testing.T, data string, from ...fs.FS) {
	t.Helper()
	o := sqlitex.Options{Dir: data}
	if len(from) > 0 {
		o.Migrations = from[0]
	}
	db, err := sqlitex.Open(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Hostwatch.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
		_, err := tx.Exec("UPDATE hub_settings SET setup_completed_at = 1")
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestFR_BACKUP_07_1_B6_TheHubBacksItselfUpBeforeItMigrates(t *testing.T) {
	o, _ := options(t)
	configured(t, o.Config.DataDir)
	o.migrations = withUpgrade(t)
	h := boot(t, o, wireHTTP)
	await(t, h.url+"/healthz", 200)
	h.stop()
	if err := h.wait(t); err != nil {
		t.Fatal(err)
	}
	db, err := sqlitex.Open(context.Background(), sqlitex.Options{Dir: o.Config.DataDir, Migrations: o.migrations})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var got string
	if err := db.Hostwatch.Reader.Do(t.Context(), func(tx *sqlitex.Tx) error {
		return tx.QueryRow(`SELECT (SELECT group_concat(trigger || ' ' || status || ' ' || schema_version) FROM backup_runs)
			|| ', schema ' || (SELECT max(version) FROM schema_migrations)`).Scan(&got)
	}); err != nil || got != "pre_upgrade ok 2, schema 3" {
		t.Fatal(got, err)
	}
}

func TestFR_BACKUP_07_2_TheHubStopsAndSaysWhatToDoWhenItCannotBackUp(t *testing.T) {
	o, _ := options(t)
	configured(t, o.Config.DataDir)
	folder := filepath.Join(o.Config.DataDir, "backups")
	if err := os.WriteFile(folder, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	o.migrations = withUpgrade(t)
	err := boot(t, o, wireHTTP).wait(t)
	if err == nil {
		t.Fatal("the hub started")
	}
	for _, part := range []string{"hostwatch.db: pre-upgrade backup, no migration applied", "folder_missing", folder, "run the version you had before"} {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("no %q in %v", part, err)
		}
	}
	configured(t, o.Config.DataDir)
}

func TestFR_BACKUP_07_1_ARY100_AnUpgradeFromAlpha2IsBackedUpThoughOnlyMetricsChange(t *testing.T) {
	o, _ := options(t)
	configured(t, o.Config.DataDir, alpha2(t))
	h := boot(t, o, wireHTTP)
	await(t, h.url+"/healthz", 200)
	h.stop()
	if err := h.wait(t); err != nil {
		t.Fatal(err)
	}
	db, err := sqlitex.Open(context.Background(), sqlitex.Options{Dir: o.Config.DataDir})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var got string
	if err := db.Hostwatch.Reader.Do(t.Context(), func(tx *sqlitex.Tx) error {
		return tx.QueryRow(`SELECT (SELECT group_concat(trigger || ' ' || status || ' ' || schema_version) FROM backup_runs)
			|| ', metrics ' || (SELECT max(version) FROM metrics.schema_migrations)`).Scan(&got)
	}); err != nil || got != "pre_upgrade ok 2, metrics 4" {
		t.Fatal(got, err)
	}
}

func TestFR_BACKUP_07_2_ARY100_AFailedBackupDoesNotStopAChangeOnlyInMetrics(t *testing.T) {
	o, logs := options(t)
	old := slog.Default()
	t.Cleanup(func() { slog.SetDefault(old) })
	slog.SetDefault(o.Log)
	configured(t, o.Config.DataDir, alpha2(t))
	if err := os.WriteFile(filepath.Join(o.Config.DataDir, "backups"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	h := boot(t, o, wireHTTP)
	await(t, h.url+"/healthz", 200)
	h.stop()
	if err := h.wait(t); err != nil {
		t.Fatal(err)
	}
	said := logs.String()
	if strings.Count(said, "upgraded without it") != 1 || !strings.Contains(said, "folder_missing") || strings.Contains(said, "the version you had before") {
		t.Fatal(said)
	}
}

func TestFR_BACKUP_02_AFolderThatHangsDoesNotKeepTheHubFromStarting(t *testing.T) {
	o, _ := options(t)
	configured(t, o.Config.DataDir)
	db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: o.Config.DataDir})
	if err != nil {
		t.Fatal(err)
	}
	err = db.Hostwatch.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
		_, err := tx.Exec(`INSERT INTO backup_runs (id, trigger, status, app_version, schema_version, local_path)
			VALUES ('bkp_00000000000000000000000000', 'scheduled', 'running', 'dev', 1, 'backups/hung')`)
		return err
	})
	hung := filepath.Join(o.Config.DataDir, "backups", "hung")
	if err := errors.Join(err, db.Close(), os.Mkdir(filepath.Dir(hung), 0o700), syscall.Mkfifo(hung, 0o600)); err != nil {
		t.Fatal(err)
	}
	h := boot(t, o, wireHTTP)
	await(t, h.url+"/healthz", 200)
	release, err := os.OpenFile(hung, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	release.Close()
	h.stop()
	if err := h.wait(t); err != nil {
		t.Fatal(err)
	}
}

func TestFR_BACKUP_07_ARY110_AnAlpha3HubIsBackedUpAndKeepsItsEventsThroughTheNewKinds(t *testing.T) {
	alpha3 := fstest.MapFS{}
	for _, name := range []string{"hostwatch/0001_init.sql", "metrics/0001_init.sql", "metrics/0002_cert_not_after.sql", "metrics/0003_disk_free.sql"} {
		data, err := fs.ReadFile(migrations.FS, name)
		if err != nil {
			t.Fatal(err)
		}
		alpha3[name] = &fstest.MapFile{Data: data}
	}
	o, _ := options(t)
	configured(t, o.Config.DataDir, alpha3)
	old, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: o.Config.DataDir, Migrations: alpha3})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	if err := old.Metrics.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
		_, err := tx.Exec("INSERT INTO hub_events (id, ts, kind, level, host_id, text) VALUES (7, ?1, 'host_offline', 'crit', 'hst_old', 'a stopped reporting'), (9, ?1 + 1, 'incident_resolved', 'ok', NULL, 'Resolved: b')", now)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	h := boot(t, o, wireHTTP)
	await(t, h.url+"/healthz", 200)
	h.stop()
	if err := h.wait(t); err != nil {
		t.Fatal(err)
	}
	db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: o.Config.DataDir})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Metrics.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
		return storemetrics.HubEvent(t.Context(), tx, "hub_offline", "warn", "The hub lost its internet connection", now+2)
	}); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := db.Hostwatch.Reader.Do(t.Context(), func(tx *sqlitex.Tx) error {
		return tx.QueryRow(`SELECT (SELECT group_concat(trigger || ' ' || status) FROM backup_runs)
			|| ' | ' || (SELECT group_concat(id || ' ' || kind || ' ' || level || ' ' || coalesce(host_id, '-') || ' ' || text, '; ') FROM metrics.hub_events)
			|| ' | ' || (SELECT group_concat(name, ' ') FROM (SELECT name FROM metrics.sqlite_schema WHERE type = 'index' AND tbl_name = 'hub_events' ORDER BY name))`).Scan(&got)
	}); err != nil {
		t.Fatal(err)
	}
	want := "pre_upgrade ok | 7 host_offline crit hst_old a stopped reporting; 9 incident_resolved ok - Resolved: b; 10 hub_offline warn - The hub lost its internet connection | idx_hub_events_host idx_hub_events_ts"
	if got != want {
		t.Fatalf("after the upgrade:\n%s\nwant\n%s", got, want)
	}
}
