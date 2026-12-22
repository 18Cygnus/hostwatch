package hub

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/netip"
	"os"
	osexec "os/exec"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/auth"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/config"
	"github.com/18cygnus/hostwatch/internal/ids"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const (
	childDir  = "HW_HUB_CHILD_DIR"
	testToken = "hwe_TESTTESTTESTTESTTESTTESTTESTTESTTESTTESTTES"
)

func TestMain(m *testing.M) {
	if dir := os.Getenv(childDir); dir != "" {
		err := Run(context.Background(), Options{
			Config: config.Hub{Listen: "127.0.0.1:0", DataDir: dir, ConfigDir: dir + "-config", DBReaders: 2},
			Log:    slog.New(slog.DiscardHandler),
			Listening: func(l net.Listener) {
				fmt.Println(l.Addr())
			},
		})
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

func seedToken(t *testing.T, dir string) {
	t.Helper()
	db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sum := sha256.Sum256([]byte(testToken))
	err = db.Hostwatch.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
		_, err := tx.Exec(`INSERT INTO enrollment_tokens (id, token_hash, token_prefix, expires_at) VALUES (?, ?, ?, unixepoch() + 3600)`,
			"tok_01JFDTESTTESTTESTTESTTEST1", hex.EncodeToString(sum[:]), testToken[:8])
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func startHub(t *testing.T, dir string) (string, func()) {
	t.Helper()
	cmd := osexec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), childDir+"="+dir)
	cmd.Stderr = os.Stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	kill := func() {
		cmd.Process.Kill()
		cmd.Wait()
	}
	t.Cleanup(kill)
	var address string
	if _, err := fmt.Fscanln(out, &address); err != nil {
		t.Fatalf("the hub did not start: %v", err)
	}
	url := "http://" + address
	await(t, url+"/healthz", http.StatusOK)
	return url, kill
}

func call(t *testing.T, url, bearer string, body map[string]any) (int, map[string]any) {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest("POST", url, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	answer := map[string]any{}
	if err := json.Unmarshal(raw, &answer); err != nil {
		t.Fatalf("%d %s", res.StatusCode, raw)
	}
	return res.StatusCode, answer
}

func pushOf(at time.Time, samples int) map[string]any {
	list := []map[string]any{}
	for i := range samples {
		list = append(list, map[string]any{"ts": at.Add(-time.Duration(i) * time.Second).UTC().Format(time.RFC3339), "cpu_pct": 1})
	}
	return map[string]any{
		"protocol_version": 1, "agent_version": "0.1.0", "sent_at": time.Now().UTC().Format(time.RFC3339Nano), "interval_seconds": 15,
		"host": map[string]any{"hostname": "app", "cores": 1, "ram_total_bytes": 1}, "samples": list,
	}
}

func TestAC_AGENT_37_FR_METRIC_02_H2_04_AcknowledgedSamplesSurviveSIGKILL(t *testing.T) {
	dir := t.TempDir()
	seedToken(t, dir)
	url, kill := startHub(t, dir)
	status, enrolled := call(t, url+"/agent/v1/enroll", testToken, map[string]any{
		"protocol_version": 1, "agent_version": "0.1.0", "host": map[string]any{"hostname": "app", "cores": 1, "ram_total_bytes": 1},
	})
	if status != http.StatusCreated {
		t.Fatalf("%d %v", status, enrolled)
	}
	secret := enrolled["agent_secret"].(string)
	start := time.Now().Add(-time.Hour).Truncate(time.Second)
	for round := range 100 {
		status, answer := call(t, url+"/agent/v1/push", secret, pushOf(start.Add(time.Duration(round*3)*time.Second), 3))
		if status != http.StatusOK || answer["accepted"] != 3.0 {
			t.Fatalf("round %d: %d %v", round, status, answer)
		}
		kill()
		url, kill = startHub(t, dir)
	}
	kill()
	db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var stored int
	err = db.Metrics.Reader.Do(t.Context(), func(tx *sqlitex.Tx) error {
		return tx.QueryRow("SELECT count(*) FROM host_samples").Scan(&stored)
	})
	if err != nil || stored != 300 {
		t.Fatalf("stored %d of 300 acknowledged samples: %v", stored, err)
	}
}

func TestFR_AGENT_02_TheWiredHubServesAgentRoutesAndKeepsOthersClosed(t *testing.T) {
	o, logs := options(t)
	seedToken(t, o.Config.DataDir)
	r := boot(t, o, wireHTTP)
	await(t, r.url+"/healthz", http.StatusOK)
	status, enrolled := call(t, r.url+"/agent/v1/enroll", testToken, map[string]any{
		"protocol_version": 1, "agent_version": "0.1.0", "host": map[string]any{"hostname": "app", "cores": 1, "ram_total_bytes": 1},
	})
	if status != http.StatusCreated {
		t.Fatalf("%d %v", status, enrolled)
	}
	if status, answer := call(t, r.url+"/agent/v1/push", enrolled["agent_secret"].(string), pushOf(time.Now(), 1)); status != http.StatusOK || answer["accepted"] != 1.0 {
		t.Fatalf("%d %v", status, answer)
	}
	if status, answer := call(t, r.url+"/agent/v1/push", "hwa_TESTTESTTESTunknown", pushOf(time.Now(), 1)); status != http.StatusUnauthorized || answer["code"] != "invalid_credentials" {
		t.Fatalf("%d %v", status, answer)
	}
	r.stop()
	if err := r.wait(t); err != nil {
		t.Fatal(err)
	}
	if out := logs.String(); strings.Contains(out, "hwa_") || strings.Contains(out, "hwe_") {
		t.Fatalf("a credential reached the log: %s", out)
	}
}

func TestAC_AGENT_06_FR_AUTH_08_AgentAndUserCredentialsDoNotCross(t *testing.T) {
	o, _ := options(t)
	seedToken(t, o.Config.DataDir)
	r := boot(t, o, func(ctx context.Context, db *sqlitex.DB, o Options) (http.Handler, error) {
		hash, err := auth.New(db.Hostwatch, clock.Real{}, o.Log, nil).HashPassword(ctx, "correct horse battery")
		if err != nil {
			return nil, err
		}
		now := clock.Real{}.Now()
		err = db.Hostwatch.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
			return storeconfig.InsertUser(ctx, tx, storeconfig.User{ID: ids.New(ids.User, now), Email: "ada@example.test",
				DisplayName: "Ada", Role: "admin", PasswordHash: hash, CreatedVia: "cli", CreatedAt: now})
		})
		if err != nil {
			return nil, err
		}
		return wireHTTP(ctx, db, o)
	})
	await(t, r.url+"/healthz", http.StatusOK)

	jar, _ := cookiejar.New(nil)
	browser, bare := &http.Client{Jar: jar}, &http.Client{}
	send := func(client *http.Client, method, path, body string, header map[string]string) (int, map[string]any) {
		t.Helper()
		req, err := http.NewRequest(method, r.url+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", r.url)
		for k, v := range header {
			req.Header.Set(k, v)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		out := map[string]any{}
		data, _ := io.ReadAll(res.Body)
		json.Unmarshal(data, &out)
		return res.StatusCode, out
	}
	bearer := func(secret string) map[string]string { return map[string]string{"Authorization": "Bearer " + secret} }

	status, enrolled := call(t, r.url+"/agent/v1/enroll", testToken, map[string]any{
		"protocol_version": 1, "agent_version": "0.1.0", "host": map[string]any{"hostname": "app", "cores": 1, "ram_total_bytes": 1},
	})
	if status != http.StatusCreated {
		t.Fatal(status, enrolled)
	}
	secret := enrolled["agent_secret"].(string)
	status, login := send(browser, "POST", "/api/v1/auth/login", `{"email":"ada@example.test","password":"correct horse battery"}`, nil)
	if status != http.StatusOK {
		t.Fatal(status, login)
	}
	session := map[string]string{"X-CSRF-Token": login["csrf_token"].(string)}
	users := map[string]func() (*http.Client, map[string]string){"session": func() (*http.Client, map[string]string) { return browser, session }}
	for _, scope := range []string{"read", "write"} {
		status, made := send(browser, "POST", "/api/v1/me/tokens", `{"name":"`+scope+`","scope":"`+scope+`"}`, session)
		if status != http.StatusCreated {
			t.Fatal(status, made)
		}
		users[scope+" token"] = func() (*http.Client, map[string]string) { return bare, bearer(made["secret"].(string)) }
	}

	for name, credential := range map[string]string{"agent secret": secret, "enrollment token": testToken} {
		for _, route := range [][2]string{
			{"GET", "/api/v1/me"}, {"PATCH", "/api/v1/me"}, {"GET", "/api/v1/me/sessions"},
			{"GET", "/api/v1/me/tokens"}, {"POST", "/api/v1/me/tokens"}, {"POST", "/api/v1/auth/logout"},
		} {
			if status, got := send(bare, route[0], route[1], "{}", bearer(credential)); status != http.StatusUnauthorized || got["code"] != "unauthenticated" {
				t.Errorf("%s on %v: %d %v", name, route, status, got)
			}
		}
	}
	for name, user := range users {
		client, header := user()
		if status, got := send(client, "GET", "/api/v1/me", "", header); status != http.StatusOK {
			t.Errorf("%s on /api/v1/me: %d %v", name, status, got)
		}
		for _, path := range []string{"/agent/v1/push", "/agent/v1/enroll"} {
			if status, got := send(client, "POST", path, "{}", header); status != http.StatusUnauthorized || got["code"] != "invalid_credentials" {
				t.Errorf("%s on %s: %d %v", name, path, status, got)
			}
		}
	}
	if status, got := call(t, r.url+"/agent/v1/push", secret, pushOf(time.Now(), 1)); status != http.StatusOK {
		t.Fatal(status, got)
	}
}

func TestFR_AUTH_09_1_AnEnrollmentFloodDoesNotHideAFailedLogin(t *testing.T) {
	o, _ := options(t)
	o.Config.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}
	var db *sqlitex.DB
	r := boot(t, o, func(ctx context.Context, opened *sqlitex.DB, o Options) (http.Handler, error) {
		db = opened
		return wireHTTP(ctx, opened, o)
	})
	await(t, r.url+"/healthz", http.StatusOK)
	send := func(path, ip, body string) int {
		t.Helper()
		req, err := http.NewRequest("POST", r.url+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", r.url)
		req.Header.Set("X-Forwarded-For", ip)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	for i := range 150 {
		if status := send("/agent/v1/enroll", fmt.Sprintf("2001:db8:%x::1", i), "{}"); status != http.StatusUnauthorized {
			t.Fatal(status)
		}
	}
	if status := send("/api/v1/auth/login", "203.0.113.5", `{"email":"ada@example.test","password":"wrong password here"}`); status != http.StatusUnauthorized {
		t.Fatal(status)
	}
	var enrollments, logins int
	err := db.Hostwatch.Reader.Do(t.Context(), func(tx *sqlitex.Tx) error {
		return tx.QueryRow(`SELECT count(*) FILTER (WHERE action = 'host.enroll_failed'), count(*) FILTER (WHERE action = 'user.login_failed') FROM audit_events`).Scan(&enrollments, &logins)
	})
	if err != nil || enrollments < 100 || enrollments > 101 || logins != 1 {
		t.Fatalf("enroll_failed %d, login_failed %d: %v", enrollments, logins, err)
	}
}
