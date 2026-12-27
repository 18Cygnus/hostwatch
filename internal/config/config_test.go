package config

import (
	"fmt"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

type row struct {
	key, flagName, envName string
	def                    string
	file, env, flag        string
	fileLiteral            string
	get                    func(Hub) string
}

var rows = []row{
	{"listen", "--listen", "HOSTWATCH_LISTEN", "127.0.0.1:8080", "10.0.0.1:1111", "10.0.0.2:2222", "10.0.0.3:3333", `"10.0.0.1:1111"`,
		func(h Hub) string { return h.Listen }},
	{"config_dir", "--config-dir", "HOSTWATCH_CONFIG_DIR", "/etc/hostwatch", "", "/srv/env", "/srv/flag", "",
		func(h Hub) string { return h.ConfigDir }},
	{"data_dir", "--data-dir", "HOSTWATCH_DATA_DIR", "/var/lib/hostwatch", "/srv/file-data", "/srv/env-data", "/srv/flag-data", `"/srv/file-data"`,
		func(h Hub) string { return h.DataDir }},
	{"public_url", "--public-url", "HOSTWATCH_PUBLIC_URL", "", "https://file.example", "https://env.example", "https://flag.example", `"https://file.example"`,
		func(h Hub) string { return h.PublicURL }},
	{"trusted_proxies", "--trusted-proxies", "HOSTWATCH_TRUSTED_PROXIES", "", "10.0.0.0/8", "172.16.0.0/12,192.168.0.0/16", "127.0.0.1/32", `["10.0.0.0/8"]`,
		func(h Hub) string { return joinPrefixes(h.TrustedProxies) }},
	{"log_level", "--log-level", "HOSTWATCH_LOG_LEVEL", "info", "warn", "error", "debug", `"warn"`,
		func(h Hub) string { return strings.ToLower(h.LogLevel.String()) }},
	{"log_format", "--log-format", "HOSTWATCH_LOG_FORMAT", "text", "json", "text", "json", `"json"`,
		func(h Hub) string { return h.LogFormat }},
	{"check_concurrency", "--check-concurrency", "HOSTWATCH_CHECK_CONCURRENCY", "16", "4", "8", "12", `4`,
		func(h Hub) string { return strconv.Itoa(h.CheckConcurrency) }},
	{"db_readers", "--db-readers", "HOSTWATCH_DB_READERS", "2", "3", "5", "7", `3`,
		func(h Hub) string { return strconv.Itoa(h.DBReaders) }},
}

func joinPrefixes(ps []netip.Prefix) string {
	s := make([]string, len(ps))
	for i, p := range ps {
		s[i] = p.String()
	}
	return strings.Join(s, ",")
}

func load(t *testing.T, args []string, env map[string]string, fileBody string) (Hub, error) {
	t.Helper()
	dir := t.TempDir()
	if fileBody != "" {
		if err := os.WriteFile(filepath.Join(dir, "hub.toml"), []byte(fileBody), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	all := map[string]string{"HOSTWATCH_CONFIG_DIR": dir}
	maps.Copy(all, env)
	return Load(args, func(k string) string { return all[k] })
}

func TestFR_HUB_01_PrecedenceFlagEnvFileDefault(t *testing.T) {
	for _, r := range rows {
		for mask := 0; mask < 8; mask++ {
			useFlag, useEnv, useFile := mask&1 != 0, mask&2 != 0, mask&4 != 0
			if (useFile && r.file == "") || (r.key == "config_dir" && !useFlag && !useEnv) {
				continue
			}
			want := r.def
			switch {
			case useFlag:
				want = r.flag
			case useEnv:
				want = r.env
			case useFile:
				want = r.file
			}
			var args []string
			env := map[string]string{}
			body := ""
			if useFlag {
				args = []string{r.flagName + "=" + r.flag}
			}
			if useEnv {
				env[r.envName] = r.env
			}
			if useFile {
				body = r.key + " = " + r.fileLiteral + "\n"
			}
			name := fmt.Sprintf("%s/flag=%t,env=%t,file=%t", r.key, useFlag, useEnv, useFile)
			t.Run(name, func(t *testing.T) {
				h, err := load(t, args, env, body)
				if err != nil {
					t.Fatal(err)
				}
				if got := r.get(h); got != want {
					t.Fatalf("%s = %q, want %q", r.key, got, want)
				}
			})
		}
	}
}

func TestFR_HUB_01_ConfigDirFromEnvLocatesFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "hub.toml"), []byte("listen = \"0.0.0.0:9\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h, err := Load([]string{"--db-readers=4"}, func(k string) string { return map[string]string{"HOSTWATCH_CONFIG_DIR": dir}[k] })
	if err != nil {
		t.Fatal(err)
	}
	if h.Listen != "0.0.0.0:9" || h.ConfigDir != dir || h.DBReaders != 4 {
		t.Fatalf("got %+v", h)
	}
}

func TestFR_HUB_01_Defaults(t *testing.T) {
	h, err := load(t, nil, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if defaults["config_dir"] != "/etc/hostwatch" || h.TrustedProxies != nil || h.ResetMetrics || h.LogLevel.String() != "INFO" {
		t.Fatalf("got %+v", h)
	}
}

func TestFR_HUB_01_EmptyEnvIsUnset(t *testing.T) {
	h, err := load(t, nil, map[string]string{"HOSTWATCH_LISTEN": ""}, "listen = \"1.2.3.4:5\"\n")
	if err != nil || h.Listen != "1.2.3.4:5" {
		t.Fatalf("listen %q err %v", h.Listen, err)
	}
}

func TestFR_HUB_01_ResetMetricsFlagOnly(t *testing.T) {
	h, err := load(t, []string{"--reset-metrics"}, nil, "")
	if err != nil || !h.ResetMetrics {
		t.Fatalf("got %+v err %v", h, err)
	}
	if _, err := load(t, nil, nil, "reset_metrics = true\n"); err == nil {
		t.Fatal("reset_metrics accepted in hub.toml")
	}
}

func TestFR_HUB_01_FileRejectsAndNamesTheKey(t *testing.T) {
	for body, wantInError := range map[string]string{
		"config_dir = \"/x\"\n":              "config_dir",
		"lisen = \"x\"\n":                    "lisen",
		"listen = \n":                        "hub.toml",
		"data_dir = 5\n":                     "data_dir",
		"check_concurrency = \"4\"\n":        "check_concurrency",
		"check_concurrency = 4.0\n":          "check_concurrency",
		"data_dir = 1979-05-27\n":            "data_dir",
		"trusted_proxies = \"10.0.0.0/8\"\n": "trusted_proxies",
		"trusted_proxies = [1]\n":            "trusted_proxies",
		"listen = [\"a\"]\n":                 "listen",
	} {
		_, err := load(t, nil, nil, body)
		if err == nil || !strings.Contains(err.Error(), wantInError) {
			t.Errorf("%q: error %v, want it to mention %q", body, err, wantInError)
		}
	}
}

func TestFR_HUB_01_InvalidValues(t *testing.T) {
	for _, bad := range []string{
		"--listen=nope", "--listen=host:99999", "--data-dir=", "--config-dir=", "--public-url=ftp://x", "--public-url=nohost",
		"--trusted-proxies=10.0.0.1", "--log-level=trace", "--log-format=xml",
		"--check-concurrency=0", "--check-concurrency=x", "--db-readers=-1", "--bogus=1", "positional",
	} {
		if _, err := load(t, []string{bad}, nil, ""); err == nil {
			t.Errorf("%s: accepted", bad)
		}
	}
}

func TestFR_HUB_01_ReportsEveryInvalidKey(t *testing.T) {
	_, err := load(t, []string{"--listen=nope", "--db-readers=0"}, nil, "")
	if err == nil || !strings.Contains(err.Error(), "listen") || !strings.Contains(err.Error(), "db_readers") {
		t.Fatalf("err %v", err)
	}
}

func TestFR_HUB_01_ARY107_RelativeFoldersAreMadeAbsolute(t *testing.T) {
	t.Chdir(t.TempDir())
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir("etc", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("etc/hub.toml", []byte(`data_dir = "from-file"`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		args []string
		env  map[string]string
		data string
	}{
		{args: []string{"--config-dir", "etc", "--data-dir", "from/flag/"}, data: "from/flag"},
		{args: []string{"--config-dir", "./etc"}, env: map[string]string{"HOSTWATCH_DATA_DIR": "../from-env"}, data: "../from-env"},
		{env: map[string]string{"HOSTWATCH_CONFIG_DIR": "etc"}, data: "from-file"},
	} {
		h, err := Load(c.args, func(k string) string { return c.env[k] })
		if err != nil || h.ConfigDir != filepath.Join(cwd, "etc") || h.DataDir != filepath.Join(cwd, c.data) {
			t.Error(c, h.ConfigDir, h.DataDir, err)
		}
	}
}

func TestFR_HUB_01_EmptyConfigDirDoesNotReadWorkingDirectory(t *testing.T) {
	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "hub.toml"), []byte("bad = \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(cwd)
	_, err := Load([]string{"--config-dir="}, func(string) string { return "" })
	if err == nil || !strings.Contains(err.Error(), "config_dir") || strings.Contains(err.Error(), "hub.toml") {
		t.Fatalf("err %v", err)
	}
}

func TestFR_SETUP_03_R2_PublicOriginTakesOnlyWhatABrowserCanSend(t *testing.T) {
	for raw, want := range map[string]string{
		"https://hub.example.test":       "https://hub.example.test",
		"HTTPS://Hub.Example.TEST/":      "https://hub.example.test",
		"http://192.168.1.5:8080":        "http://192.168.1.5:8080",
		"http://[FD00::1]:65535":         "http://[fd00::1]:65535",
		"https://xn--mnchen-3ya.example": "https://xn--mnchen-3ya.example",
		"http://my_box:1":                "http://my_box:1",
		"https://hub.example.test:443":   "https://hub.example.test",
		"http://hub.example.test:80/":    "http://hub.example.test",
		"http://hub.example.test:443":    "http://hub.example.test:443",
		"http://[2001:DB8:0:0::01]:8080": "http://[2001:db8::1]:8080",
		"http://[::192.168.1.5]":         "http://[::c0a8:105]",
		"http://10.example.test":         "http://10.example.test",
		"http://192.168.1.05":            "",
		"http://192.168.1":               "",
		"http://192.168.1.5.":            "",
		"http://256.1.1.1":               "",
		"http://3232235781":              "",
		"http://0xc0a80105":              "",
		"http://hub.123":                 "",
		"http://[::ffff:192.168.1.5]":    "",
		"http://[1.2.3.4]":               "",
		"http://[1::2::3]":               "",
		"https://münchen.example":        "",
		"https://HUB.\u0130O":            "",
		"https://hub.\u212a.test":        "",
		"https://[fe80::1%25eth0]":       "",
		"https://hub$(id).test":          "",
		`https://a"b;c.test`:             "",
		"https://hub.test:":              "",
		"https://hub.test:65536":         "",
		"https://hub.test:99999":         "",
		"https://hub.test:0":             "",
		"https://hub.test:08443":         "",
		"https://hub.test//":             "",
		"https://hub.test/app":           "",
		"https://hub.test?x=1":           "",
		"https://hub.test#x":             "",
		"https://user:pw@hub.test":       "",
		"https://hub.test\n":             "",
		"https://:8443":                  "",
		"ftp://hub.test":                 "",
		"hub.test":                       "",
		"":                               "",
	} {
		got, ok := PublicOrigin(raw)
		if ok != (want != "") || ok && got != want {
			t.Errorf("%q: %q %t, want %q", raw, got, ok, want)
		}
	}
}

func TestFR_HUB_01_R5_ConfiguredPublicURLFollowsTheRuleOfTheWizard(t *testing.T) {
	load := func(url string) (Hub, error) {
		return Load([]string{"--config-dir", t.TempDir(), "--public-url", url}, func(string) string { return "" })
	}
	if h, err := load("HTTPS://Hub.Example.test/"); err != nil || h.PublicURL != "https://hub.example.test" {
		t.Fatalf("%q %v", h.PublicURL, err)
	}
	if h, err := load(""); err != nil || h.PublicURL != "" {
		t.Fatalf("%q %v", h.PublicURL, err)
	}
	for _, url := range []string{"https://hub.example.test/app", "https://münchen.example", "https://hub.test:65536"} {
		if _, err := load(url); err == nil || !strings.Contains(err.Error(), "public_url: must be an http or https origin with no path") || !strings.Contains(err.Error(), "xn--") {
			t.Errorf("%q: %v", url, err)
		}
	}
}
