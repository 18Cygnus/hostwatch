package hub

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	osexec "os/exec"
	"strings"
	"testing"
	"time"

	"github.com/18cygnus/hostwatch/internal/auth"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/ids"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func TestFR_HOST_03_07_FR_HUB_11_2_AC_SEC_08_AddAHostAndRemoveItOverTCP(t *testing.T) {
	o, logs := options(t)
	var database *sqlitex.DB
	r := boot(t, o, func(ctx context.Context, db *sqlitex.DB, o Options) (http.Handler, error) {
		database = db
		hash, err := auth.New(db.Hostwatch, clock.Real{}, o.Log, nil).HashPassword(ctx, "correct horse battery")
		if err != nil {
			return nil, err
		}
		now := clock.Real{}.Now()
		err = db.Hostwatch.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
			if _, err := tx.Exec("UPDATE hub_settings SET public_url = 'http://hub.example.test'"); err != nil {
				return err
			}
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
	browser := &http.Client{Jar: jar}
	call := func(client *http.Client, method, path, body string, header map[string]string) (int, string) {
		req, err := http.NewRequest(method, r.url+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		for k, v := range header {
			req.Header.Set(k, v)
			if k == "Host" {
				req.Host = v
			}
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(data)
	}
	into := func(status int, body string, want int, out any) {
		t.Helper()
		if status != want {
			t.Fatal(status, body)
		}
		if err := json.Unmarshal([]byte(body), out); err != nil {
			t.Fatal(err)
		}
	}
	admin := map[string]string{"Origin": r.url}
	var login struct {
		CSRF string `json:"csrf_token"`
	}
	status, body := call(browser, "POST", "/api/v1/auth/login", `{"email":"ada@example.test","password":"correct horse battery"}`, admin)
	into(status, body, 200, &login)
	admin["X-CSRF-Token"] = login.CSRF
	var made struct {
		Secret string `json:"secret"`
	}
	status, body = call(browser, "POST", "/api/v1/enrollment-tokens", `{}`, admin)
	into(status, body, 201, &made)

	agent := &http.Client{}
	status, script := call(agent, "GET", "/install.sh", "", nil)
	if status != 200 || !strings.Contains(script, "HUB_URL='http://hub.example.test'") || !strings.Contains(script, "VERSION='dev'") {
		t.Fatal(status, script)
	}
	status, forged := call(agent, "GET", "/install.sh?public_url=http://evil.example", "", map[string]string{
		"Host": "evil.example", "X-Forwarded-Host": "evil.example", "X-Forwarded-Proto": "https", "Forwarded": "host=evil.example"})
	if status != 200 || forged != script || strings.Contains(forged, "evil") {
		t.Error("the install script follows the request", status)
	}
	for _, path := range []string{"//install.sh", "/install.sh/$(evil)", "/x/../install.sh", "/install.sh;evil"} {
		if _, got := call(agent, "GET", path, "", map[string]string{"Host": "evil.example"}); strings.Contains(got, "evil") {
			t.Error(path, got)
		}
	}
	setPublicURL := func(url string) {
		t.Helper()
		if err := database.Hostwatch.Writer.Do(t.Context(), func(tx *sqlitex.Tx) error {
			_, err := tx.Exec("UPDATE hub_settings SET public_url = ?", url)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	setPublicURL("http://a'$(touch pwned)';touch pwned;\n`touch pwned`")
	_, hostile := call(agent, "GET", "/install.sh", "", nil)
	dir := t.TempDir()
	for _, args := range [][]string{{"-n"}, {"-s", "--", "--help"}} {
		cmd := osexec.Command("sh", args...)
		cmd.Dir, cmd.Stdin = dir, strings.NewReader(hostile)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(args, err, string(out))
		}
	}
	if ran, _ := os.ReadDir(dir); len(ran) != 0 {
		t.Error("public_url ran as shell code", ran)
	}
	setPublicURL("http://hub.example.test")
	if strings.Contains(script, made.Secret) {
		t.Error("the script holds a token")
	}
	res, _ := get(t, r.url+"/install.sh")
	if got := res.Header.Get("Content-Type"); got != "text/x-shellscript; charset=utf-8" {
		t.Error(got)
	}
	setPublicURL("https://new.example.test")
	if _, moved := call(agent, "GET", "/install.sh", "", nil); moved != strings.ReplaceAll(script, "http://hub.example.test", "https://new.example.test") {
		t.Error("something besides public_url changed")
	}
	setPublicURL("http://hub.example.test")

	var enrolled struct {
		HostID string `json:"host_id"`
		Secret string `json:"agent_secret"`
	}
	status, body = call(agent, "POST", "/agent/v1/enroll", `{"protocol_version":1,"agent_version":"0.1.0",
		"host":{"hostname":"app","arch":"amd64","cores":2,"ram_total_bytes":1000}}`, map[string]string{"Authorization": "Bearer " + made.Secret})
	into(status, body, 201, &enrolled)
	bearer := map[string]string{"Authorization": "Bearer " + enrolled.Secret}
	push := func() int {
		now := clock.Real{}.Now().UTC().Format(time.RFC3339Nano)
		status, _ := call(agent, "POST", "/agent/v1/push", `{"protocol_version":1,"agent_version":"0.1.0","sent_at":"`+now+`","interval_seconds":15,
			"host":{"hostname":"app","arch":"amd64","cores":2,"ram_total_bytes":1000},"samples":[{"ts":"`+now+`","cpu_pct":5}]}`, bearer)
		return status
	}
	if status := push(); status != 200 {
		t.Fatal(status)
	}
	var hosts struct {
		Items []struct {
			ID, Status string
			Latest     struct {
				CPU float64 `json:"cpu_pct"`
			}
		}
	}
	status, body = call(browser, "GET", "/api/v1/hosts", "", nil)
	into(status, body, 200, &hosts)
	if len(hosts.Items) != 1 || hosts.Items[0].ID != enrolled.HostID || hosts.Items[0].Status != "ok" || hosts.Items[0].Latest.CPU != 5 {
		t.Fatal(body)
	}
	if status, body := call(browser, "DELETE", "/api/v1/hosts/"+enrolled.HostID, "", admin); status != 204 {
		t.Fatal(status, body)
	}
	if status := push(); status != 401 {
		t.Error("a deleted host still pushes", status)
	}
	for _, secret := range []string{made.Secret, enrolled.Secret} {
		if strings.Contains(logs.String(), secret) {
			t.Error("a secret is in the hub log")
		}
	}
	r.stop()
	if err := r.wait(t); err != nil {
		t.Fatal(err)
	}
}
