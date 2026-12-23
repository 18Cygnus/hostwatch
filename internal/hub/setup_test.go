package hub

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

var codeLine = regexp.MustCompile(`msg="setup code for the first admin" setup_code=([0-9A-Z-]{14}) expires_at=\S+`)

const adminPassword = "correct horse battery"

type reply struct {
	status int
	header http.Header
	body   map[string]any
	raw    string
}

func send(t *testing.T, r running, method, path, body string, header map[string]string) reply {
	t.Helper()
	req, err := http.NewRequest(method, r.url+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if method != http.MethodGet {
		req.Header.Set("Origin", r.url)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	out := reply{res.StatusCode, res.Header, map[string]any{}, string(data)}
	json.Unmarshal(data, &out.body)
	return out
}

func serveHub(t *testing.T, o Options) running {
	t.Helper()
	r := boot(t, o, wireHTTP)
	await(t, r.url+"/healthz", http.StatusOK)
	return r
}

func (r running) shutdown(t *testing.T) {
	t.Helper()
	r.stop()
	if err := r.wait(t); err != nil {
		t.Fatal(err)
	}
}

func setupCodes(logs *syncBuffer) (out []string) {
	for _, m := range codeLine.FindAllStringSubmatch(logs.String(), -1) {
		out = append(out, m[1])
	}
	return out
}

func adminBody(code, publicURL string) string {
	data, _ := json.Marshal(map[string]any{"setup_code": code, "recovery_key_saved": true, "email": "ada@example.test",
		"display_name": "Ada", "password": adminPassword, "public_url": publicURL, "timezone": "Europe/Berlin"})
	return string(data)
}

func execOn(t *testing.T, db *sqlitex.DB, query string) {
	t.Helper()
	if err := db.Hostwatch.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
		_, err := tx.Exec(query)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestFR_SETUP_02_1_FR_SETUP_03_1_AC_SEC_07_S2_08_SecretsStayOutOfLogsAuditAndDatabase(t *testing.T) {
	o, logs := options(t)
	o.Config.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}
	r := serveHub(t, o)
	codes := setupCodes(logs)
	if len(codes) != 1 {
		t.Fatal(logs.String())
	}
	code := codes[0]
	stored, err := os.ReadFile(filepath.Join(o.Config.ConfigDir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	direct := send(t, r, "POST", "/api/v1/setup/recovery-key", `{"setup_code":"`+code+`"}`, nil)
	if direct.status != 200 || direct.body["delivery"] != "cli" || direct.body["recovery_key"] != nil {
		t.Fatal("loopback over plain HTTP: ", direct.status, direct.raw)
	}
	got := send(t, r, "POST", "/api/v1/setup/recovery-key", `{"setup_code":"`+code+`"}`,
		map[string]string{"X-Forwarded-Proto": "https", "Origin": "https://" + strings.TrimPrefix(r.url, "http://")})
	recovery, _ := got.body["recovery_key"].(string)
	if got.status != 200 || got.body["delivery"] != "shown" || len(recovery) != 64 {
		t.Fatal(got.status, got.raw)
	}
	wrong := send(t, r, "POST", "/api/v1/setup/bootstrap", adminBody("0000-0000-0000", r.url), nil)
	refused := send(t, r, "POST", "/api/v1/setup/bootstrap", strings.Replace(adminBody(code, r.url), "Europe/Berlin", "Nowhere", 1), nil)
	done := send(t, r, "POST", "/api/v1/setup/bootstrap", adminBody(code, r.url), nil)
	if wrong.status != 401 || refused.status != 422 || done.status != 201 {
		t.Fatal(wrong.raw, refused.raw, done.raw)
	}
	for _, answer := range []reply{wrong, refused, done} {
		for _, secret := range []string{code, recovery, adminPassword} {
			if strings.Contains(answer.raw, secret) {
				t.Fatal("a secret is in a response: ", answer.raw)
			}
		}
	}
	r.shutdown(t)

	if strings.Count(logs.String(), code) != 1 || strings.Contains(logs.String(), strings.ReplaceAll(code, "-", "")) {
		t.Fatal("the setup code is not in the log exactly once: ", logs.String())
	}
	for _, secret := range []string{recovery, recovery[:14], adminPassword} {
		if strings.Contains(logs.String(), secret) {
			t.Fatal("a secret is in the log")
		}
	}
	entries, err := os.ReadDir(o.Config.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		data, err := os.ReadFile(filepath.Join(o.Config.DataDir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{code, strings.ReplaceAll(code, "-", ""), recovery, string(stored), adminPassword} {
			if strings.Contains(string(data), secret) {
				t.Error("a secret is in ", entry.Name())
			}
		}
	}
}

func TestFR_SETUP_02_2_FR_SETUP_04_2_S2_02_EveryStartHasANewCodeUntilThereIsAUser(t *testing.T) {
	o, logs := options(t)
	serveHub(t, o).shutdown(t)
	r := serveHub(t, o)
	codes := setupCodes(logs)
	if len(codes) != 2 || codes[0] == codes[1] {
		t.Fatal(codes)
	}
	if got := send(t, r, "POST", "/api/v1/setup/recovery-key", `{"setup_code":"`+codes[0]+`"}`, nil); got.status != 401 {
		t.Fatal("the code of the earlier start works: ", got.raw)
	}
	if got := send(t, r, "POST", "/api/v1/setup/bootstrap", adminBody(codes[1], r.url), nil); got.status != 201 {
		t.Fatal(got.raw)
	}
	r.shutdown(t)

	r = serveHub(t, o)
	if len(setupCodes(logs)) != 2 {
		t.Fatal("a hub with a user printed a code")
	}
	if got := send(t, r, "POST", "/api/v1/setup/bootstrap", adminBody(codes[1], r.url), nil); got.status != 404 || got.body["code"] != "setup_completed" {
		t.Fatal(got.raw)
	}
	if got := send(t, r, "GET", "/api/v1/setup/status", "", nil); got.body["needs_setup"] != false || len(got.body) != 2 {
		t.Fatal(got.raw)
	}
	r.shutdown(t)
}

func TestFR_SETUP_02_1_TheCodeIsPrintedEvenWhenTheLogLevelIsError(t *testing.T) {
	o, logs := options(t)
	o.Log = errorsOnly(logs)
	serveHub(t, o).shutdown(t)
	if len(setupCodes(logs)) != 1 {
		t.Fatal(logs.String())
	}
}

func TestFR_SETUP_03_H6_07_TheCommandThatShowsTheKeyIsNamedEvenWhenTheLogLevelIsError(t *testing.T) {
	o, logs := options(t)
	o.Log = errorsOnly(logs)
	r := serveHub(t, o)
	codes := setupCodes(logs)
	if len(codes) != 1 {
		t.Fatal(logs.String())
	}
	got := send(t, r, "POST", "/api/v1/setup/recovery-key", `{"setup_code":"`+codes[0]+`"}`, nil)
	r.shutdown(t)
	if got.status != 200 || got.body["delivery"] != "cli" || !strings.Contains(logs.String(), "hw master-key show") {
		t.Fatal(got.raw, logs)
	}
}

func TestFR_AUTH_02_4_AC_SEC_18_S2_07_HSTSAndCookieFollowPublicURLWithoutRestart(t *testing.T) {
	o, logs := options(t)
	var db *sqlitex.DB
	r := boot(t, o, func(ctx context.Context, opened *sqlitex.DB, o Options) (http.Handler, error) {
		db = opened
		return wireHTTP(ctx, opened, o)
	})
	await(t, r.url+"/healthz", http.StatusOK)
	hsts := func() string {
		return send(t, r, "GET", "/api/v1/setup/status", "", nil).header.Get("Strict-Transport-Security")
	}
	if got := hsts(); got != "" {
		t.Fatal("HSTS before setup: ", got)
	}
	done := send(t, r, "POST", "/api/v1/setup/bootstrap", adminBody(setupCodes(logs)[0], "https://hub.example.test"), nil)
	if done.status != 201 || !strings.HasPrefix(done.header.Get("Set-Cookie"), "__Host-hw_session=") {
		t.Fatal(done.status, done.header, done.raw)
	}
	if got := hsts(); got != "max-age=31536000" {
		t.Fatal("no HSTS right after setup: ", got)
	}
	login := func() string {
		body := `{"email":"ada@example.test","password":"` + adminPassword + `"}`
		origin, _ := url.Parse(r.url)
		got := send(t, r, "POST", "/api/v1/auth/login", body, map[string]string{"Origin": "http://localhost:" + origin.Port()})
		if got.status != 200 {
			t.Fatal(got.raw)
		}
		cookie, _, _ := strings.Cut(got.header.Get("Set-Cookie"), "=")
		return cookie
	}
	if got := login(); got != "__Host-hw_session" {
		t.Fatal(got)
	}
	execOn(t, db, "UPDATE hub_settings SET public_url = 'http://hub.example.test'")
	if got := hsts(); got != "" {
		t.Fatal("HSTS stays after public_url became http: ", got)
	}
	if got := login(); got != "hw_session" {
		t.Fatal(got)
	}
	r.shutdown(t)
}

func errorsOnly(logs *syncBuffer) *slog.Logger {
	return slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelError}))
}

func TestFR_AUTH_02_4_R4_PublicURLIsReadAgainOnlyAfterAWrite(t *testing.T) {
	db, err := sqlitex.Open(t.Context(), sqlitex.Options{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	execOn(t, db, "UPDATE hub_settings SET public_url = 'https://hub.example.test'")
	logs := &syncBuffer{}
	current := currentPublicURL(t.Context(), db.Hostwatch, slog.New(slog.NewTextHandler(logs, nil)))
	first := current()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if second := current(); first != "https://hub.example.test" || second != first || logs.String() != "" {
		t.Fatal(first, second, logs.String())
	}
}

func TestFR_SETUP_07_R4_APlainHTTPPublicURLIsWarnedAboutAtEveryStart(t *testing.T) {
	o, logs := options(t)
	warnings := func() int { return strings.Count(logs.String(), `level=WARN msg="public_url is plain HTTP`) }
	r := serveHub(t, o)
	if got := send(t, r, "POST", "/api/v1/setup/bootstrap", adminBody(setupCodes(logs)[0], "http://hub.example.test"), nil); got.status != 201 {
		t.Fatal(got.raw)
	}
	r.shutdown(t)
	if warnings() != 1 {
		t.Fatal(logs.String())
	}
	serveHub(t, o).shutdown(t)
	if warnings() != 2 {
		t.Fatal(logs.String())
	}
}

func TestFR_SETUP_03_6_7_AC_SEC_18_AHubOpenedOnLoopbackOverHTTPKeepsItsKey(t *testing.T) {
	o, logs := options(t)
	r := serveHub(t, o)
	got := send(t, r, "POST", "/api/v1/setup/recovery-key", `{"setup_code":"`+setupCodes(logs)[0]+`"}`, nil)
	if got.status != 200 || got.body["delivery"] != "cli" || got.body["recovery_key"] != nil {
		t.Fatal(got.status, got.raw)
	}
	r.shutdown(t)
}
