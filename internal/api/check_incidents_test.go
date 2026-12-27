package api

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/18cygnus/hostwatch/internal/alert"
	uptime "github.com/18cygnus/hostwatch/internal/check"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/ids"
	"github.com/18cygnus/hostwatch/internal/ingest"
	"github.com/18cygnus/hostwatch/internal/netguard"
	"github.com/18cygnus/hostwatch/internal/proto"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func TestFR_ALERT_04_FR_CHECK_10_FR_INC_08_ADeadCheckOpensAnIncidentAfterTwoCyclesAndEveryWayOutClosesIt(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: dir, Readers: 2})
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		ctx, stop := context.WithCancel(t.Context())
		var dead atomic.Bool
		dead.Store(true)
		c, timers, log, publish := clock.Real{}, clock.RealTimers(), slog.New(slog.DiscardHandler), func(string, any) {}
		engine := alert.New(db, c, timers, publish, log)
		scheduler := uptime.NewScheduler(ctx, uptime.Options{DB: db, Clock: c, Timers: timers, Publish: publish, Log: log, Slots: 16, Judge: engine,
			Probe: func(context.Context, uptime.Spec) uptime.Result {
				if dead.Load() {
					return uptime.Result{Error: uptime.Refused}
				}
				return uptime.Result{OK: true, LatencyMS: intp(1)}
			}})
		handlers := CheckHandlers(db, scheduler, netguard.New(func() bool { return false }), publish, engine, c, log)
		go engine.Run(ctx)
		go scheduler.Run(ctx)
		defer synctest.Wait()
		defer stop()
		call := func(operation, id, body string) (made struct{ ID string }) {
			t.Helper()
			r := httptest.NewRequest("POST", "/", strings.NewReader(body))
			r.SetPathValue("check_id", id)
			rec := httptest.NewRecorder()
			handlers[operation].ServeHTTP(rec, r)
			if rec.Code >= 300 {
				t.Fatal(operation, body, rec.Code, rec.Body)
			}
			json.Unmarshal(rec.Body.Bytes(), &made)
			return made
		}
		expect := func(after time.Duration, want ...string) {
			t.Helper()
			checkIncidents(t, db, after, want...)
		}
		time.Sleep(time.Second)
		id := call("createCheck", "", `{"name":"web","type":"tcp","target":"203.0.113.5:80","interval_seconds":30,"retries":0}`).ID
		expect(10 * time.Second)
		expect(30*time.Second, "open")
		dead.Store(false)
		expect(30*time.Second, "open")
		expect(30*time.Second, "recovered")
		dead.Store(true)
		expect(60*time.Second, "recovered", "open")
		call("updateCheck", id, `{"paused":true}`)
		expect(0, "recovered", "check_paused")
		call("updateCheck", id, `{"paused":false}`)
		expect(10*time.Second, "recovered", "check_paused")
		expect(50*time.Second, "recovered", "check_paused", "open")
		call("updateCheck", id, `{"target":"203.0.113.6:80"}`)
		dead.Store(false)
		expect(40*time.Second, "recovered", "check_paused", "recovered")
		call("updateCheck", id, `{"target":"203.0.113.7:80"}`)
		dead.Store(true)
		expect(10*time.Second, "recovered", "check_paused", "recovered")
		expect(30*time.Second, "recovered", "check_paused", "recovered", "open")
		call("deleteCheck", id, "")
		expect(time.Minute, "recovered", "check_paused", "recovered", "check_deleted")
		var history string
		if err := db.Metrics.Reader.Do(t.Context(), func(tx *sqlitex.Tx) error {
			return tx.QueryRow("SELECT group_concat(text, '; ' ORDER BY id) FROM hub_events WHERE incident_id IS NOT NULL").Scan(&history)
		}); err != nil || history != "web is failing: the connection was refused; web recovered; web is failing: the connection was refused; "+
			"Resolved: web is failing; web is failing; Resolved: web is failing; web is failing: the connection was refused; Resolved: web is failing" {
			t.Fatal("events", history, err)
		}
	})
}

func checkIncidents(t *testing.T, db *sqlitex.DB, after time.Duration, want ...string) {
	t.Helper()
	time.Sleep(after)
	synctest.Wait()
	var got []string
	if err := db.Hostwatch.Reader.Do(t.Context(), func(tx *sqlitex.Tx) error {
		rows, err := tx.Query("SELECT coalesce(resolve_reason, status) FROM incidents WHERE rule_kind = 'check_failing' ORDER BY opened_at")
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				return err
			}
			got = append(got, line)
		}
		return rows.Err()
	}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("incidents %q, want %q", got, want)
	}
}

func TestFR_ALERT_04_FR_CHECK_01_ThePingCheckMadeByEnrollmentOpensAtItsSecondFailure(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: dir, Readers: 2})
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		ctx, stop := context.WithCancel(t.Context())
		c, timers, log, publish := clock.Real{}, clock.RealTimers(), slog.New(slog.DiscardHandler), func(string, any) {}
		engine := alert.New(db, c, timers, publish, log)
		scheduler := uptime.NewScheduler(ctx, uptime.Options{DB: db, Clock: c, Timers: timers, Publish: publish, Log: log, Slots: 16, Judge: engine,
			Probe: func(context.Context, uptime.Spec) uptime.Result { return uptime.Result{Error: uptime.Timeout} }})
		service, err := ingest.New(ctx, db, c, log)
		if err != nil {
			t.Fatal(err)
		}
		service.Alerts = engine
		secret, hash := ingest.NewSecret("hwe_")
		if err := db.Hostwatch.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
			_, err := tx.Exec("INSERT INTO enrollment_tokens (id, token_hash, token_prefix, auto_ping, expires_at) VALUES (?, ?, ?, 1, ?)",
				ids.New(ids.Token, c.Now()), hash, secret[:8], c.Now().Unix()+3600)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		go engine.Run(ctx)
		go scheduler.Run(ctx)
		defer synctest.Wait()
		defer stop()
		time.Sleep(time.Second)
		if _, err := service.Enroll(t.Context(), secret, "198.51.100.7",
			&proto.EnrollRequest{Host: proto.HostInfo{Hostname: "app", Arch: "arm64", Cores: 4, Addresses: []string{"203.0.113.17"}}}); err != nil {
			t.Fatal(err)
		}
		checkIncidents(t, db, 10*time.Second)
		checkIncidents(t, db, time.Minute, "open")
	})
}

func TestFR_ALERT_16_FR_CHECK_10_AnEvaluationThatReadTheCheckBeforeAPauseANewTargetOrADeleteOpensNothing(t *testing.T) {
	for name, change := range map[string]struct{ operation, body string }{
		"pause":      {"updateCheck", `{"paused":true}`},
		"new target": {"updateCheck", `{"target":"203.0.113.6:80"}`},
		"delete":     {"deleteCheck", ""},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			synctest.Test(t, func(t *testing.T) {
				db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: dir, Readers: 2})
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				var logged bytes.Buffer
				c, timers, publish := clock.Real{}, clock.RealTimers(), func(string, any) {}
				log := slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelError}))
				engine := alert.New(db, c, timers, publish, log)
				scheduler := uptime.NewScheduler(t.Context(), uptime.Options{DB: db, Clock: c, Timers: timers, Publish: publish, Log: log})
				handlers := CheckHandlers(db, scheduler, netguard.New(func() bool { return false }), publish, engine, c, log)
				call := func(operation, id, body string) (made struct{ ID string }) {
					r := httptest.NewRequest("POST", "/", strings.NewReader(body))
					r.SetPathValue("check_id", id)
					rec := httptest.NewRecorder()
					handlers[operation].ServeHTTP(rec, r)
					if rec.Code >= 300 {
						t.Error(operation, body, rec.Code, rec.Body)
					}
					json.Unmarshal(rec.Body.Bytes(), &made)
					return made
				}
				evaluate := func() {
					if err := engine.Evaluate(t.Context(), true); err != nil {
						t.Error(err)
					}
				}
				id := call("createCheck", "", `{"name":"web","type":"tcp","target":"203.0.113.5:80"}`).ID
				evaluate()
				if err := db.Metrics.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
					_, err := tx.Exec("INSERT INTO check_state (check_id, state, state_since, consecutive_failures, last_result_at) VALUES (?, 'crit', 1, 2, 1)", id)
					return err
				}); err != nil {
					t.Fatal(err)
				}
				release := make(chan struct{})
				var all sync.WaitGroup
				for _, queued := range []func(){
					func() { db.Hostwatch.Writer.Do(t.Context(), func(*sqlitex.Tx) error { <-release; return nil }) },
					func() { call(change.operation, id, change.body) },
					evaluate,
				} {
					all.Go(queued)
					synctest.Wait()
				}
				close(release)
				all.Wait()
				checkIncidents(t, db, 0)
				if logged.Len() > 0 {
					t.Error(logged.String())
				}
			})
		})
	}
}
