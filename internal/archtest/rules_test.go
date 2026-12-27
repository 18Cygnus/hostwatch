package archtest

import (
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite the outbound block in docs/privacy.md")

const fixtureModule = "example.test/hw"

func imp(rel string) string { return fmt.Sprintf("%q", fixtureModule+"/"+rel) }

func baseFiles() map[string]string {
	return map[string]string{
		"cmd/hw/main.go":              "package main\n\nimport " + imp("internal/cli") + "\n\nfunc main() { cli.Run() }\n",
		"internal/cli/cli.go":         "package cli\n\nfunc Run() {}\n",
		"internal/version/version.go": "package version\n",
		"internal/clock/clock.go":     "package clock\n\nimport \"time\"\n\nfunc Now() time.Time { return time.Now() }\n",
		"internal/store/sqlitex/sqlitex.go": "package sqlitex\n\nimport \"database/sql\"\n\ntype Tx = sql.Tx\n\ntype Writer struct{ db *sql.DB }\n\n" +
			"func Open() (*Writer, error) {\n\tdb, err := sql.Open(\"x\", \"y\")\n\treturn &Writer{db}, err\n}\n\n" +
			"func (w *Writer) Do(fn func(*Tx) error) error { return nil }\n",
		"internal/store/metrics/metrics.go": "package metrics\n\nimport \"database/sql\"\n\nfunc Rows(r *sql.Rows) {}\n",
		"docs/privacy.md":                   "# Privacy\n\n```outbound\n```\n",
	}
}

func fakeModule(path, source string) map[string]string {
	root := filepath.Join("third_party", path)
	return map[string]string{
		filepath.Join(root, "go.mod"): "module " + path + "\n\ngo 1.27\n",
		filepath.Join(root, "x.go"):   source,
	}
}

func findings(t *testing.T, extra ...map[string]string) []string {
	t.Helper()
	files := baseFiles()
	var fakes []string
	for _, m := range extra {
		for name, body := range m {
			files[name] = body
			if p, ok := strings.CutSuffix(strings.TrimPrefix(name, "third_party/"), "/go.mod"); ok && strings.HasPrefix(name, "third_party/") {
				fakes = append(fakes, p)
			}
		}
	}
	gomod := "module " + fixtureModule + "\n\ngo 1.27\n"
	slices.Sort(fakes)
	for _, f := range fakes {
		gomod += fmt.Sprintf("\nrequire %s v0.0.0\n\nreplace %s => ./third_party/%s\n", f, f, f)
	}
	files["go.mod"] = gomod
	dir := t.TempDir()
	for name, body := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := run(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func wantRule(t *testing.T, rule int, got []string) {
	t.Helper()
	if !slices.ContainsFunc(got, func(s string) bool { return strings.HasPrefix(s, fmt.Sprintf("rule %d:", rule)) }) {
		t.Fatalf("rule %d not reported, got %q", rule, got)
	}
}

func wantClean(t *testing.T, got []string) {
	t.Helper()
	if len(got) > 0 {
		t.Fatalf("unexpected findings: %q", got)
	}
}

func TestFR_AGENT_07_AC_SEC_14_TheRepoFollowsTheArchitectureRules(t *testing.T) {
	got, err := run("../..", *update)
	if err != nil {
		t.Fatal(err)
	}
	wantClean(t, got)
}

func TestCleanFixtureHasNoFindings(t *testing.T) {
	wantClean(t, findings(t))
}

func TestRule01_Layers(t *testing.T) {
	cases := map[string]map[string]string{
		"L0 imports a sibling":           {"internal/ids/ids.go": "package ids\n\nimport _ " + imp("internal/clock") + "\n"},
		"L1 imports upward":              {"internal/config/config.go": "package config\n\nimport _ " + imp("internal/audit") + "\n", "internal/audit/audit.go": "package audit\n"},
		"httpx imports api":              {"internal/httpx/httpx.go": "package httpx\n\nimport _ " + imp("internal/api") + "\n", "internal/api/api.go": "package api\n"},
		"api imports agentapi":           {"internal/api/api.go": "package api\n\nimport _ " + imp("internal/agentapi") + "\n", "internal/agentapi/agentapi.go": "package agentapi\n"},
		"L3 imports a sibling":           {"internal/alert/alert.go": "package alert\n\nimport _ " + imp("internal/notify") + "\n", "internal/notify/notify.go": "package notify\n"},
		"agent imports the store":        {"internal/agent/run/run.go": "package run\n\nimport _ " + imp("internal/store/sqlitex") + "\n"},
		"agent imports config":           {"internal/agent/run/run.go": "package run\n\nimport _ " + imp("internal/config") + "\n", "internal/config/config.go": "package config\n"},
		"domain imports the agent":       {"internal/auth/auth.go": "package auth\n\nimport _ " + imp("internal/agent/run") + "\n", "internal/agent/run/run.go": "package run\n"},
		"production imports a script":    {"internal/hub/hub.go": "package hub\n\nimport _ " + imp("scripts/gen") + "\n", "scripts/gen/gen.go": "package gen\n"},
		"production imports testkit":     {"internal/hub/hub.go": "package hub\n\nimport _ " + imp("internal/testkit") + "\n", "internal/testkit/testkit.go": "package testkit\n"},
		"cmd imports beyond cli":         {"cmd/hw/main.go": "package main\n\nimport _ " + imp("internal/version") + "\n\nfunc main() {}\n"},
		"package at the repository root": {"config/config.go": "package config\n"},
		"cgo":                            {"internal/hub/hub.go": "package hub\n\nimport \"C\"\n"},
		"package outside layout":         {"internal/extra/extra.go": "package extra\n"},
		"unlisted third party":           fakeModule("example.org/lib", "package lib\n"),
		"third party in wrong package": merge(fakeModule("golang.org/x/crypto", "package crypto\n"),
			map[string]string{"internal/hub/hub.go": "package hub\n\nimport _ \"golang.org/x/crypto\"\n"}),
		"check imports x/net beyond icmp": merge(fakeModule("golang.org/x/net", "package net\n"),
			map[string]string{"third_party/golang.org/x/net/http2/x.go": "package http2\n", "internal/check/check.go": "package check\n\nimport _ \"golang.org/x/net/http2\"\n"}),
		"netguard imports icmp": merge(fakeModule("golang.org/x/net", "package net\n"),
			map[string]string{"third_party/golang.org/x/net/icmp/x.go": "package icmp\n", "internal/netguard/netguard.go": "package netguard\n\nimport _ \"golang.org/x/net/icmp\"\n"}),
		"auth imports x/crypto beyond argon2": merge(fakeModule("golang.org/x/crypto", "package crypto\n"),
			map[string]string{"third_party/golang.org/x/crypto/chacha20poly1305/x.go": "package chacha20poly1305\n", "internal/auth/auth.go": "package auth\n\nimport _ \"golang.org/x/crypto/chacha20poly1305\"\n"}),
	}
	cases["unlisted third party"] = merge(cases["unlisted third party"], map[string]string{"internal/hub/hub.go": "package hub\n\nimport _ \"example.org/lib\"\n"})
	for name, files := range cases {
		t.Run(name, func(t *testing.T) { wantRule(t, 1, findings(t, files)) })
	}
}

func TestRule01_AllowedImports(t *testing.T) {
	wantClean(t, findings(t, merge(fakeModule("golang.org/x/net", "package net\n"), fakeModule("golang.org/x/crypto", "package crypto\n"), map[string]string{
		"internal/hub/hub.go":                         "package hub\n\nimport _ " + imp("internal/agent/run") + "\nimport _ " + imp("internal/alert") + "\n",
		"internal/alert/alert.go":                     "package alert\n\nimport _ " + imp("internal/clock") + "\nimport _ " + imp("internal/store/metrics") + "\n",
		"internal/agent/run/run.go":                   "package run\n\nimport _ " + imp("internal/clock") + "\nimport _ " + imp("internal/agent/client") + "\n",
		"internal/agent/client/client.go":             "package client\n",
		"internal/backup/backup.go":                   "package backup\n\nimport _ " + imp("internal/backup/s3") + "\n",
		"internal/backup/s3/s3.go":                    "package s3\n",
		"internal/httpx/httpx.go":                     "package httpx\n",
		"internal/api/api.go":                         "package api\n\nimport _ " + imp("internal/httpx") + "\n",
		"internal/agentapi/agentapi.go":               "package agentapi\n\nimport _ " + imp("internal/httpx") + "\n",
		"internal/check/check.go":                     "package check\n\nimport _ \"golang.org/x/net/icmp\"\n",
		"internal/auth/auth.go":                       "package auth\n\nimport _ \"golang.org/x/crypto/argon2\"\n",
		"internal/secrets/secrets.go":                 "package secrets\n\nimport _ \"golang.org/x/crypto\"\n",
		"third_party/golang.org/x/net/icmp/x.go":      "package icmp\n",
		"third_party/golang.org/x/crypto/argon2/x.go": "package argon2\n",
	})))
}

func TestRule01_TestkitMayImportThirdParty(t *testing.T) {
	wantClean(t, findings(t, merge(fakeModule("github.com/getkin/kin-openapi", "package x\n"), map[string]string{
		"internal/testkit/testkit.go": "package testkit\n\nimport _ \"github.com/getkin/kin-openapi\"\n",
		"scripts/gen-routes/main.go":  "package main\n\nimport _ \"github.com/getkin/kin-openapi\"\n\nfunc main() {}\n",
	})))
}

func TestRule02_DatabaseSQLOnlyInStore(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"database/sql":        {"internal/alert/alert.go": "package alert\n\nimport \"database/sql\"\n\nvar _ *sql.Tx\n"},
		"database/sql/driver": {"internal/alert/alert.go": "package alert\n\nimport _ \"database/sql/driver\"\n"},
		"sqlite driver":       merge(fakeModule("modernc.org/sqlite", "package sqlite\n"), map[string]string{"internal/alert/alert.go": "package alert\n\nimport _ \"modernc.org/sqlite\"\n"}),
	} {
		t.Run(name, func(t *testing.T) {
			wantRule(t, 2, findings(t, files))
		})
	}
}

func TestRule02_WritersOutsideStoreUseSqlitexTx(t *testing.T) {
	wantClean(t, findings(t, map[string]string{
		"internal/audit/audit.go": "package audit\n\nimport " + imp("internal/store/sqlitex") + "\n\nfunc Write(tx *sqlitex.Tx) {}\n",
	}))
}

func TestRule03_WriteHandleStaysInsideSqlitex(t *testing.T) {
	cases := map[string]map[string]string{
		"sql.Open outside sqlitex":           {"internal/store/metrics/metrics.go": "package metrics\n\nimport \"database/sql\"\n\nfunc Open() { sql.Open(\"x\", \"y\") }\n"},
		"exported field":                     {"internal/store/sqlitex/sqlitex.go": "package sqlitex\n\nimport \"database/sql\"\n\ntype Writer struct{ DB *sql.DB }\n"},
		"exported method":                    {"internal/store/sqlitex/sqlitex.go": "package sqlitex\n\nimport \"database/sql\"\n\ntype Writer struct{ db *sql.DB }\n\nfunc (w *Writer) Handle() *sql.DB { return w.db }\n"},
		"exported method on unexported type": {"internal/store/sqlitex/sqlitex.go": "package sqlitex\n\nimport \"database/sql\"\n\ntype writer struct{ db *sql.DB }\n\nfunc Open() *writer { return nil }\n\nfunc (w *writer) DB() *sql.DB { return w.db }\n"},
		"exported field on unexported type":  {"internal/store/sqlitex/sqlitex.go": "package sqlitex\n\nimport \"database/sql\"\n\ntype writer struct{ DB *sql.DB }\n\nfunc Open() *writer { return nil }\n"},
		"exported var without a type":        {"internal/store/sqlitex/sqlitex.go": "package sqlitex\n\nimport \"database/sql\"\n\nvar Handle, _ = sql.Open(\"x\", \"y\")\n"},
		"exported conn function":             {"internal/store/sqlitex/sqlitex.go": "package sqlitex\n\nimport \"database/sql\"\n\nfunc Conn() (*sql.Conn, error) { return nil, nil }\n"},
	}
	for name, files := range cases {
		t.Run(name, func(t *testing.T) { wantRule(t, 3, findings(t, files)) })
	}
}

func TestFR_AGENT_07_AC_SEC_14_Rule04_NoOsExecInAgentOrModule(t *testing.T) {
	cases := map[string]map[string]string{
		"agent imports os/exec": {"internal/agent/run/run.go": "package run\n\nimport _ \"os/exec\"\n"},
		"hub imports os/exec":   {"internal/hub/hub.go": "package hub\n\nimport _ \"os/exec\"\n"},
		"agent depends on os/exec through a library": merge(
			fakeModule("golang.org/x/sys", "package sys\n\nimport _ \"os/exec\"\n"),
			map[string]string{"internal/agent/run/run.go": "package run\n\nimport _ \"golang.org/x/sys\"\n"}),
	}
	for name, files := range cases {
		t.Run(name, func(t *testing.T) { wantRule(t, 4, findings(t, files)) })
	}
}

func TestRule04_DevtoolsMayUseOsExec(t *testing.T) {
	wantClean(t, findings(t, map[string]string{
		"internal/devtools/devtools.go": "//go:build dev\n\npackage devtools\n\nimport _ \"os/exec\"\n",
		"internal/devtools/sim/sim.go":  "//go:build dev\n\npackage sim\n\nimport _ \"os/exec\"\n",
	}))
}

func TestRule04_FilesExcludedByConstraintsAreScanned(t *testing.T) {
	wantRule(t, 4, findings(t, map[string]string{"internal/hub/hub.go": "package hub\n", "internal/hub/hub_windows.go": "package hub\n\nimport _ \"os/exec\"\n"}))
}

func TestRule06_DevtoolsBehindTagAreScanned(t *testing.T) {
	wantRule(t, 6, findings(t, map[string]string{"internal/devtools/devtools.go": "//go:build dev\n\npackage devtools\n\nimport \"time\"\n\nvar _ = time.Now()\n"}))
}

func TestRule10_DevtoolsBehindTagStayOutOfDefaultBuild(t *testing.T) {
	wantClean(t, findings(t, map[string]string{
		"internal/devtools/devtools.go": "//go:build dev\n\npackage devtools\n",
		"internal/cli/dev.go":           "//go:build dev\n\npackage cli\n\nimport _ " + imp("internal/devtools") + "\n",
	}))
}

func TestFR_AGENT_07_AC_SEC_14_Rule05_NoListenersInAgent(t *testing.T) {
	for name, body := range map[string]string{
		"net.Listen":            "import \"net\"\n\nfunc F() { net.Listen(\"tcp\", \":0\") }\n",
		"net.ListenIP":          "import \"net\"\n\nfunc F() { net.ListenIP(\"ip4:icmp\", nil) }\n",
		"net.ListenPacket":      "import \"net\"\n\nfunc F() { net.ListenPacket(\"udp\", \":0\") }\n",
		"http.ListenAndServe":   "import \"net/http\"\n\nfunc F() { http.ListenAndServe(\":0\", nil) }\n",
		"Server.ListenAndServe": "import \"net/http\"\n\nfunc F(s *http.Server) { s.ListenAndServe() }\n",
	} {
		t.Run(name, func(t *testing.T) {
			wantRule(t, 5, findings(t, map[string]string{"internal/agent/run/run.go": "package run\n\n" + body}))
		})
	}
}

func TestRule06_WallClockFunctionsOnlyInClock(t *testing.T) {
	for _, call := range []string{"time.Since(time.Time{})", "time.Until(time.Time{})", "time.After(0)", "time.AfterFunc(0, nil)", "time.Tick(1)", "time.NewTimer(0)", "time.NewTicker(1)"} {
		t.Run(call, func(t *testing.T) {
			wantRule(t, 6, findings(t, map[string]string{"internal/alert/alert.go": "package alert\n\nimport \"time\"\n\nvar _ = " + call + "\n"}))
		})
	}
}

func TestRule06_TimeNowOnlyInClock(t *testing.T) {
	body := "package hub\n\nimport \"time\"\n\nfunc F() time.Time {\n%s\treturn time.Now()\n}\n"
	wantRule(t, 6, findings(t, map[string]string{"internal/hub/hub.go": fmt.Sprintf(body, "")}))
	wantClean(t, findings(t, map[string]string{"internal/hub/hub.go": fmt.Sprintf(body, "\t//hw:allow-time-now wall clock for a log line\n")}))
	wantRule(t, 6, findings(t, map[string]string{"internal/hub/hub.go": fmt.Sprintf(body, "\t//hw:allow-time-now \n")}))
}

func TestRule07_OutboundCallsOnlyThroughNetguard(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"http.Get":                {"internal/notify/notify.go": "package notify\n\nimport \"net/http\"\n\nfunc F() { http.Get(\"x\") }\n"},
		"http.Post":               {"internal/notify/notify.go": "package notify\n\nimport \"net/http\"\n\nfunc F() { http.Post(\"x\", \"\", nil) }\n"},
		"http.DefaultClient":      {"internal/notify/notify.go": "package notify\n\nimport \"net/http\"\n\nvar C = http.DefaultClient\n"},
		"http.DefaultTransport":   {"internal/notify/notify.go": "package notify\n\nimport \"net/http\"\n\nvar T = http.DefaultTransport\n"},
		"tls.Dial":                {"internal/notify/notify.go": "package notify\n\nimport \"crypto/tls\"\n\nfunc F() { tls.Dial(\"tcp\", \"x\", nil) }\n"},
		"net.Dial":                {"internal/check/check.go": "package check\n\nimport \"net\"\n\nfunc F() { net.Dial(\"tcp\", \"x\") }\n"},
		"net.DialTimeout aliased": {"internal/check/check.go": "package check\n\nimport nn \"net\"\n\nfunc F() { nn.DialTimeout(\"tcp\", \"x\", 0) }\n"},
	} {
		t.Run(name, func(t *testing.T) { wantRule(t, 7, findings(t, files)) })
	}
}

func TestFR_CHECK_12_NoOutboundClientOutsideNetguard(t *testing.T) {
	for name, body := range map[string]string{
		"http.Client":    "import \"net/http\"\n\nvar C = &http.Client{}\n",
		"http.Transport": "import \"net/http\"\n\nvar T http.Transport\n",
		"net.Dialer":     "import \"net\"\n\nvar D = net.Dialer{}\n",
		"tls.Dialer":     "import \"crypto/tls\"\n\nvar D = new(tls.Dialer)\n",
	} {
		t.Run(name, func(t *testing.T) {
			wantRule(t, 7, findings(t, map[string]string{"internal/notify/notify.go": "package notify\n\n" + body}))
		})
	}
}

func TestFR_CHECK_12_NoOtherWayOutBesideNetguard(t *testing.T) {
	cases := map[string]string{
		"dot import of net":        "import . \"net\"\n\nfunc F() { Dial(\"tcp\", \"x\") }\n",
		"dot import of net/http":   "import . \"net/http\"\n\nfunc F() { Get(\"x\") }\n",
		"dot import of crypto/tls": "import . \"crypto/tls\"\n\nfunc F() { Dial(\"tcp\", \"x\", nil) }\n",
		"dot import of net/smtp":   "import . \"net/smtp\"\n\nfunc F() { Dial(\"x\") }\n",
		"httputil.ReverseProxy":    "import \"net/http/httputil\"\n\nvar P httputil.ReverseProxy\n",
		"httputil.NewSingleHost":   "import \"net/http/httputil\"\n\nvar F = httputil.NewSingleHostReverseProxy\n",
		"smtp.Dial":                "import \"net/smtp\"\n\nvar F = smtp.Dial\n",
		"smtp.SendMail":            "import \"net/smtp\"\n\nvar F = smtp.SendMail\n",
		"rpc.Dial":                 "import \"net/rpc\"\n\nvar F = rpc.Dial\n",
		"rpc.DialHTTP":             "import \"net/rpc\"\n\nvar F = rpc.DialHTTP\n",
		"rpc.DialHTTPPath":         "import \"net/rpc\"\n\nvar F = rpc.DialHTTPPath\n",
		"net.DialUDP":              "import \"net\"\n\nvar F = net.DialUDP\n",
		"net.ListenUDP":            "import \"net\"\n\nvar F = net.ListenUDP\n",
		"net.ListenMulticastUDP":   "import \"net\"\n\nvar F = net.ListenMulticastUDP\n",
		"net.ListenIP":             "import \"net\"\n\nvar F = net.ListenIP\n",
		"net.ListenPacket":         "import \"net\"\n\nvar F = net.ListenPacket\n",
		"net.ListenConfig":         "import \"net\"\n\nvar C net.ListenConfig\n",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			wantRule(t, 7, findings(t, map[string]string{"internal/notify/notify.go": "package notify\n\n" + body}))
		})
	}
	t.Run("UDP stays refused in check", func(t *testing.T) {
		wantRule(t, 7, findings(t, map[string]string{"internal/check/check.go": "package check\n\n" + cases["net.ListenPacket"]}))
	})
}

func TestFR_HUB_02_OnlyHealthcheckMayBuildItsOwnHTTPClient(t *testing.T) {
	const client = "import \"net/http\"\n\nvar C = &http.Client{}\n"
	listed := map[string]string{"docs/privacy.md": "# Privacy\n\n```outbound\ninternal/cli\n```\n"}
	wantClean(t, findings(t, listed, map[string]string{"internal/cli/healthcheck.go": "package cli\n\n" + client}))
	for name, files := range map[string]map[string]string{
		"another file of cli":           {"internal/cli/status.go": "package cli\n\n" + client},
		"a file of that name elsewhere": {"internal/notify/healthcheck.go": "package notify\n\n" + client},
		"its own transport":             {"internal/cli/healthcheck.go": "package cli\n\nimport \"net/http\"\n\nvar T http.Transport\n"},
		"its own dialer":                {"internal/cli/healthcheck.go": "package cli\n\nimport \"net\"\n\nvar D net.Dialer\n"},
		"the shared client":             {"internal/cli/healthcheck.go": "package cli\n\nimport \"net/http\"\n\nfunc F() { http.Get(\"x\") }\n"},
	} {
		t.Run(name, func(t *testing.T) { wantRule(t, 7, findings(t, files)) })
	}
}

func TestFR_CHECK_12_OnlyTestkitLoosensTheGuard(t *testing.T) {
	guard := map[string]string{"internal/netguard/netguard.go": "package netguard\n\nfunc PermitLoopback() {}\n"}
	use := "\n\nimport " + imp("internal/netguard") + "\n\nvar F = netguard.PermitLoopback\n"
	for _, pkg := range []string{"hub", "devtools"} {
		t.Run(pkg, func(t *testing.T) {
			wantRule(t, 7, findings(t, guard, map[string]string{"internal/" + pkg + "/x.go": "package " + pkg + use}))
		})
	}
	wantClean(t, findings(t, guard, map[string]string{"internal/testkit/x.go": "package testkit" + use}))
}

func TestRule07_NetguardAndAgentClientMayDial(t *testing.T) {
	wantClean(t, findings(t, map[string]string{
		"internal/netguard/netguard.go":   "package netguard\n\nimport \"net/http\"\n\nfunc F() { http.Get(\"x\") }\n",
		"internal/agent/client/client.go": "package client\n\nimport \"net\"\n\nfunc F() { net.Dial(\"tcp\", \"x\") }\n",
		"docs/privacy.md":                 "# Privacy\n\n```outbound\ninternal/agent/client\ninternal/netguard\n```\n",
	}))
}

func TestRule06_CmdMayCallTimeNow(t *testing.T) {
	wantClean(t, findings(t, map[string]string{
		"cmd/hw/main.go": "package main\n\nimport \"time\"\n\nimport " + imp("internal/cli") + "\n\nfunc main() { cli.Run(); _ = time.Now() }\n",
	}))
}

func TestRule08_MasterKeyOnlyInSecrets(t *testing.T) {
	for name, lit := range map[string]string{"file": "master.key", "env": "HOSTWATCH_MASTER_KEY", "env file": "HOSTWATCH_MASTER_KEY_FILE"} {
		t.Run(name, func(t *testing.T) {
			wantRule(t, 8, findings(t, map[string]string{"internal/auth/auth.go": "package auth\n\nconst k = \"" + lit + "\"\n"}))
		})
	}
	wantClean(t, findings(t, map[string]string{"internal/secrets/secrets.go": "package secrets\n\nconst k = \"master.key\"\n"}))
}

func TestRule09_TestOnlyModulesStayOutOfTheBinary(t *testing.T) {
	for _, m := range testOnlyModules {
		t.Run(m, func(t *testing.T) {
			files := merge(fakeModule(m, "package x\n"), map[string]string{"internal/cli/cli.go": "package cli\n\nimport _ \"" + m + "\"\n\nfunc Run() {}\n"})
			wantRule(t, 9, findings(t, files))
		})
	}
}

func TestRule10_DevtoolsStayOutOfDefaultBuild(t *testing.T) {
	files := map[string]string{
		"internal/devtools/devtools.go": "package devtools\n",
		"internal/cli/cli.go":           "package cli\n\nimport _ " + imp("internal/devtools") + "\n\nfunc Run() {}\n",
	}
	wantRule(t, 10, findings(t, files))
}

func TestRule11_OutboundCallsAreListedInPrivacy(t *testing.T) {
	netguard := map[string]string{"internal/netguard/netguard.go": "package netguard\n\nimport \"net/http\"\n\nfunc F() { http.Get(\"x\") }\n"}
	wantRule(t, 11, findings(t, netguard))
	wantRule(t, 11, findings(t, map[string]string{"docs/privacy.md": "# Privacy\n"}))
	listed := merge(netguard, map[string]string{"docs/privacy.md": "# Privacy\n\n```outbound\ninternal/netguard\n```\n"})
	wantClean(t, findings(t, listed))
	stale := merge(listed, map[string]string{"internal/netguard/netguard.go": "package netguard\n"})
	wantRule(t, 11, findings(t, stale))
}

func merge(maps_ ...map[string]string) map[string]string {
	out := map[string]string{}
	for _, m := range maps_ {
		maps.Copy(out, m)
	}
	return out
}
