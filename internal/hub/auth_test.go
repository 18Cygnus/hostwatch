package hub

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"

	"github.com/18cygnus/hostwatch/internal/auth"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/ids"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func TestFR_AUTH_01_AC_SEC_03_RunningHubAuthenticatesOverTCP(t *testing.T) {
	o, logs := options(t)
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
	client := &http.Client{Jar: jar}
	call := func(method, path, body string, header map[string]string) (int, map[string]any) {
		req, err := http.NewRequest(method, r.url+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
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
	own := map[string]string{"Origin": r.url}
	status, login := call("POST", "/api/v1/auth/login", `{"email":"ada@example.test","password":"correct horse battery"}`, own)
	if status != 200 {
		t.Fatal(status, login)
	}
	if status, me := call("GET", "/api/v1/me", "", nil); status != 200 {
		t.Fatal(status, me)
	}
	create := `{"name":"ci","scope":"read"}`
	if status, got := call("POST", "/api/v1/me/tokens", create, own); status != 403 || got["code"] != "csrf_failed" {
		t.Fatal(status, got)
	}
	own["X-CSRF-Token"] = login["csrf_token"].(string)
	status, made := call("POST", "/api/v1/me/tokens", create, own)
	if status != 201 {
		t.Fatal(status, made)
	}
	client.Jar = nil
	if status, got := call("GET", "/api/v1/me", "", map[string]string{"Authorization": "Bearer " + made["secret"].(string)}); status != 200 {
		t.Fatal(status, got)
	}
	if status, _ := call("GET", "/api/v1/me", "", nil); status != 401 {
		t.Fatal(status)
	}
	for _, secret := range []string{made["secret"].(string), login["csrf_token"].(string), "correct horse battery"} {
		if strings.Contains(logs.String(), secret) {
			t.Fatal("a secret is in the hub log")
		}
	}
	r.stop()
	if err := r.wait(t); err != nil {
		t.Fatal(err)
	}
}
