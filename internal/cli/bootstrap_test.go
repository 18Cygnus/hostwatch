package cli

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

var shownCode = regexp.MustCompile(`^[0-9A-Z]{4}-[0-9A-Z]{4}-[0-9A-Z]{4}\n$`)

func bootstrapTokenRun(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := Run(append([]string{"bootstrap-token"}, args...), &out, &errb)
	return code, out.String(), errb.String()
}

type childHub struct {
	cmd     *exec.Cmd
	url     string
	code    string
	https   bool
	log     *bytes.Buffer
	drained chan struct{}
}

func startChildHub(t *testing.T, config, data string) childHub {
	t.Helper()
	h := childHub{cmd: exec.Command(os.Args[0]), log: &bytes.Buffer{}, drained: make(chan struct{})}
	h.cmd.Env = append(os.Environ(), childArgs+"="+strings.Join(hubArgs(config, data), "\n"))
	stderr, err := h.cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := h.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.cmd.Process.Kill() })
	lines := bufio.NewScanner(io.TeeReader(stderr, h.log))
	for lines.Scan() {
		if m := regexp.MustCompile(`msg=listening address=(\S+)`).FindStringSubmatch(lines.Text()); m != nil {
			h.url = "http://" + m[1]
		}
		if m := regexp.MustCompile(`setup_code=(\S+)`).FindStringSubmatch(lines.Text()); m != nil {
			h.code = m[1]
		}
		if strings.Contains(lines.Text(), "msg=ready") {
			go func() {
				defer close(h.drained)
				for lines.Scan() {
				}
			}()
			return h
		}
	}
	t.Fatal("the hub did not get ready: ", h.log.String())
	return h
}

func (h childHub) kill(t *testing.T) {
	t.Helper()
	if err := h.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-h.drained
	h.cmd.Wait()
}

func (h childHub) post(path string, body map[string]any) (status int, answer map[string]any, err error) {
	data, err := json.Marshal(body)
	if err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequest("POST", h.url+path, bytes.NewReader(data))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", h.url)
	if h.https {
		req.Header.Set("Origin", "https://"+strings.TrimPrefix(h.url, "http://"))
		req.Header.Set("X-Forwarded-Proto", "https")
	}
	client := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	res, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer res.Body.Close()
	err = json.NewDecoder(res.Body).Decode(&answer)
	return res.StatusCode, answer, err
}

func bootstrapBody(code string) map[string]any {
	return map[string]any{"setup_code": code, "recovery_key_saved": true, "email": "ada@example.test", "display_name": "Ada",
		"password": "correct horse battery", "public_url": "https://hub.example.test", "timezone": "UTC"}
}

func column(t *testing.T, data, query string) (got string) {
	t.Helper()
	inDatabase(t, data, func(tx *sqlitex.Tx) error { return tx.QueryRow(query).Scan(&got) })
	return got
}

const storedCode = "SELECT coalesce(setup_code_hash, 'none') FROM hub_settings"

func TestFR_SETUP_05_1_S2_09_BootstrapTokenOnAStoppedHubGivesTheCodeOfTheNextStart(t *testing.T) {
	clearKeyEnv(t)
	config, data := t.TempDir(), t.TempDir()
	first := startChildHub(t, config, data)
	first.kill(t)

	exit, out, errb := bootstrapTokenRun(t, "--config-dir", config, "--data-dir", data)
	if exit != 0 || !shownCode.MatchString(out) || !strings.Contains(errb, "valid until") {
		t.Fatalf("exit %d stdout %q stderr %q", exit, out, errb)
	}
	older := strings.TrimSpace(out)
	exit, out, errb = bootstrapTokenRun(t, "--config-dir", config, "--data-dir", data)
	if exit != 0 || !shownCode.MatchString(out) || strings.TrimSpace(out) == older {
		t.Fatalf("exit %d stdout %q stderr %q", exit, out, errb)
	}
	cli := strings.TrimSpace(out)

	hub := startChildHub(t, config, data)
	if hub.code != "" || !strings.Contains(hub.log.String(), "waiting for the code from hw bootstrap-token") || strings.Contains(hub.log.String(), cli) {
		t.Fatal(hub.log.String())
	}
	for _, c := range []struct {
		code   string
		status int
	}{{first.code, 401}, {older, 401}, {cli, 201}} {
		if status, _, err := hub.post("/api/v1/setup/bootstrap", bootstrapBody(c.code)); status != c.status {
			t.Fatal(c.status, status, err)
		}
	}
	hub.kill(t)
	if got := column(t, data, storedCode); got != "none" {
		t.Fatal("the CLI code is still stored: ", got)
	}
}

func TestFR_SETUP_05_3_FR_USER_05_1_S2_09_FR_SETUP_03_8_BootstrapTokenRefusesARunningHubThatShowsItsKey(t *testing.T) {
	clearKeyEnv(t)
	t.Setenv("HOSTWATCH_TRUSTED_PROXIES", "127.0.0.0/8")
	config, data := t.TempDir(), t.TempDir()
	hub := startChildHub(t, config, data)
	exit, out, errb := bootstrapTokenRun(t, "--config-dir", config, "--data-dir", data)
	if exit != 1 || out != "" || !strings.Contains(errb, "stop the hub first") {
		t.Fatalf("exit %d stdout %q stderr %q", exit, out, errb)
	}
	status, answer, err := hub.post("/api/v1/setup/recovery-key", map[string]any{"setup_code": hub.code})
	if status != 200 || answer["delivery"] != "cli" || answer["recovery_key"] != nil {
		t.Fatal("the running hub sent the key over plain loopback HTTP: ", status, answer, err)
	}
	hub.https = true
	status, answer, err = hub.post("/api/v1/setup/recovery-key", map[string]any{"setup_code": hub.code})
	if status != 200 {
		t.Fatal("the code of the running hub stopped working: ", status, err)
	}
	if exit, shown, errb := masterKey(t, "--config-dir", config); exit != 0 || answer["recovery_key"] != strings.TrimSpace(shown) {
		t.Fatalf("the wizard and hw master-key show differ: exit %d %q %v %s", exit, shown, answer, errb)
	}
	hub.kill(t)
	if got := column(t, data, "SELECT count(*) FROM audit_events"); got != "0" {
		t.Fatal(got)
	}
}

func TestFR_SETUP_05_2_S2_09_BootstrapTokenRefusesOnceThereIsAUser(t *testing.T) {
	config, data := t.TempDir(), t.TempDir()
	inDatabase(t, data, func(tx *sqlitex.Tx) error {
		_, err := tx.Exec(`INSERT INTO users (id, email, display_name, role, created_via)
			VALUES ('usr_01JFDTESTTESTTESTTESTTEST1', 'ada@example.test', 'Ada', 'admin', 'cli')`)
		return err
	})
	exit, out, errb := bootstrapTokenRun(t, "--config-dir", config, "--data-dir", data)
	if exit != 1 || out != "" || !strings.Contains(errb, "hw user create-admin") || !strings.Contains(errb, "hw user reset-password") {
		t.Fatalf("exit %d stdout %q stderr %q", exit, out, errb)
	}
	if got := column(t, data, storedCode); got != "none" {
		t.Fatal(got)
	}
}

func TestFR_SETUP_05_NFR_17_BootstrapTokenWritesOnlyAnExistingDatabaseOfItsOwnUser(t *testing.T) {
	config, data := t.TempDir(), t.TempDir()
	exit, out, errb := bootstrapTokenRun(t, "--config-dir", config, "--data-dir", data)
	if exit != 1 || out != "" || !strings.Contains(errb, "check --data-dir") {
		t.Fatalf("exit %d stdout %q stderr %q", exit, out, errb)
	}
	if entries, err := os.ReadDir(data); err != nil || len(entries) != 0 {
		t.Fatal("a mistyped --data-dir got a database: ", entries, err)
	}
	inDatabase(t, data, func(*sqlitex.Tx) error { return nil })
	if err := ownsDatabase(data, os.Geteuid()); err != nil {
		t.Fatal(err)
	}
	if err := ownsDatabase(data, os.Geteuid()+1); err == nil || !strings.Contains(err.Error(), "is owned by uid") {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(data, "hostwatch.db"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal(info, err)
	}
}

func TestFR_SETUP_04_AC_SEC_07_S2_04_KillingTheHubDuringBootstrapLeavesAllOrNothing(t *testing.T) {
	clearKeyEnv(t)
	config := t.TempDir()
	const rounds = 24
	const state = `SELECT (SELECT count(*) FROM users) || (SELECT count(*) FROM sessions) ||
		(SELECT count(*) FROM audit_events WHERE action = 'setup.completed') || (public_url IS NOT NULL) ||
		(setup_completed_at IS NOT NULL) FROM hub_settings`
	seen := map[string]int{}
	var whole time.Duration
	for round := range rounds {
		data := t.TempDir()
		hub := startChildHub(t, config, data)
		answered := make(chan int, 1)
		begin := time.Now()
		go func() {
			status, _, _ := hub.post("/api/v1/setup/bootstrap", bootstrapBody(hub.code))
			answered <- status
		}()
		status := 0
		if round == 0 {
			status = <-answered
			whole = time.Since(begin)
		} else {
			select {
			case status = <-answered:
			case <-time.After(whole * time.Duration(round) / (rounds - 4)):
			}
		}
		hub.kill(t)
		got := column(t, data, state)
		if got != "00000" && got != "11111" || status == 201 && got != "11111" {
			t.Fatalf("round %d, status %d: setup is half done: %s", round, status, got)
		}
		seen[got]++
		next := startChildHub(t, config, data)
		if (next.code != "") != (got == "00000") {
			t.Fatalf("round %d: state %s but the next start printed %q", round, got, next.code)
		}
		next.kill(t)
	}
	if seen["00000"] == 0 || seen["11111"] == 0 {
		t.Fatal("the kills did not land on both sides of the commit: ", seen)
	}
}
