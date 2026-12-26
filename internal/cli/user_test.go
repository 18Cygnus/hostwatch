package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"testing/fstest"
	"time"
	"unsafe"

	"github.com/18cygnus/hostwatch/internal/store/migrations"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const (
	adminPw = "correct horse battery"
	nextPw  = "a brand new passphrase"
)

type stopped struct{ config, data string }

func setUpHub(t *testing.T) stopped {
	t.Helper()
	clearKeyEnv(t)
	s := stopped{t.TempDir(), t.TempDir()}
	hub := startChildHub(t, s.config, s.data)
	if status, _, err := hub.post("/api/v1/setup/bootstrap", bootstrapBody(hub.code)); status != 201 {
		t.Fatal(status, err)
	}
	hub.kill(t)
	return s
}

func newHubFolder(t *testing.T) stopped {
	t.Helper()
	clearKeyEnv(t)
	s := stopped{t.TempDir(), t.TempDir()}
	startChildHub(t, s.config, s.data).kill(t)
	return s
}

func (s stopped) command(args ...string) *exec.Cmd {
	cmd := exec.Command(os.Args[0])
	all := append(args, "--config-dir", s.config, "--data-dir", s.data)
	cmd.Env = append(os.Environ(), childArgs+"="+strings.Join(all, "\n"))
	return cmd
}

func (s stopped) run(t *testing.T, stdin string, args ...string) (int, string, string) {
	t.Helper()
	cmd := s.command(args...)
	var out, errb bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(stdin), &out, &errb
	if err := cmd.Run(); err != nil && cmd.ProcessState == nil {
		t.Fatal(err)
	}
	return cmd.ProcessState.ExitCode(), out.String(), errb.String()
}

func createAdminArgs(email string) []string {
	return []string{"user", "create-admin", "--email", email, "--name", "Grace"}
}

func resetArgs(email string) []string {
	return []string{"user", "reset-password", "--email", email}
}

func (s stopped) everything(t *testing.T) string {
	t.Helper()
	return column(t, s.data, `SELECT coalesce((SELECT group_concat(email || role || password_hash || coalesce(disabled_at, ''), ';') FROM users), '') ||
		'|' || (SELECT count(*) FROM sessions WHERE revoked_at IS NULL) || '|' || (SELECT count(*) FROM audit_events) ||
		'|' || coalesce(public_url, '') || coalesce(setup_completed_at, '') FROM hub_settings`)
}

type browser struct {
	origin, cookie, csrf string
}

func (h childHub) signIn(t *testing.T, email, pw string) (int, browser) {
	t.Helper()
	body := fmt.Sprintf(`{"email":%q,"password":%q}`, email, pw)
	status, header, answer := h.send(t, "POST", "/api/v1/auth/login", body, browser{origin: h.url})
	b := browser{origin: h.url, cookie: header.Get("Set-Cookie")}
	b.cookie, _, _ = strings.Cut(b.cookie, ";")
	b.csrf, _ = answer["csrf_token"].(string)
	return status, b
}

func (h childHub) send(t *testing.T, method, path, body string, as browser) (int, http.Header, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(method, h.url+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{"Content-Type": "application/json", "Origin": as.origin, "Cookie": as.cookie, "X-CSRF-Token": as.csrf} {
		if value != "" {
			req.Header.Set(name, value)
		}
	}
	res, err := (&http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var answer map[string]any
	data, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &answer); err != nil {
			t.Fatal(string(data), err)
		}
	}
	return res.StatusCode, res.Header, answer
}

func noPassword(t *testing.T, texts ...string) {
	t.Helper()
	for _, text := range texts {
		for _, secret := range []string{adminPw, nextPw, "argon2"} {
			if strings.Contains(text, secret) {
				t.Error("a password or its hash is shown: ", text)
			}
		}
	}
}

func TestFR_BACKUP_07_1_ARY100_ACommandBeforeTheFirstStartOfANewVersionBacksUpToo(t *testing.T) {
	s := setUpHub(t)
	for _, name := range []string{"metrics.db", "metrics.db-wal", "metrics.db-shm"} {
		if err := os.Remove(filepath.Join(s.data, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
	}
	released := fstest.MapFS{}
	for _, pattern := range []string{"hostwatch/*.sql", "metrics/0001_*.sql"} {
		names, err := fs.Glob(migrations.FS, pattern)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range names {
			data, err := fs.ReadFile(migrations.FS, name)
			if err != nil {
				t.Fatal(err)
			}
			released[name] = &fstest.MapFile{Data: data}
		}
	}
	db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: s.data, Migrations: released})
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	const made = "SELECT coalesce(group_concat(trigger || ' ' || status), '') FROM backup_runs"
	for range 2 {
		if code, out, errb := s.run(t, nextPw+"\n", resetArgs("ada@example.test")...); code != 0 {
			t.Fatal(code, out, errb)
		}
		if got := column(t, s.data, made); got != "pre_upgrade ok" {
			t.Fatal(got)
		}
	}
}

func TestFR_USER_05_1_3_CreateAdminOnAStoppedHub(t *testing.T) {
	s := setUpHub(t)
	code, out, errb := s.run(t, nextPw+"\n", createAdminArgs(" Grace@Example.test ")...)
	if code != 0 || !strings.Contains(out, "grace@example.test") || !strings.Contains(out, "https://hub.example.test") {
		t.Fatalf("exit %d %q %q", code, out, errb)
	}
	audit := column(t, s.data, "SELECT actor_label || ' ' || coalesce(actor_user_id, '-') || ' ' || target_type || meta_json FROM audit_events WHERE action = 'cli.user_create_admin'")
	if audit != "cli - user{}" {
		t.Fatal(audit)
	}
	if got := column(t, s.data, "SELECT role || created_via || public_url FROM users, hub_settings WHERE email = 'grace@example.test'"); got != "admincli"+"https://hub.example.test" {
		t.Fatal(got)
	}
	noPassword(t, out, errb, column(t, s.data, "SELECT group_concat(meta_json || actor_label) FROM audit_events"))
	hub := startChildHub(t, s.config, s.data)
	if status, _ := hub.signIn(t, "grace@example.test", nextPw); status != 200 {
		t.Fatal(status)
	}
	hub.kill(t)
	noPassword(t, hub.log.String())
}

func TestFR_USER_05_AHubWithoutAUserIsSetUpByTheFirstAdmin(t *testing.T) {
	s := newHubFolder(t)
	code, out, errb := s.run(t, adminPw, createAdminArgs("grace@example.test")...)
	if code != 1 || !strings.Contains(errb, "--public-url") {
		t.Fatalf("exit %d %q %q", code, out, errb)
	}
	code, _, errb = s.run(t, adminPw, append(createAdminArgs("grace@example.test"), "--public-url", "https://hub.example.test/path")...)
	if code != 78 || !strings.Contains(errb, "public_url") {
		t.Fatalf("exit %d %q", code, errb)
	}
	if got := column(t, s.data, "SELECT count(*) || coalesce(max(public_url), '') FROM hub_settings LEFT JOIN users"); got != "1" {
		t.Fatal("something was written: ", got)
	}
	code, out, errb = s.run(t, adminPw, append(createAdminArgs("grace@example.test"), "--public-url", "https://Hub.example.test/")...)
	if code != 0 {
		t.Fatalf("exit %d %q %q", code, out, errb)
	}
	if strings.Count(out, "\n") != 2 || !strings.Contains(out, "hw master-key show") || !strings.Contains(out, "time zone, now UTC") {
		t.Errorf("the setup page was skipped and the command does not say what it would have: %q", out)
	}
	if got := column(t, s.data, "SELECT public_url || (setup_completed_at > 0) || coalesce(setup_code_hash, 'none') FROM hub_settings"); got != "https://hub.example.test1none" {
		t.Fatal(got)
	}
	inDatabase(t, s.data, func(tx *sqlitex.Tx) error {
		_, err := tx.Exec("UPDATE hub_settings SET setup_completed_at = 1")
		return err
	})
	code, out, errb = s.run(t, nextPw, append(createAdminArgs("lin@example.test"), "--public-url", "https://other.example.test")...)
	if code != 0 || !strings.Contains(out, "https://hub.example.test") {
		t.Fatalf("the saved public URL stays: exit %d %q %q", code, out, errb)
	}
	if strings.Count(out, "\n") != 1 {
		t.Errorf("the hub was set up already: %q", out)
	}
	if got := column(t, s.data, "SELECT public_url || ' ' || setup_completed_at FROM hub_settings"); got != "https://hub.example.test 1" {
		t.Fatal("a second admin changed the setup: ", got)
	}
	hub := startChildHub(t, s.config, s.data)
	if hub.code != "" {
		t.Error("the hub still prints a setup code")
	}
	status, header, _ := hub.send(t, "POST", "/api/v1/auth/login", `{"email":"grace@example.test","password":"`+adminPw+`"}`, browser{origin: hub.url})
	if status != 200 || !strings.Contains(header.Get("Set-Cookie"), "__Host-hw_session=") || !strings.Contains(header.Get("Set-Cookie"), "Secure") {
		t.Fatal(status, header)
	}
	hub.kill(t)
}

func TestFR_ALERT_06_ARY90_TheFirstAdminFromTheCommandLineSetsTheWakeInterval(t *testing.T) {
	s := newHubFolder(t)
	const rules = "SELECT group_concat(DISTINCT urgency || ' ' || remind_every_seconds) FROM (SELECT * FROM alert_rules ORDER BY urgency)"
	if code, out, errb := s.run(t, adminPw, append(createAdminArgs("grace@example.test"), "--public-url", "https://hub.example.test")...); code != 0 {
		t.Fatalf("exit %d %q %q", code, out, errb)
	}
	if got := column(t, s.data, rules); got != "log 14400,today 14400,wake 1800" {
		t.Fatal(got)
	}
	inDatabase(t, s.data, func(tx *sqlitex.Tx) error {
		_, err := tx.Exec("UPDATE alert_rules SET remind_every_seconds = 14400 WHERE urgency = 'wake'")
		return err
	})
	if code, out, errb := s.run(t, nextPw, createAdminArgs("lin@example.test")...); code != 0 {
		t.Fatalf("exit %d %q %q", code, out, errb)
	}
	if got := column(t, s.data, rules); got != "log 14400,today 14400,wake 14400" {
		t.Fatal("a second admin changed the intervals: ", got)
	}
}

func TestFR_USER_05_2_CreateAdminRefusesAnEmailWithAnAccountAndBadFields(t *testing.T) {
	s := setUpHub(t)
	before := s.everything(t)
	code, _, errb := s.run(t, nextPw, createAdminArgs("ADA@example.test")...)
	if code != 1 || !strings.Contains(errb, "already has an account") || !strings.Contains(errb, "reset-password") {
		t.Fatalf("exit %d %q", code, errb)
	}
	for _, args := range [][]string{
		{"user", "create-admin"}, {"user", "create-admin", "--email", "grace@example.test"}, {"user", "create-admin", "--name", "Grace"},
		createAdminArgs("grace"), append(createAdminArgs("grace@example.test"), "extra"),
		{"user", "create-admin", "--email", "grace@example.test", "--name", strings.Repeat("é", 101)},
		{"user", "create-admin", "--email", "grace@example.test", "--name", "G\xff"},
		append(createAdminArgs("grace@example.test"), "--password", nextPw),
		{"user", "reset-password"}, {"user", "delete"}, {"user"},
	} {
		code, out, errb := s.run(t, nextPw, args...)
		if code != 2 {
			t.Errorf("%q: exit %d %q %q", args, code, out, errb)
		}
		noPassword(t, out, errb)
	}
	if after := s.everything(t); after != before {
		t.Fatal(before, after)
	}
}

func TestFR_USER_06_1_4_FR_AUTH_05_ResetPasswordEndsEverySession(t *testing.T) {
	s := setUpHub(t)
	hub := startChildHub(t, s.config, s.data)
	status, old := hub.signIn(t, "ada@example.test", adminPw)
	if status != 200 {
		t.Fatal(status)
	}
	hub.kill(t)
	code, out, errb := s.run(t, nextPw+"\r\nignored\n", resetArgs("Ada@Example.test")...)
	if code != 0 || strings.Contains(out, "switched off") {
		t.Fatalf("exit %d %q %q", code, out, errb)
	}
	noPassword(t, out, errb)
	if got := column(t, s.data, "SELECT actor_label || meta_json FROM audit_events WHERE action = 'cli.user_reset_password'"); got != "cli{}" {
		t.Fatal(got)
	}
	if got := column(t, s.data, "SELECT group_concat(DISTINCT revoked_reason) || sum(revoked_at IS NULL) FROM sessions"); got != "password_change0" {
		t.Fatal(got)
	}
	hub = startChildHub(t, s.config, s.data)
	old.origin = hub.url
	if status, _, _ := hub.send(t, "GET", "/api/v1/me", "", old); status != 401 {
		t.Error("the old session: ", status)
	}
	if status, _ := hub.signIn(t, "ada@example.test", adminPw); status != 401 {
		t.Error("the old password: ", status)
	}
	if status, _ := hub.signIn(t, "ada@example.test", nextPw); status != 200 {
		t.Error("the new password: ", status)
	}
	hub.kill(t)
}

func TestFR_USER_06_ResetPasswordDoesNotSwitchAnAccountOn(t *testing.T) {
	s := setUpHub(t)
	if code, _, errb := s.run(t, nextPw, createAdminArgs("grace@example.test")...); code != 0 {
		t.Fatal(errb)
	}
	inDatabase(t, s.data, func(tx *sqlitex.Tx) error {
		_, err := tx.Exec("UPDATE users SET disabled_at = 1 WHERE email = 'ada@example.test'")
		return err
	})
	code, out, errb := s.run(t, nextPw, resetArgs("ada@example.test")...)
	if code != 0 || !strings.Contains(out, "switched off") {
		t.Fatalf("exit %d %q %q", code, out, errb)
	}
	if got := column(t, s.data, "SELECT disabled_at FROM users WHERE email = 'ada@example.test'"); got != "1" {
		t.Fatal(got)
	}
}

func TestFR_USER_06_2_3_FR_USER_05_S3_7_RefusalsChangeNothing(t *testing.T) {
	s := setUpHub(t)
	before := s.everything(t)
	for name, c := range map[string]struct {
		stdin, want string
		args        []string
	}{
		"unknown email":   {nextPw, "no account", resetArgs("nobody@example.test")},
		"nothing piped":   {"", "standard input ended", resetArgs("ada@example.test")},
		"empty line":      {"\n", "12 to 128", resetArgs("ada@example.test")},
		"11 characters":   {"12345678901\n", "12 to 128", resetArgs("ada@example.test")},
		"129 characters":  {strings.Repeat("x", 129), "12 to 128", resetArgs("ada@example.test")},
		"endless line":    {strings.Repeat("x", 1<<16), "too long", resetArgs("ada@example.test")},
		"not UTF-8":       {"correct horse \xff\xfe\n", "UTF-8", resetArgs("ada@example.test")},
		"short new admin": {"short\n", "12 to 128", createAdminArgs("grace@example.test")},
		"same public url": {"", "already", []string{"public-url", "set", "https://hub.example.test"}},
	} {
		code, out, errb := s.run(t, c.stdin, c.args...)
		failed := 1
		if name == "same public url" {
			failed = 0
		}
		if code != failed || !strings.Contains(out+errb, c.want) {
			t.Errorf("%s: exit %d %q %q", name, code, out, errb)
		}
	}
	if after := s.everything(t); after != before {
		t.Fatal(before, after)
	}
	for _, pw := range []string{strings.Repeat("é", 12), strings.Repeat("é", 128)} {
		if code, out, errb := s.run(t, pw+"\n", resetArgs("ada@example.test")...); code != 0 {
			t.Errorf("%d bytes: exit %d %q %q", len(pw), code, out, errb)
		}
	}
}

var writers = [][]string{createAdminArgs("grace@example.test"), resetArgs("ada@example.test"), {"public-url", "set", "https://new.example.test"}}

func TestFR_USER_05_1_FR_USER_06_5_AC_SEC_21_ARunningHubIsRefused(t *testing.T) {
	s := setUpHub(t)
	before := s.everything(t)
	hub := startChildHub(t, s.config, s.data)
	for _, args := range writers {
		code, out, errb := s.run(t, nextPw, args...)
		if code != 1 || out != "" || !strings.Contains(errb, "stop the hub first") {
			t.Errorf("%q: exit %d %q %q", args, code, out, errb)
		}
	}
	hub.kill(t)
	if after := s.everything(t); after != before {
		t.Fatal(before, after)
	}
}

func TestFR_USER_05_S3_7_AWrongFolderOrABrokenDatabaseMakesNothing(t *testing.T) {
	good := setUpHub(t)
	before := good.everything(t)
	parent := t.TempDir()
	for _, args := range writers {
		for name, data := range map[string]string{"missing": filepath.Join(parent, "typo"), "empty": parent} {
			s := stopped{good.config, data}
			code, out, errb := s.run(t, nextPw, args...)
			if code != 1 || !strings.Contains(errb, "check --data-dir") {
				t.Errorf("%q %s: exit %d %q %q", args, name, code, out, errb)
			}
		}
	}
	if entries, err := os.ReadDir(parent); err != nil || len(entries) != 0 {
		t.Fatal("a mistyped folder got files: ", entries, err)
	}
	for _, broken := range []string{"hostwatch.db", "metrics.db"} {
		s := setUpHub(t)
		garbage := bytes.Repeat([]byte("not a database "), 1000)
		for _, suffix := range []string{"-wal", "-shm"} {
			if err := os.WriteFile(filepath.Join(s.data, broken+suffix), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(s.data, broken), garbage, 0o600); err != nil {
			t.Fatal(err)
		}
		for _, args := range writers {
			code, out, errb := s.run(t, nextPw, args...)
			if code != 1 || out != "" || !strings.Contains(errb, broken) || strings.Contains(errb, "--reset-metrics") != (broken == "metrics.db") {
				t.Errorf("%q with a broken %s: exit %d %q %q", args, broken, code, out, errb)
			}
		}
		if got, err := os.ReadFile(filepath.Join(s.data, broken)); err != nil || !bytes.Equal(got, garbage) {
			t.Error(broken, "was rewritten", err)
		}
	}
	if after := good.everything(t); after != before {
		t.Fatal(before, after)
	}
}

func TestFR_USER_05_AnotherUsersFolderIsAnsweredWithHowToRunTheCommand(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root may read anywhere")
	}
	locked := filepath.Join(t.TempDir(), "locked")
	if err := os.Mkdir(locked, 0); err != nil {
		t.Fatal(err)
	}
	s := stopped{t.TempDir(), filepath.Join(locked, "data")}
	for _, args := range append(writers, []string{"bootstrap-token"}) {
		code, out, errb := s.run(t, nextPw, args...)
		if code != exitIO || out != "" || !strings.Contains(errb, "the hub's own user") {
			t.Errorf("%q: exit %d %q %q", args, code, out, errb)
		}
	}
}

func TestFR_USER_05_S3_8_PublicURLIsSetRightAfterATypo(t *testing.T) {
	s := setUpHub(t)
	code, out, errb := s.run(t, "", "public-url", "set", "https://Right.example.test/")
	if code != 0 || !strings.Contains(out, "from https://hub.example.test to https://right.example.test") || !strings.Contains(out, "Agents") {
		t.Fatalf("exit %d %q %q", code, out, errb)
	}
	if got := column(t, s.data, "SELECT actor_label || coalesce(actor_user_id, '-') || meta_json FROM audit_events WHERE action = 'hub.settings_update'"); got != `cli-{"fields":["public_url"]}` {
		t.Fatal(got)
	}
	if got := column(t, s.data, "SELECT count(*) FROM sessions WHERE revoked_at IS NULL"); got != "1" {
		t.Fatal("the same scheme keeps sessions: ", got)
	}
	hub := startChildHub(t, s.config, s.data)
	status, header, answer := hub.send(t, "POST", "/api/v1/auth/login", `{"email":"ada@example.test","password":"`+adminPw+`"}`,
		browser{origin: "https://right.example.test"})
	if status != 200 || !strings.HasPrefix(header.Get("Set-Cookie"), "__Host-hw_session=") {
		t.Fatal(status, header)
	}
	cookie, _, _ := strings.Cut(header.Get("Set-Cookie"), ";")
	as := browser{"https://right.example.test", cookie, answer["csrf_token"].(string)}
	status, _, made := hub.send(t, "POST", "/api/v1/invites", `{"role":"viewer"}`, as)
	if status != 201 || !strings.HasPrefix(made["url"].(string), "https://right.example.test/invite#token=hwi_") {
		t.Fatal(status, made)
	}
	hub.kill(t)
	code, out, errb = s.run(t, "", "public-url", "set", "http://192.168.1.5:8080")
	if code != 0 {
		t.Fatalf("exit %d %q %q", code, out, errb)
	}
	if got := column(t, s.data, `SELECT (SELECT count(*) FROM sessions WHERE revoked_at IS NULL) || meta_json FROM audit_events
		WHERE action = 'hub.settings_update' ORDER BY rowid DESC LIMIT 1`); got != `0{"fields":["public_url"],"sessions_revoked":2}` {
		t.Fatal("another scheme ends every session: ", got)
	}
}

func TestFR_USER_05_PublicURLRefusesBadValuesAndAHubNotSetUp(t *testing.T) {
	s := newHubFolder(t)
	for _, args := range [][]string{{"public-url", "set"}, {"public-url", "set", "hub.example.test"}, {"public-url", "set", "https://hub.example.test/x"}} {
		if code, out, errb := s.run(t, "", args...); code != 2 || !strings.Contains(errb, "usage: hw public-url set URL") {
			t.Errorf("%q: exit %d %q %q", args, code, out, errb)
		}
	}
	code, out, errb := s.run(t, "", "public-url", "set", "https://hub.example.test")
	if code != 1 || !strings.Contains(errb, "not set up") {
		t.Fatalf("exit %d %q %q", code, out, errb)
	}
	if got := column(t, s.data, "SELECT coalesce(public_url, 'none') || (SELECT count(*) FROM audit_events) FROM hub_settings"); got != "none0" {
		t.Fatal(got)
	}
}

func TestFR_USER_05_S3_7_KillingACommandLeavesAllOrNothing(t *testing.T) {
	const state = `SELECT (SELECT count(*) FROM users) || (SELECT count(*) FROM audit_events WHERE action = 'cli.user_create_admin') ||
		(public_url IS NOT NULL) || (setup_completed_at IS NOT NULL) FROM hub_settings`
	const rounds = 30
	seen := map[string]int{}
	var whole time.Duration
	for round := range rounds {
		s := newHubFolder(t)
		cmd := s.command(append(createAdminArgs("grace@example.test"), "--public-url", "https://hub.example.test")...)
		cmd.Stdin = strings.NewReader(adminPw + "\n")
		begin := time.Now()
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		if round == 0 {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			whole = time.Since(begin)
		} else {
			select {
			case <-done:
			case <-time.After(whole * time.Duration(round) / (rounds - 4)):
				cmd.Process.Kill()
				<-done
			}
		}
		got := column(t, s.data, state)
		if got != "0000" && got != "1111" {
			t.Fatalf("round %d: half done: %s", round, got)
		}
		seen[got]++
	}
	if seen["0000"] == 0 || seen["1111"] == 0 {
		t.Fatal("the kills did not land on both sides of the commit: ", seen)
	}
}

type pty struct {
	master *os.File
	cmd    *exec.Cmd
	seen   chan []byte
	shown  []byte
	done   chan error
}

func ioctl(t *testing.T, f *os.File, request uintptr, arg unsafe.Pointer) {
	t.Helper()
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), request, uintptr(arg)); errno != 0 {
		t.Fatal(errno)
	}
}

func onTerminal(t *testing.T, s stopped, args ...string) *pty {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Skip("no pseudo terminals here: ", err)
	}
	t.Cleanup(func() { master.Close() })
	var unlock, number int32
	ioctl(t, master, syscall.TIOCSPTLCK, unsafe.Pointer(&unlock))
	ioctl(t, master, syscall.TIOCGPTN, unsafe.Pointer(&number))
	terminal, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", number), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { terminal.Close() })
	p := &pty{master: master, cmd: s.command(args...), seen: make(chan []byte, 64), done: make(chan error, 1)}
	p.cmd.Stdin, p.cmd.Stdout, p.cmd.Stderr = terminal, terminal, terminal
	p.cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := p.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.cmd.Process.Kill() })
	go func() {
		for {
			buffer := make([]byte, 4096)
			n, err := master.Read(buffer)
			if err != nil {
				return
			}
			p.seen <- buffer[:n]
		}
	}()
	go func() { p.done <- p.cmd.Wait() }()
	return p
}

func (p *pty) expect(t *testing.T, text string) {
	t.Helper()
	deadline := time.After(30 * time.Second)
	for !strings.Contains(string(p.shown), text) {
		select {
		case more := <-p.seen:
			p.shown = append(p.shown, more...)
		case <-deadline:
			t.Fatalf("waiting for %q, the terminal shows %q", text, p.shown)
		}
	}
}

func (p *pty) typed(t *testing.T, prompt, line string) {
	t.Helper()
	p.expect(t, prompt)
	p.shown = nil
	time.Sleep(50 * time.Millisecond)
	if _, err := p.master.WriteString(line); err != nil {
		t.Fatal(err)
	}
}

func (p *pty) exit(t *testing.T, want int, text string) {
	t.Helper()
	select {
	case <-p.done:
	case <-time.After(30 * time.Second):
		t.Fatal("the command did not end: ", string(p.shown))
	}
	p.expect(t, text)
	if got := p.cmd.ProcessState.ExitCode(); got != want {
		t.Fatalf("exit %d, want %d: %q", got, want, p.shown)
	}
}

func (p *pty) echoes(t *testing.T) bool {
	t.Helper()
	var state syscall.Termios
	ioctl(t, p.master, syscall.TCGETS, unsafe.Pointer(&state))
	return state.Lflag&syscall.ECHO != 0
}

func TestFR_USER_05_S3_7_S3_9_APasswordTypedOnATerminalIsNotShown(t *testing.T) {
	s := newHubFolder(t)
	p := onTerminal(t, s, createAdminArgs("grace@example.test")...)
	p.typed(t, "Public URL of this hub", "https://hub.example.test\n")
	p.typed(t, "New password: ", adminPw+"\n")
	p.typed(t, "The same password again: ", adminPw+"\n")
	p.exit(t, 0, "Created the admin grace@example.test")
	noPassword(t, string(p.shown))
	if !p.echoes(t) {
		t.Error("the terminal stays silent after the command")
	}
	before := s.everything(t)

	p = onTerminal(t, s, resetArgs("grace@example.test")...)
	p.typed(t, "New password: ", nextPw+"\n")
	p.typed(t, "The same password again: ", nextPw+"x\n")
	p.exit(t, 1, "differ")
	noPassword(t, string(p.shown))

	p = onTerminal(t, s, resetArgs("grace@example.test")...)
	p.typed(t, "New password: ", "short\n")
	p.exit(t, 1, "12 to 128")

	p = onTerminal(t, s, resetArgs("grace@example.test")...)
	p.expect(t, "New password: ")
	for deadline := time.Now().Add(10 * time.Second); p.echoes(t); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the terminal still shows what is typed")
		}
	}
	p.typed(t, "New password: ", "\x03")
	p.exit(t, 1, "cancelled")
	if !p.echoes(t) {
		t.Error("Ctrl-C leaves the terminal silent")
	}

	p = onTerminal(t, s, resetArgs("grace@example.test")...)
	p.expect(t, "New password: ")
	for deadline := time.Now().Add(10 * time.Second); p.echoes(t) && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
	}
	p.cmd.Process.Signal(syscall.SIGTERM)
	p.exit(t, 1, "cancelled")
	if !p.echoes(t) {
		t.Error("SIGTERM leaves the terminal silent")
	}
	if after := s.everything(t); after != before {
		t.Fatal(before, after)
	}

	p = onTerminal(t, s, resetArgs("grace@example.test")...)
	p.typed(t, "New password: ", nextPw+"\n")
	p.typed(t, "The same password again: ", nextPw+"\n")
	p.exit(t, 0, "Changed the password")
	noPassword(t, string(p.shown))
}
